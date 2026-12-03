package booking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

// Start launches the background control loops. All of them are idempotent and safe
// to run concurrently with HTTP traffic and with each other.
func (s *Service) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		go s.saleLoop(ctx)
		go s.promotionLoop(ctx)
		go s.expiryLoop(ctx)
		go s.refundLoop(ctx)
		go s.reconcileLoop(ctx)
		go s.outboxLoop(ctx)
		go s.settingsSyncLoop(ctx)
	})
}

// saleLoop flips SCHEDULED sales to OPEN at their sale time. Opening in the database
// first means the invariant survives a crash between the two writes.
func (s *Service) saleLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ids, err := s.store.OpenDueTrips(ctx)
			if err != nil {
				s.log.Error("open due sales", "err", err)
				continue
			}
			for _, id := range ids {
				s.log.Info("sale opened", "trip_id", id)
				if err := s.ensureQueue(ctx, id); err != nil {
					s.log.Warn("restore queue on sale open", "err", err, "trip_id", id)
				}
				_ = s.q.PublishTrip(ctx, id, map[string]any{"type": "trip.opened", "trip_id": id})
				s.TriggerPromotion(id)
			}
		}
	}
}

func (s *Service) promotionLoop(ctx context.Context) {
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.trigger:
		}
		ids, err := s.store.OpenTripIDs(ctx)
		if err != nil {
			s.log.Error("list open trips", "err", err)
			continue
		}
		for _, id := range ids {
			if err := s.PromoteTrip(ctx, id); err != nil {
				s.log.Error("promote trip", "err", err, "trip_id", id)
			}
		}
	}
}

// PromoteTrip fills the payment queue up to unsold capacity, in strict FIFO order.
// Every promotion is a durable seat CAS; a Redis failure after the commit cannot
// double-allocate because PostgreSQL is authoritative.
func (s *Service) PromoteTrip(ctx context.Context, tripID string) error {
	release, acquired := s.q.AcquirePromoteLease(ctx, tripID, 1500*time.Millisecond)
	if !acquired {
		return nil
	}
	defer release()

	trip, err := s.store.GetTrip(ctx, tripID)
	if err != nil {
		return err
	}
	if trip.Status == domain.TripComplete {
		return s.purgeWaiters(ctx, tripID)
	}
	if trip.Status != domain.TripOpen {
		return nil
	}
	if err := s.ensureQueue(ctx, tripID); err != nil {
		return err
	}

	holdTTL := time.Duration(trip.HoldTTLSeconds) * time.Second
	maxIterations := max(trip.TotalSeats*4, 1024)
	for i := 0; i < maxIterations; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		head, ok, err := s.q.Head(ctx, tripID)
		if err != nil {
			return fmt.Errorf("peek waiting queue: %w", err)
		}
		if !ok {
			return nil
		}
		b, err := s.store.ActiveBookingForUser(ctx, tripID, head.UserID)
		if errors.Is(err, store.ErrNotFound) {
			_, _ = s.q.RemoveWaiting(ctx, tripID, head.UserID)
			continue
		}
		if err != nil {
			return err
		}
		if b.State != domain.BookingQueued && b.State != domain.BookingWaiting {
			_, _ = s.q.RemoveWaiting(ctx, tripID, head.UserID)
			continue
		}

		promo, err := s.store.PromoteBooking(ctx, store.PromotionInput{
			TripID:    tripID,
			BookingID: b.ID,
			UserID:    b.UserID,
			HoldTTL:   holdTTL,
		})
		switch {
		case errors.Is(err, store.ErrNoSeats):
			total, available, held, sold, countErr := s.store.TripSeatCounts(ctx, tripID)
			if countErr == nil && available == 0 && held == 0 && sold == total {
				if _, err := s.store.SetTripStatus(ctx, tripID, domain.TripOpen, domain.TripComplete); err != nil {
					return err
				}
				return s.purgeWaiters(ctx, tripID)
			}
			return nil
		case errors.Is(err, store.ErrInsufficientSeats):
			// Active holds may still fail or expire; keep FIFO head-of-line intact.
			return nil
		case errors.Is(err, store.ErrInsufficientInventory):
			s.markInsufficientInventory(ctx, tripID, b.ID, b.UserID)
			continue
		case errors.Is(err, store.ErrSeatLimit):
			s.dropIneligible(ctx, tripID, b.ID, b.UserID, "seat_limit", "You already hold the maximum number of seats on this trip.")
			continue
		case errors.Is(err, store.ErrConflict):
			// In a multi-replica deployment, another node may have already promoted this
			// rider between our Head() peek and lockTrip(). Never cancel an active hold.
			if latest, getErr := s.store.GetBooking(ctx, b.ID); getErr == nil && latest.State.HoldsSeat() {
				_, _ = s.q.RemoveWaiting(ctx, tripID, head.UserID)
				continue
			}
			s.dropIneligible(ctx, tripID, b.ID, b.UserID, "ineligible", "Your queue slot is no longer valid. Please rejoin the sale.")
			continue
		case errors.Is(err, store.ErrNotFound):
			s.dropIneligible(ctx, tripID, b.ID, b.UserID, "ineligible", "Your queue slot is no longer valid. Please rejoin the sale.")
			continue
		case err != nil:
			return err
		}

		slot := queue.AdmittedSlot{
			BookingID:     promo.Booking.ID,
			UserID:        promo.Booking.UserID,
			Token:         promo.Booking.QueueToken,
			SeatCount:     len(promo.Seats),
			Seats:         seatLabels(promo.Seats),
			HoldExpiresAt: promo.HoldExpiresAt,
		}
		if err := s.q.Admit(ctx, tripID, slot); err != nil {
			// The durable hold exists; the user can still pay. Rebuild will re-derive
			// the admission slot from booking_seats on the next pass.
			s.log.Error("admit into redis", "err", err, "trip_id", tripID, "booking_id", b.ID)
		}
		if promo.Promoted {
			s.incMetric("pq_promotions_total", nil)
		}
		s.log.Info("user promoted", "trip_id", tripID, "booking_id", b.ID,
			"queue_token", promo.Booking.QueueToken, "seats", slot.Seats, "from_release", promo.Promoted)
		_ = s.q.PublishUser(ctx, promo.Booking.UserID, map[string]any{
			"type": "booking.updated", "trip_id": tripID, "state": domain.BookingSeatHeld,
		})
		_ = s.q.PublishTrip(ctx, tripID, map[string]any{"type": "trip.updated", "trip_id": tripID})
		s.triggerOutbox()
	}
	return nil
}

