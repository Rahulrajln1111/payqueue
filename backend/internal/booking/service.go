// Package booking contains the admission controller and the booking transaction
// workflow. It is the only package that combines the SQL source of truth with the
// Redis queue: callers (HTTP handlers, workers) use the methods here, never both stores.
package booking

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/payqueue/busqueue/internal/config"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/metrics"
	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

var (
	ErrSoldOut      = errors.New("this trip is sold out")
	ErrSaleClosed   = errors.New("the sale for this trip has closed")
	ErrAlreadyPaid  = errors.New("this booking is already paid")
	ErrHoldExpired  = errors.New("the seat hold has expired; rejoin the queue")
	ErrIdempotency  = errors.New("Idempotency-Key does not match the key issued with this hold")
	ErrNoActiveHold = errors.New("no active seat hold for this booking")
	ErrTripNotOpen  = errors.New("the sale for this trip has not opened yet")
	ErrInvalidSeats = errors.New("one or more selected seats do not exist on this trip")
)

type JoinRequest struct {
	SeatCount        int
	SeatIDs          []string
	LBTimestampNs    int64
	RequestTimestamp time.Time
}

type QueueStatus struct {
	TripID           string              `json:"trip_id"`
	BookingID        string              `json:"booking_id,omitempty"`
	State            domain.BookingState `json:"state"`
	Position         int64               `json:"position"`
	WaitingAhead     int64               `json:"waiting_ahead"`
	WaitingTotal     int64               `json:"waiting_total"`
	AdmittedSlots    int64               `json:"admitted_slots"`
	ETASeconds       int64               `json:"eta_seconds"`
	QueueToken       int64               `json:"queue_token"`
	LBTimestampNs    int64               `json:"lb_timestamp_ns,omitempty"`
	RequestTimestamp *time.Time          `json:"request_timestamp,omitempty"`
	SeatCount        int                 `json:"seat_count"`
	Seats          []domain.BookedSeat `json:"seats,omitempty"`
	HoldExpiresAt  *time.Time          `json:"hold_expires_at,omitempty"`
	IdempotencyKey string              `json:"idempotency_key,omitempty"`
	AmountPaise    int64               `json:"amount_paise"`
	SeatCapacity   int                 `json:"seat_capacity"`
	SeatSold       int                 `json:"seat_sold"`
	SeatHeld       int                 `json:"seat_held"`
	SeatAvailable  int                 `json:"seat_available"`
	Trip           *domain.Trip        `json:"trip,omitempty"`
}

type CheckoutSession struct {
	Booking  *domain.Booking        `json:"booking"`
	Payment  *domain.Payment        `json:"payment"`
	Checkout payment.CheckoutConfig `json:"checkout"`
}

type Service struct {
	store   *store.Store
	q       *queue.Manager
	gateway payment.Gateway
	cfg     config.Config
	log     *slog.Logger
	metrics *metrics.Registry

	trigger   chan string
	refund    chan struct{}
	outbox    chan struct{}
	startOnce sync.Once
}

func NewService(st *store.Store, q *queue.Manager, gw payment.Gateway, cfg config.Config, log *slog.Logger) *Service {
	return &Service{
		store:   st,
		q:       q,
		gateway: gw,
		cfg:     cfg,
		log:     log,
		trigger: make(chan string, 2048),
		refund:  make(chan struct{}, 1),
		outbox:  make(chan struct{}, 1),
	}
}

func (s *Service) SetMetrics(reg *metrics.Registry) { s.metrics = reg }
func (s *Service) Store() *store.Store              { return s.store }
func (s *Service) Queue() *queue.Manager            { return s.q }
func (s *Service) Gateway() payment.Gateway         { return s.gateway }

func (s *Service) addMetric(name string, delta float64, labels map[string]string) {
	if s.metrics != nil {
		s.metrics.Add(name, delta, labels)
	}
}

func (s *Service) incMetric(name string, labels map[string]string) {
	s.addMetric(name, 1, labels)
}