func (s *Service) markInsufficientInventory(ctx context.Context, tripID, bookingID, userID string) {
	_, _ = s.store.ReleaseBooking(ctx, store.ReleaseInput{
		BookingID: bookingID,
		NewState:  domain.BookingSoldOut,
		Code:      "insufficient_inventory",
		Reason:    "Fewer unsold seats remain on this bus than the number of seats you requested.",
	})
	_, _ = s.q.RemoveWaiting(ctx, tripID, userID)
	_ = s.q.RemoveAdmitted(ctx, tripID, userID)
	_ = s.q.PublishUser(ctx, userID, map[string]any{
		"type": "booking.updated", "trip_id": tripID, "state": domain.BookingSoldOut,
	})
	s.triggerOutbox()
}

func (s *Service) dropIneligible(ctx context.Context, tripID, bookingID, userID, code, reason string) {
	_, _ = s.store.ReleaseBooking(ctx, store.ReleaseInput{
		BookingID: bookingID, NewState: domain.BookingCancelled, Code: code, Reason: reason,
	})
	_, _ = s.q.RemoveWaiting(ctx, tripID, userID)
	_ = s.q.RemoveAdmitted(ctx, tripID, userID)
	s.triggerOutbox()
}

// ensureQueue rebuilds Redis from PostgreSQL when coordination state is missing or
// drifted. This is the recovery path required by the HLD: no waiting user is lost to a
// cache flush, and stale admitted slots cannot violate capacity reporting.
func (s *Service) ensureQueue(ctx context.Context, tripID string) error {
	initialized, err := s.q.Initialized(ctx, tripID)
	if err != nil {
		return err
	}
	size, err := s.q.WaitingSize(ctx, tripID)
	if err != nil {
		return err
	}
	dbWaiting, err := s.store.WaitingCount(ctx, tripID)
	if err != nil {
		return err
	}
	admitted, err := s.q.AdmittedCount(ctx, tripID)
	if err != nil {
		return err
	}
	dbHeld, err := s.store.ActiveHoldCount(ctx, tripID)
	if err != nil {
		return err
	}
	if initialized && !(size == 0 && dbWaiting > 0) && admitted == dbHeld {
		return nil
	}
	snap, err := s.store.QueueSnapshot(ctx, tripID)
	if err != nil {
		return err
	}
	waiting := make([]queue.WaitingItem, 0, len(snap.Waiting))
	for _, w := range snap.Waiting {
		waiting = append(waiting, queue.WaitingItem{
			UserID:        w.UserID,
			Token:         w.Token,
			LBTimestampNs: w.LBTimestampNs,
		})
	}
	slots := make([]queue.AdmittedSlot, 0, len(snap.Admitted))
	for _, a := range snap.Admitted {
		seats, _ := s.store.LiveBookingSeats(ctx, a.BookingID)
		slots = append(slots, queue.AdmittedSlot{
			BookingID: a.BookingID, UserID: a.UserID, Token: a.Token,
			SeatCount: len(seats), Seats: seatLabels(seats), HoldExpiresAt: derefTime(a.HoldExpiresAt),
		})
	}
	if err := s.q.Rebuild(ctx, tripID, snap.MaxToken, waiting, slots); err != nil {
		return err
	}
	s.log.Info("queue restored from postgres", "trip_id", tripID,
		"waiting", len(waiting), "admitted", len(slots), "max_token", snap.MaxToken)
	return nil
}

// expiryLoop is the liveness guarantee: no seat is blocked beyond its hold TTL.
func (s *Service) expiryLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ids, err := s.store.ExpiredHoldIDs(ctx, 200)
		if err != nil {
			s.log.Error("find expired holds", "err", err)
			continue
		}
		for _, id := range ids {
			res, err := s.store.ReleaseBooking(ctx, store.ReleaseInput{
				BookingID: id, NewState: domain.BookingExpired, Code: "hold_expired",
				Reason: "Your seat hold expired before payment completed, so the seats were released.",
			})
			if err != nil {
				if !errors.Is(err, store.ErrConflict) {
					s.log.Error("expire hold", "err", err, "booking_id", id)
				}
				continue
			}
			if res.AlreadyDone {
				continue
			}
			if err := s.q.RemoveAdmitted(ctx, res.TripID, res.Booking.UserID); err != nil {
				s.log.Warn("remove admitted slot on expiry", "err", err, "trip_id", res.TripID)
			}
			s.incMetric("pq_holds_expired_total", nil)
			s.log.Info("hold expired", "booking_id", id, "trip_id", res.TripID)
			_ = s.q.PublishUser(ctx, res.Booking.UserID, map[string]any{
				"type": "booking.updated", "trip_id": res.TripID, "state": domain.BookingExpired,
			})
			_ = s.q.PublishTrip(ctx, res.TripID, map[string]any{"type": "trip.updated", "trip_id": res.TripID})
			s.triggerOutbox()
			s.TriggerPromotion(res.TripID)
		}
	}
}

func (s *Service) refundLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.refund:
		}
		s.ProcessRefundsOnce(ctx)
	}
}

func (s *Service) ProcessRefundsOnce(ctx context.Context) {
	refunds, err := s.store.PendingRefunds(ctx, 20)
	if err != nil {
		s.log.Error("list pending refunds", "err", err)
		return
	}
	for _, r := range refunds {
		if r.PaymentID == "" {
			_ = s.store.MarkRefundProcessed(ctx, r.ID, "", "FAILED")
			s.incMetric("pq_refunds_processed_total", map[string]string{"status": "failed"})
			continue
		}
		gw, ok := s.GatewayFor(ctx, r.Gateway)
		if !ok {
			gw = s.ActiveGateway(ctx)
		}
		res, err := gw.Refund(ctx, r.PaymentID, r.AmountPaise, r.Reason)
		if err != nil {
			s.log.Error("gateway refund failed", "err", err, "refund_id", r.ID, "payment_id", r.PaymentID)
			if recErr := s.store.RecordRefundAttempt(ctx, r.ID, err.Error()); recErr != nil {
				s.log.Error("record refund attempt", "err", recErr)
			}
			s.incMetric("pq_refunds_processed_total", map[string]string{"status": "retry"})
			continue
		}
		if err := s.store.MarkRefundProcessed(ctx, r.ID, res.RefundID, "PROCESSED"); err != nil {
			s.log.Error("mark refund processed", "err", err)
			continue
		}
		if b, err := s.store.GetBooking(ctx, r.BookingID); err == nil {
			_ = s.q.PublishUser(ctx, b.UserID, map[string]any{
				"type": "booking.updated", "trip_id": b.TripID, "state": b.State,
			})
		}
		s.incMetric("pq_refunds_processed_total", map[string]string{"status": "processed"})
		s.triggerOutbox()
		s.log.Info("refund processed", "refund_id", r.ID, "payment_id", r.PaymentID, "amount_paise", r.AmountPaise)
	}
}