// TriggerPromotion asks the admission controller to look at a trip immediately.
// Non-blocking: a join never waits on the controller, and a full channel is fine
// because the periodic sweep will pick the trip up within a second.
func (s *Service) TriggerPromotion(tripID string) {
	select {
	case s.trigger <- tripID:
	default:
	}
}

func (s *Service) triggerRefunds() {
	select {
	case s.refund <- struct{}{}:
	default:
	}
}

func (s *Service) triggerOutbox() {
	select {
	case s.outbox <- struct{}{}:
	default:
	}
}

// --- Joining and reading queue state -------------------------------------

func (s *Service) JoinQueue(ctx context.Context, tripID, userID string, req JoinRequest) (*QueueStatus, error) {
	trip, err := s.store.GetTrip(ctx, tripID)
	if err != nil {
		return nil, err
	}
	switch trip.Status {
	case domain.TripComplete:
		return nil, ErrSoldOut
	case domain.TripClosed:
		return nil, ErrSaleClosed
	}

	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	// One live token per verified user per trip: a duplicate join returns the existing
	// booking instead of granting a second place in line.
	if existing, err := s.store.ActiveBookingForUser(ctx, tripID, userID); err == nil {
		return s.statusFor(ctx, trip, existing)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	seats, err := s.store.ListSeats(ctx, tripID)
	if err != nil {
		return nil, err
	}
	if len(seats) == 0 {
		return nil, store.ErrNotFound
	}
	valid := make(map[string]struct{}, len(seats))
	for _, seat := range seats {
		valid[seat.ID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(req.SeatIDs))
	requested := make([]string, 0, len(req.SeatIDs))
	for _, id := range req.SeatIDs {
		if _, ok := valid[id]; !ok {
			return nil, ErrInvalidSeats
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			requested = append(requested, id)
		}
	}
	if req.SeatCount <= 0 {
		req.SeatCount = len(requested)
	}
	if req.SeatCount <= 0 {
		req.SeatCount = 1
	}
	maxSeats := trip.MaxSeatsPerUser
	if user.MaxSeatsPerBooking > 0 && user.MaxSeatsPerBooking < maxSeats {
		maxSeats = user.MaxSeatsPerBooking
	}
	if req.SeatCount > maxSeats {
		req.SeatCount = maxSeats
	}
	if len(requested) > req.SeatCount {
		requested = requested[:req.SeatCount]
	}

	token, err := s.q.NextToken(ctx, tripID)
	if err != nil {
		return nil, fmt.Errorf("allocate queue token: %w", err)
	}
	reqTime := req.RequestTimestamp
	if reqTime.IsZero() {
		if req.LBTimestampNs > 0 {
			reqTime = time.Unix(0, req.LBTimestampNs).UTC()
		} else {
			reqTime = time.Now().UTC()
		}
	}
	b, err := s.store.CreateQueueBooking(ctx, store.JoinInput{
		TripID:           tripID,
		UserID:           userID,
		SeatCount:        req.SeatCount,
		RequestedSeats:   requested,
		QueueToken:       token,
		LBTimestampNs:    req.LBTimestampNs,
		RequestTimestamp: reqTime,
		IdempotencyKey:   newIdempotencyKey(),
	})
	if errors.Is(err, store.ErrActiveBooking) {
		if existing, getErr := s.store.ActiveBookingForUser(ctx, tripID, userID); getErr == nil {
			return s.statusFor(ctx, trip, existing)
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if err := s.q.EnqueueWithTimestamp(ctx, tripID, userID, token, req.LBTimestampNs); err != nil {
		return nil, fmt.Errorf("enqueue: %w", err)
	}
	if err := s.q.PublishTrip(ctx, tripID, map[string]any{"type": "queue.joined", "trip_id": tripID}); err != nil {
		s.log.Warn("publish queue join", "err", err)
	}
	s.triggerOutbox()
	s.TriggerPromotion(tripID)
	return s.statusFor(ctx, trip, b)
}

func (s *Service) QueueStatus(ctx context.Context, tripID, userID string) (*QueueStatus, error) {
	trip, err := s.store.GetTrip(ctx, tripID)
	if err != nil {
		return nil, err
	}
	b, err := s.store.ActiveBookingForUser(ctx, tripID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return &QueueStatus{
			TripID: tripID, State: "", SeatCapacity: trip.TotalSeats,
			SeatSold: trip.SoldSeats, SeatHeld: trip.HeldSeats, SeatAvailable: trip.AvailableSeats,
			Trip: trip,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.statusFor(ctx, trip, b)
}

func (s *Service) statusFor(ctx context.Context, trip *domain.Trip, b *domain.Booking) (*QueueStatus, error) {
	reqTS := b.RequestTimestamp
	st := &QueueStatus{
		TripID:           trip.ID,
		BookingID:        b.ID,
		State:            b.State,
		QueueToken:       b.QueueToken,
		LBTimestampNs:    b.LBTimestampNs,
		RequestTimestamp: &reqTS,
		SeatCount:        b.SeatCount,
		AmountPaise:      b.AmountPaise,
		SeatCapacity:     trip.TotalSeats,
		SeatSold:         trip.SoldSeats,
		SeatHeld:         trip.HeldSeats,
		SeatAvailable:    trip.AvailableSeats,
		Trip:             trip,
	}
	if b.State == domain.BookingSeatHeld || b.State == domain.BookingPaymentPending || b.State == domain.BookingConfirmed {
		st.HoldExpiresAt = b.HoldExpiresAt
		st.IdempotencyKey = b.IdempotencyKey
		if seats, err := s.store.LiveBookingSeats(ctx, b.ID); err == nil {
			st.Seats = seats
		}
	}
	position, total, ok, err := s.q.Position(ctx, trip.ID, b.UserID)
	if err != nil {
		s.log.Warn("queue position", "err", err, "trip_id", trip.ID)
	} else {
		st.WaitingTotal = total
		if ok {
			st.Position = position
			st.WaitingAhead = position - 1
			st.ETASeconds = s.estimateETA(ctx, trip, position)
		}
	}
	if admitted, err := s.q.AdmittedCount(ctx, trip.ID); err == nil {
		st.AdmittedSlots = admitted
	}
	return st, nil
}

// estimateETA uses observed hold turnover: waiting users are promoted in parallel
// with the admitted slots, so ETA ≈ position × average slot minutes / parallelism.
func (s *Service) estimateETA(ctx context.Context, trip *domain.Trip, position int64) int64 {
	avg := float64(trip.HoldTTLSeconds) / 5 // 5 min TTL → ~60 s payment
	if m, err := s.store.TripMetrics(ctx, trip.ID); err == nil && m.AvgHoldSeconds > 5 {
		avg = m.AvgHoldSeconds
	}
	if avg < 20 {
		avg = 20
	}
	if avg > 300 {
		avg = 300
	}
	parallel, _ := s.q.AdmittedCount(ctx, trip.ID)
	if parallel <= 0 && trip.HeldSeats > 0 {
		parallel = int64(trip.HeldSeats)
	}
	if unsold := int64(trip.TotalSeats - trip.SoldSeats); unsold > 0 && parallel > unsold {
		parallel = unsold
	}
	if parallel < 1 {
		parallel = 1
	}
	seconds := math.Ceil(float64(position) * avg / float64(parallel))
	if seconds > 3600 {
		seconds = 3600
	}
	return int64(seconds)
}

func (s *Service) LeaveQueue(ctx context.Context, tripID, userID string) error {
	b, err := s.store.ActiveBookingForUser(ctx, tripID, userID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.State == domain.BookingConfirmed {
		return fmt.Errorf("%w: confirmed bookings are a post-sale workflow", store.ErrConflict)
	}
	if _, err := s.store.ReleaseBooking(ctx, store.ReleaseInput{
		BookingID: b.ID,
		NewState:  domain.BookingCancelled,
		Code:      "left_queue",
		Reason:    "You left the queue; your seats were released.",
	}); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	if _, err := s.q.RemoveWaiting(ctx, tripID, userID); err != nil {
		s.log.Warn("remove waiting user", "err", err)
	}
	if err := s.q.RemoveAdmitted(ctx, tripID, userID); err != nil {
		s.log.Warn("remove admitted user", "err", err)
	}
	_ = s.q.PublishUser(ctx, userID, map[string]any{"type": "booking.updated", "trip_id": tripID})
	_ = s.q.PublishTrip(ctx, tripID, map[string]any{"type": "trip.updated", "trip_id": tripID})
	s.triggerOutbox()
	s.TriggerPromotion(tripID)
	return nil
}

// --- Payment orchestration ------------------------------------------------

func (s *Service) StartPayment(ctx context.Context, bookingID, userID, idempotencyKey string, prefill map[string]string) (*CheckoutSession, error) {
	b, err := s.store.GetBookingForUser(ctx, bookingID, userID)
	if err != nil {
		return nil, err
	}
	switch b.State {
	case domain.BookingConfirmed:
		return nil, ErrAlreadyPaid
	case domain.BookingSeatHeld, domain.BookingPaymentPending:
	default:
		return nil, ErrNoActiveHold
	}
	if idempotencyKey == "" || idempotencyKey != b.IdempotencyKey {
		return nil, ErrIdempotency
	}
	if b.HoldExpiresAt != nil && time.Now().After(*b.HoldExpiresAt) {
		return nil, ErrHoldExpired
	}

	existing, err := s.store.GetPaymentByBooking(ctx, bookingID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if existing != nil && existing.Status == domain.PaymentSuccess {
		return nil, ErrAlreadyPaid
	}

	var order *payment.Order
	if existing != nil {
		order = &payment.Order{ID: existing.GatewayOrderID, AmountPaise: existing.AmountPaise, Currency: existing.Currency}
	} else {
		// NOTE: this branch is only taken when no order exists for the booking.
		order, err = s.gateway.CreateOrder(ctx, payment.OrderRequest{
			AmountPaise: b.AmountPaise,
			Currency:    "INR",
			Receipt:     b.ID,
			Notes: map[string]string{
				"booking_id": b.ID,
				"trip_id":    b.TripID,
				"user_id":    b.UserID,
			},
			IdempotencyKey: b.IdempotencyKey,
		})
		if err != nil {
			return nil, fmt.Errorf("create gateway order: %w", err)
		}
		record, err := s.store.CreatePaymentOrder(ctx, b.ID, s.gateway.Name(), order.ID, b.IdempotencyKey, b.AmountPaise)
		if err != nil {
			return nil, err
		}
		// If a concurrent attempt won the unique booking->order insert, always use the
		// persisted order. The losing gateway order is never shown to the browser, so
		// it can never be the order the user pays against.
		order = &payment.Order{ID: record.GatewayOrderID, AmountPaise: record.AmountPaise, Currency: record.Currency}
	}

	b, err = s.store.MarkPaymentAttempt(ctx, b.ID)
	if err != nil {
		if errors.Is(err, store.ErrHoldLost) {
			return nil, ErrHoldExpired
		}
		return nil, err
	}
	pay, err := s.store.GetPaymentByBooking(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	trip, err := s.store.GetTrip(ctx, b.TripID)
	if err != nil {
		return nil, err
	}
	description := "Bus seats"
	if trip != nil {
		description = trip.OriginCity + " → " + trip.DestinationCity
	}
	checkout := s.gateway.Checkout(order, b.ID, prefill)
	checkout.Description = description
	_ = s.q.PublishUser(ctx, b.UserID, map[string]any{"type": "booking.updated", "trip_id": b.TripID})
	return &CheckoutSession{Booking: b, Payment: pay, Checkout: checkout}, nil
}

// VerifyCheckoutReturn is used by the browser return path (Razorpay Checkout handler or
// Stripe Checkout return URL). The webhook remains the authoritative convergence point;
// this makes the UI feel instant (and works behind private NAT) while keeping confirmation idempotent.
func (s *Service) VerifyCheckoutReturn(ctx context.Context, bookingID, userID, orderID, paymentID, signature string) (*store.PaymentSuccessResult, error) {
	if _, err := s.store.GetBookingForUser(ctx, bookingID, userID); err != nil {
		return nil, err
	}
	pay, err := s.store.GetPaymentByBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	switch gw := s.gateway.(type) {
	case *payment.RazorpayGateway:
		if pay.GatewayOrderID != orderID {
			return nil, store.ErrConflict
		}
		if !payment.VerifyCheckoutSignature(pay.GatewayOrderID, paymentID, signature, gw.KeySecret) {
			return nil, payment.ErrSignatureInvalid
		}
		return s.ApplyPaymentSuccess(ctx, store.PaymentSuccessInput{
			GatewayOrderID:   orderID,
			GatewayPaymentID: paymentID,
			AmountPaise:      pay.AmountPaise,
			RawEvent:         []byte(`{"source":"razorpay_checkout_handler"}`),
		})
	case *payment.StripeGateway:
		if orderID != "" && pay.GatewayOrderID != orderID {
			return nil, store.ErrConflict
		}
		status, pi, amount, err := gw.Status(ctx, pay.GatewayOrderID)
		if err != nil {
			return nil, err
		}
		if status != "paid" {
			return nil, fmt.Errorf("%w: stripe session status is %s", store.ErrConflict, status)
		}
		if amount == 0 {
			amount = pay.AmountPaise
		}
		return s.ApplyPaymentSuccess(ctx, store.PaymentSuccessInput{
			GatewayOrderID:   pay.GatewayOrderID,
			GatewayPaymentID: pi,
			AmountPaise:      amount,
			RawEvent:         []byte(`{"source":"stripe_return_verify"}`),
		})
	default:
		return nil, fmt.Errorf("%w: checkout-return verification is only used by Razorpay or Stripe", store.ErrConflict)
	}
}

func (s *Service) ApplyPaymentSuccess(ctx context.Context, in store.PaymentSuccessInput) (*store.PaymentSuccessResult, error) {
	res, err := s.store.ApplyPaymentSuccess(ctx, in)
	if err != nil {
		return nil, err
	}
	if res.Booking != nil {
		if err := s.q.RemoveAdmitted(ctx, res.TripID, res.Booking.UserID); err != nil {
			s.log.Warn("remove admitted slot after payment", "err", err, "trip_id", res.TripID)
		}
		_ = s.q.PublishUser(ctx, res.Booking.UserID, map[string]any{
			"type": "booking.updated", "trip_id": res.TripID, "state": res.Booking.State,
		})
	}
	_ = s.q.PublishTrip(ctx, res.TripID, map[string]any{"type": "trip.updated", "trip_id": res.TripID})
	s.triggerOutbox()
	if res.NeedsRefund {
		s.triggerRefunds()
	}
	if res.Completed {
		if err := s.purgeWaiters(ctx, res.TripID); err != nil {
			s.log.Warn("purge waiting queue", "err", err, "trip_id", res.TripID)
		}
	}
	return res, nil
}

func (s *Service) ApplyPaymentFailure(ctx context.Context, in store.PaymentFailureInput) (*store.PaymentFailureResult, error) {
	res, err := s.store.ApplyPaymentFailure(ctx, in)
	if err != nil {
		return nil, err
	}
	if res.Booking != nil {
		if err := s.q.RemoveAdmitted(ctx, res.TripID, res.Booking.UserID); err != nil {
			s.log.Warn("remove admitted slot after failure", "err", err, "trip_id", res.TripID)
		}
		_ = s.q.PublishUser(ctx, res.Booking.UserID, map[string]any{
			"type": "booking.updated", "trip_id": res.TripID, "state": res.Booking.State,
		})
	}
	_ = s.q.PublishTrip(ctx, res.TripID, map[string]any{"type": "trip.updated", "trip_id": res.TripID})
	s.triggerOutbox()
	if res.Released {
		s.TriggerPromotion(res.TripID)
	}
	return res, nil
}

func newIdempotencyKey() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("idem-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}