// reconcileLoop catches webhooks that were never delivered by polling the gateway.
func (s *Service) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(45 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.ReconcileOnce(ctx, 90*time.Second)
	}
}

// ReconcileOnce polls the PSP for stale orders and converges their booking state.
func (s *Service) ReconcileOnce(ctx context.Context, olderThan time.Duration) {
	orders, err := s.store.StalePaymentOrders(ctx, olderThan, 50)
	if err != nil {
		s.log.Error("list stale payment orders", "err", err)
		return
	}
	for _, order := range orders {
		gw, ok := s.GatewayFor(ctx, order.Gateway)
		if !ok {
			gw = s.ActiveGateway(ctx)
		}
		status, paymentID, amount, err := gw.Status(ctx, order.GatewayOrderID)
		if err != nil {
			s.log.Warn("reconcile status", "err", err, "order_id", order.GatewayOrderID)
			continue
		}
		switch status {
		case "captured", "paid", "succeeded", "SUCCESS":
			if amount == 0 {
				amount = order.AmountPaise
			}
			if _, err := s.ApplyPaymentSuccess(ctx, store.PaymentSuccessInput{
				GatewayOrderID: order.GatewayOrderID, GatewayPaymentID: paymentID,
				AmountPaise: amount, RawEvent: []byte(`{"source":"reconciler"}`),
			}); err != nil {
				s.log.Error("reconcile apply success", "err", err, "order_id", order.GatewayOrderID)
			} else {
				s.incMetric("pq_reconciliations_total", map[string]string{"outcome": "succeeded"})
			}
		case "failed", "cancelled", "FAILED":
			if _, err := s.ApplyPaymentFailure(ctx, store.PaymentFailureInput{
				GatewayOrderID: order.GatewayOrderID, Reason: "gateway reported a failed payment during reconciliation",
				RawEvent: []byte(`{"source":"reconciler"}`),
			}); err != nil {
				s.log.Error("reconcile apply failure", "err", err, "order_id", order.GatewayOrderID)
			} else {
				s.incMetric("pq_reconciliations_total", map[string]string{"outcome": "failed"})
			}
		default:
			if err := s.store.TouchOrExpirePaymentOrder(ctx, order.GatewayOrderID); err != nil {
				s.log.Warn("touch stale payment order", "err", err, "order_id", order.GatewayOrderID)
			}
			s.incMetric("pq_reconciliations_total", map[string]string{"outcome": "pending"})
		}
	}
}

// outboxLoop drains the transactional outbox to Redis pub/sub so realtime fan-out and
// downstream event subscribers converge even if a process crashed mid-request.
func (s *Service) outboxLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.outbox:
		}
		s.DrainOutboxOnce(ctx)
	}
}

func (s *Service) DrainOutboxOnce(ctx context.Context) {
	for range 10 {
		n, err := s.store.DrainOutbox(ctx, 200, func(ev store.OutboxEvent) error {
			if err := s.q.PublishRaw(ctx, queue.EventChannel(ev.Topic), ev.Payload); err != nil {
				return err
			}
			var meta struct {
				TripID string `json:"trip_id"`
				UserID string `json:"user_id"`
			}
			if json.Unmarshal(ev.Payload, &meta) == nil {
				if meta.UserID != "" {
					_ = s.q.PublishUser(ctx, meta.UserID, map[string]any{"type": ev.Topic, "trip_id": meta.TripID})
				}
				if meta.TripID != "" {
					_ = s.q.PublishTrip(ctx, meta.TripID, map[string]any{"type": ev.Topic, "trip_id": meta.TripID})
				}
			}
			return nil
		})
		if err != nil {
			s.log.Error("drain outbox", "err", err)
			return
		}
		if n > 0 {
			s.addMetric("pq_outbox_published_total", float64(n), nil)
		}
		if n < 200 {
			return
		}
	}
}

// OpenSale is the admin SALE_OPEN trigger. It is idempotent: calling it twice does not
// disturb the queue, it only asks the controller to fill capacity again.
func (s *Service) OpenSale(ctx context.Context, tripID, actorID string) (*domain.Trip, error) {
	trip, err := s.store.GetTrip(ctx, tripID)
	if err != nil {
		return nil, err
	}
	switch trip.Status {
	case domain.TripComplete:
		return nil, ErrSoldOut
	case domain.TripOpen:
		s.TriggerPromotion(tripID)
		return trip, nil
	case domain.TripClosed:
		return nil, ErrSaleClosed
	}
	if _, err := s.store.SetTripStatus(ctx, tripID, domain.TripScheduled, domain.TripOpen); err != nil {
		return nil, err
	}
	if err := s.store.InsertAudit(ctx, actorID, tripID, "sale.opened", map[string]any{"source": "admin"}); err != nil {
		s.log.Warn("audit sale open", "err", err)
	}
	if err := s.ensureQueue(ctx, tripID); err != nil {
		s.log.Warn("ensure queue", "err", err)
	}
	_ = s.q.PublishTrip(ctx, tripID, map[string]any{"type": "trip.opened", "trip_id": tripID})
	s.TriggerPromotion(tripID)
	return s.store.GetTrip(ctx, tripID)
}

func (s *Service) purgeWaiters(ctx context.Context, tripID string) error {
	users, err := s.store.PurgeWaitingQueue(ctx, tripID)
	if err != nil {
		return err
	}
	if _, err := s.q.PurgeWaiting(ctx, tripID); err != nil {
		s.log.Warn("purge redis waiting queue", "err", err, "trip_id", tripID)
	}
	for _, userID := range users {
		_ = s.q.PublishUser(ctx, userID, map[string]any{
			"type": "booking.updated", "trip_id": tripID, "state": domain.BookingSoldOut,
		})
	}
	if len(users) > 0 {
		s.log.Info("waiting queue purged at sell-out", "trip_id", tripID, "users", len(users))
		_ = s.q.PublishTrip(ctx, tripID, map[string]any{"type": "trip.sold_out", "trip_id": tripID})
	}
	return nil
}

// AdminSnapshot merges durable trip metrics with live Redis queue depth.
func (s *Service) AdminSnapshot(ctx context.Context, tripID string) (*store.TripMetrics, error) {
	m, err := s.store.TripMetrics(ctx, tripID)
	if err != nil {
		return nil, err
	}
	if waiting, err := s.q.WaitingSize(ctx, tripID); err == nil {
		m.Waiting = waiting
	}
	if admitted, err := s.q.AdmittedCount(ctx, tripID); err == nil {
		m.Admitted = admitted
	}
	return m, nil
}

func seatLabels(seats []domain.BookedSeat) []string {
	out := make([]string, len(seats))
	for i, seat := range seats {
		out[i] = seat.Label
	}
	return out
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// VerifyGatewayWebhook is a thin wrapper so handlers do not need the payment package.
func (s *Service) VerifyGatewayWebhook(ctx context.Context, raw []byte, headers map[string][]string) (*payment.NormalizedEvent, error) {
	httpHeader := make(http.Header, len(headers))
	for k, v := range headers {
		httpHeader[k] = v
	}
	return s.ActiveGateway(ctx).VerifyWebhook(ctx, raw, httpHeader)
}

func (s *Service) settingsSyncLoop(ctx context.Context) {
	pubsub := s.q.Subscribe(ctx, queue.EventChannel("payment_settings"))
	defer func() { _ = pubsub.Close() }()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			s.InvalidateGatewayCache()
		}
	}
}
