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
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"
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
	BoardingPoint    string
	DroppingPoint    string
	Passengers       []domain.Passenger
	LBTimestampNs    int64
	RequestTimestamp time.Time
}

type ConfirmedSummary struct {
	BookingID     string              `json:"booking_id"`
	AmountPaise   int64               `json:"amount_paise"`
	SeatCount     int                 `json:"seat_count"`
	Seats         []domain.BookedSeat `json:"seats"`
	BoardingPoint string              `json:"boarding_point,omitempty"`
	DroppingPoint string              `json:"dropping_point,omitempty"`
	ConfirmedAt   *time.Time          `json:"confirmed_at,omitempty"`
}

type QueueStatus struct {
	TripID             string              `json:"trip_id"`
	BookingID          string              `json:"booking_id,omitempty"`
	State              domain.BookingState `json:"state"`
	Position           int64               `json:"position"`
	WaitingAhead       int64               `json:"waiting_ahead"`
	WaitingTotal       int64               `json:"waiting_total"`
	AdmittedSlots      int64               `json:"admitted_slots"`
	ETASeconds         int64               `json:"eta_seconds"`
	QueueToken         int64               `json:"queue_token"`
	LBTimestampNs      int64               `json:"lb_timestamp_ns,omitempty"`
	RequestTimestamp   *time.Time          `json:"request_timestamp,omitempty"`
	SeatCount          int                 `json:"seat_count"`
	RequestedSeatIDs   []string            `json:"requested_seat_ids,omitempty"`
	Seats              []domain.BookedSeat `json:"seats,omitempty"`
	ConfirmedBookings  []ConfirmedSummary  `json:"confirmed_bookings,omitempty"`
	YourSeatIDs        []string            `json:"your_seat_ids,omitempty"`
	RemainingAllowance int                 `json:"remaining_allowance"`
	MaxSeatsPerBooking int                 `json:"max_seats_per_booking"`
	HoldExpiresAt      *time.Time          `json:"hold_expires_at,omitempty"`
	IdempotencyKey     string              `json:"idempotency_key,omitempty"`
	AmountPaise        int64               `json:"amount_paise"`
	SeatCapacity       int                 `json:"seat_capacity"`
	SeatSold           int                 `json:"seat_sold"`
	SeatHeld           int                 `json:"seat_held"`
	SeatAvailable      int                 `json:"seat_available"`
	Trip               *domain.Trip        `json:"trip,omitempty"`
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

	gwMu        sync.RWMutex
	gwSettings  *store.PaymentSettings
	gwExpiresAt time.Time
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
func (s *Service) Gateway() payment.Gateway         { return s.ActiveGateway(context.Background()) }

func (s *Service) InvalidateGatewayCache() {
	s.gwMu.Lock()
	s.gwExpiresAt = time.Time{}
	s.gwMu.Unlock()
}

func (s *Service) loadPaymentSettings(ctx context.Context) *store.PaymentSettings {
	now := time.Now()
	s.gwMu.RLock()
	if s.gwSettings != nil && now.Before(s.gwExpiresAt) {
		cached := *s.gwSettings
		s.gwMu.RUnlock()
		return &cached
	}
	s.gwMu.RUnlock()

	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ps, err := s.store.GetPaymentSettings(readCtx, s.cfg.JWTSecret)
	if err != nil {
		return nil
	}
	s.gwMu.Lock()
	s.gwSettings = ps
	s.gwExpiresAt = time.Now().Add(2500 * time.Millisecond)
	s.gwMu.Unlock()
	return ps
}

// GatewayFor resolves a specific gateway ("mock", "razorpay", "stripe") using runtime DB
// settings (falling back to env config), so webhooks and refunds continue to work for
// historical orders even after the admin switches the active checkout mode.
func (s *Service) GatewayFor(ctx context.Context, name string) (payment.Gateway, bool) {
	ps := s.loadPaymentSettings(ctx)
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mock":
		if s.gateway != nil && s.gateway.Name() == "mock" {
			return s.gateway, true
		}
		gw := payment.NewMockGateway(s.cfg.MockGatewayURL, s.cfg.MockGatewayKeyID,
			s.cfg.MockGatewayKeySecret, s.cfg.MockWebhookSecret)
		gw.PublicURL = s.cfg.MockGatewayPublicURL
		return gw, true
	case "razorpay":
		if ps != nil && ps.RazorpayKeyID != "" && ps.RazorpayKeySecret != "" {
			return payment.NewRazorpayGateway(ps.RazorpayKeyID, ps.RazorpayKeySecret,
				ps.RazorpayWebhookSecret, s.cfg.RazorpayAPIBase), true
		}
		if s.gateway != nil && s.gateway.Name() == "razorpay" {
			return s.gateway, true
		}
		if s.cfg.RazorpayKeyID != "" && s.cfg.RazorpayKeySecret != "" {
			return payment.NewRazorpayGateway(s.cfg.RazorpayKeyID, s.cfg.RazorpayKeySecret,
				s.cfg.RazorpayWebhookSecret, s.cfg.RazorpayAPIBase), true
		}
		return nil, false
	case "stripe":
		if ps != nil && ps.StripeSecretKey != "" {
			return payment.NewStripeGateway(ps.StripeSecretKey, ps.StripePublishableKey,
				ps.StripeWebhookSecret, s.cfg.PublicBaseURL, s.cfg.StripeAPIBase), true
		}
		if s.gateway != nil && s.gateway.Name() == "stripe" {
			return s.gateway, true
		}
		if s.cfg.StripeSecretKey != "" {
			return payment.NewStripeGateway(s.cfg.StripeSecretKey, s.cfg.StripePublishableKey,
				s.cfg.StripeWebhookSecret, s.cfg.PublicBaseURL, s.cfg.StripeAPIBase), true
		}
		return nil, false
	default:
		return nil, false
	}
}

// ActiveGateway returns the gateway currently selected by the admin for new checkouts.
func (s *Service) ActiveGateway(ctx context.Context) payment.Gateway {
	ps := s.loadPaymentSettings(ctx)
	if ps != nil && ps.ActiveGateway != "" {
		if gw, ok := s.GatewayFor(ctx, ps.ActiveGateway); ok {
			return gw
		}
	}
	return s.gateway
}

// TestGatewayConnection performs a live connectivity & authentication check against a gateway.
func (s *Service) TestGatewayConnection(ctx context.Context, provider string, override store.UpdatePaymentSettingsInput) (map[string]any, error) {
	ps, err := s.store.GetPaymentSettings(ctx, s.cfg.JWTSecret)
	if err != nil {
		ps = &store.PaymentSettings{ActiveGateway: "mock"}
	}
	target := strings.ToLower(strings.TrimSpace(provider))
	if target == "" {
		target = ps.ActiveGateway
	}
	client := &http.Client{Timeout: 8 * time.Second}

	switch target {
	case "mock":
		gw, _ := s.GatewayFor(ctx, "mock")
		order, err := gw.CreateOrder(ctx, payment.OrderRequest{
			AmountPaise: 100,
			Currency:    "INR",
			Receipt:     "admin-connectivity-test",
		})
		if err != nil {
			return nil, fmt.Errorf("Sandbox PSP unreachable: %w", err)
		}
		return map[string]any{
			"ok":      true,
			"gateway": "mock",
			"mode":    "simulation",
			"message": fmt.Sprintf("Sandbox PSP healthy — dry-run ₹1 order %s created.", order.ID),
		}, nil

	case "razorpay":
		keyID := ps.RazorpayKeyID
		keySecret := ps.RazorpayKeySecret
		if override.RazorpayKeyID != nil && strings.TrimSpace(*override.RazorpayKeyID) != "" {
			keyID = strings.TrimSpace(*override.RazorpayKeyID)
		}
		if override.RazorpayKeySecret != nil && strings.TrimSpace(*override.RazorpayKeySecret) != "" {
			keySecret = strings.TrimSpace(*override.RazorpayKeySecret)
		}
		if keyID == "" || keySecret == "" {
			return nil, fmt.Errorf("%w: enter Razorpay Key ID and Key Secret first", store.ErrConflict)
		}
		apiBase := strings.TrimRight(s.cfg.RazorpayAPIBase, "/")
		if apiBase == "" {
			apiBase = "https://api.razorpay.com"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/v1/orders?count=1", nil)
		if err != nil {
			return nil, err
		}
		req.SetBasicAuth(keyID, keySecret)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("Razorpay network error: %w", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("Razorpay rejected credentials (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		mode := "test"
		if strings.HasPrefix(keyID, "rzp_live_") {
			mode = "live"
		}
		return map[string]any{
			"ok":      true,
			"gateway": "razorpay",
			"mode":    mode,
			"message": fmt.Sprintf("Razorpay %s credentials verified (%s) — ready to settle to your linked bank account.", strings.ToUpper(mode), keyID),
		}, nil

	case "stripe":
		secretKey := ps.StripeSecretKey
		if override.StripeSecretKey != nil && strings.TrimSpace(*override.StripeSecretKey) != "" {
			secretKey = strings.TrimSpace(*override.StripeSecretKey)
		}
		if secretKey == "" {
			return nil, fmt.Errorf("%w: enter Stripe Secret Key first", store.ErrConflict)
		}
		apiBase := strings.TrimRight(s.cfg.StripeAPIBase, "/")
		if apiBase == "" {
			apiBase = "https://api.stripe.com"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/v1/balance", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+secretKey)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("Stripe network error: %w", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("Stripe rejected credentials (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		mode := "test"
		if strings.HasPrefix(secretKey, "sk_live_") {
			mode = "live"
		}
		return map[string]any{
			"ok":      true,
			"gateway": "stripe",
			"mode":    mode,
			"message": fmt.Sprintf("Stripe %s credentials verified — ready to settle to your connected bank account.", strings.ToUpper(mode)),
		}, nil

	default:
		return nil, fmt.Errorf("%w: unknown gateway %q", store.ErrConflict, target)
	}
}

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
	valid := make(map[string]domain.Seat, len(seats))
	for _, seat := range seats {
		valid[seat.ID] = seat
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
	maxPerBooking := trip.MaxSeatsPerUser
	if maxPerBooking <= 0 {
		maxPerBooking = 6
	}
	if user.MaxSeatsPerBooking > 0 && user.MaxSeatsPerBooking < maxPerBooking {
		maxPerBooking = user.MaxSeatsPerBooking
	}
	if req.SeatCount > maxPerBooking {
		req.SeatCount = maxPerBooking
	}
	if len(requested) > req.SeatCount {
		requested = requested[:req.SeatCount]
	}

	var estAmount int64
	for _, id := range requested {
		estAmount += valid[id].FarePaise
	}
	if len(requested) < req.SeatCount {
		estAmount += int64(req.SeatCount-len(requested)) * trip.BaseFarePaise
	}

	boardingPoint := req.BoardingPoint
	if boardingPoint == "" && len(trip.BoardingPoints) > 0 {
		boardingPoint = trip.BoardingPoints[0]
	}
	droppingPoint := req.DroppingPoint
	if droppingPoint == "" && len(trip.DroppingPoints) > 0 {
		droppingPoint = trip.DroppingPoints[0]
	}
	passengers := make([]domain.Passenger, 0, req.SeatCount)
	for i := 0; i < req.SeatCount; i++ {
		var p domain.Passenger
		if i < len(req.Passengers) {
			p = req.Passengers[i]
		}
		if p.Name == "" {
			if i == 0 && user.FullName != "" {
				p.Name = user.FullName
			} else {
				p.Name = fmt.Sprintf("Passenger %d", i+1)
			}
		}
		if p.Age < 0 || p.Age > 120 {
			p.Age = 0
		}
		passengers = append(passengers, p)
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
		AmountPaise:      estAmount,
		BoardingPoint:    boardingPoint,
		DroppingPoint:    droppingPoint,
		Passengers:       passengers,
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
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if b != nil {
		return s.statusFor(ctx, trip, b)
	}

	st := &QueueStatus{
		TripID:        tripID,
		State:         "",
		SeatCapacity:  trip.TotalSeats,
		SeatSold:      trip.SoldSeats,
		SeatHeld:      trip.HeldSeats,
		SeatAvailable: trip.AvailableSeats,
		Trip:          trip,
	}
	s.populateUserTripSummary(ctx, trip, userID, st)
	if admitted, aErr := s.q.AdmittedCount(ctx, trip.ID); aErr == nil {
		st.AdmittedSlots = admitted
	}
	if _, total, _, pErr := s.q.Position(ctx, trip.ID, userID); pErr == nil {
		st.WaitingTotal = total
	}
	// If the user already owns CONFIRMED ticket(s) on this bus (and has no new active queue slot),
	// surface their confirmed summary while still letting them book remaining seats!
	if len(st.ConfirmedBookings) > 0 {
		var totalAmt int64
		var totalSeats int
		var combinedSeats []domain.BookedSeat
		for _, cb := range st.ConfirmedBookings {
			totalAmt += cb.AmountPaise
			totalSeats += cb.SeatCount
			combinedSeats = append(combinedSeats, cb.Seats...)
		}
		st.State = domain.BookingConfirmed
		st.BookingID = st.ConfirmedBookings[0].BookingID
		st.AmountPaise = totalAmt
		st.SeatCount = totalSeats
		st.Seats = combinedSeats
		return st, nil
	}
	// Otherwise surface the latest terminal outcome (FAILED / EXPIRED / SOLD_OUT / CANCELLED) if any.
	if term, tErr := s.store.LatestTerminalBookingForUserTrip(ctx, tripID, userID); tErr == nil && term != nil {
		st.State = term.State
		st.BookingID = term.ID
		st.AmountPaise = term.AmountPaise
		st.SeatCount = term.SeatCount
	}
	return st, nil
}

func (s *Service) populateUserTripSummary(ctx context.Context, trip *domain.Trip, userID string, st *QueueStatus) {
	maxPerBooking := trip.MaxSeatsPerUser
	if maxPerBooking <= 0 {
		maxPerBooking = 6
	}
	if u, err := s.store.GetUserByID(ctx, userID); err == nil && u.MaxSeatsPerBooking > 0 && u.MaxSeatsPerBooking < maxPerBooking {
		maxPerBooking = u.MaxSeatsPerBooking
	}
	st.MaxSeatsPerBooking = maxPerBooking
	st.RemainingAllowance = maxPerBooking

	confirmed, err := s.store.ConfirmedBookingsForUserTrip(ctx, trip.ID, userID)
	if err != nil || len(confirmed) == 0 {
		return
	}
	summaries := make([]ConfirmedSummary, 0, len(confirmed))
	yourSeats := make([]string, 0, len(confirmed)*2)
	for _, cb := range confirmed {
		cSeats, _ := s.store.LiveBookingSeats(ctx, cb.ID)
		for _, seat := range cSeats {
			yourSeats = append(yourSeats, seat.SeatID)
		}
		summaries = append(summaries, ConfirmedSummary{
			BookingID:     cb.ID,
			AmountPaise:   cb.AmountPaise,
			SeatCount:     cb.SeatCount,
			Seats:         cSeats,
			BoardingPoint: cb.BoardingPoint,
			DroppingPoint: cb.DroppingPoint,
			ConfirmedAt:   cb.ConfirmedAt,
		})
	}
	st.ConfirmedBookings = summaries
	st.YourSeatIDs = yourSeats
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
		RequestedSeatIDs: b.RequestedSeats,
		AmountPaise:      b.AmountPaise,
		SeatCapacity:     trip.TotalSeats,
		SeatSold:         trip.SoldSeats,
		SeatHeld:         trip.HeldSeats,
		SeatAvailable:    trip.AvailableSeats,
		Trip:             trip,
	}
	s.populateUserTripSummary(ctx, trip, b.UserID, st)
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
		return fmt.Errorf("%w: use POST /api/v1/bookings/{id}/cancel for confirmed tickets", store.ErrConflict)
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

// PreviewCancellation returns the exact refund slab calculation for cancelling all or selected seats.
func (s *Service) PreviewCancellation(ctx context.Context, bookingID, userID string, seatIDs []string) (*domain.CancellationPreview, error) {
	b, err := s.store.GetBookingForUser(ctx, bookingID, userID)
	if err != nil {
		return nil, err
	}
	if b.State != domain.BookingConfirmed {
		return nil, store.ErrConflict
	}
	trip, err := s.store.GetTrip(ctx, b.TripID)
	if err != nil {
		return nil, err
	}
	liveSeats, err := s.store.LiveBookingSeats(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	var baseAmount int64
	if len(seatIDs) == 0 {
		baseAmount = b.AmountPaise
	} else {
		want := make(map[string]bool, len(seatIDs))
		for _, id := range seatIDs {
			want[id] = true
		}
		matched := 0
		for _, st := range liveSeats {
			if want[st.SeatID] {
				baseAmount += st.FarePaise
				matched++
			}
		}
		if matched == 0 || matched != len(want) {
			return nil, store.ErrConflict
		}
	}
	preview := store.ComputeCancellationPreview(baseAmount, trip.DepartureAt, time.Now().UTC())
	return &preview, nil
}

// CancelBooking cancels all or selected seats of a CONFIRMED ticket, processes the PSP refund
// immediately when possible, and triggers waiting-queue promotion into the newly freed seats.
func (s *Service) CancelBooking(ctx context.Context, bookingID, userID string, seatIDs []string, reason string) (*store.CancelBookingResult, error) {
	res, err := s.store.CancelConfirmedBooking(ctx, store.CancelBookingInput{
		BookingID: bookingID,
		UserID:    userID,
		SeatIDs:   seatIDs,
		Reason:    reason,
	})
	if err != nil {
		return nil, err
	}
	s.incMetric("pq_bookings_cancelled_total", nil)
	// Attempt synchronous refund settlement so the user immediately gets their gateway refund reference;
	// if the PSP is momentarily slow, refundLoop retries durably in the background.
	if res.RefundID != "" {
		refundCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		s.ProcessRefundsOnce(refundCtx)
		cancel()
		s.triggerRefunds()
	}
	_ = s.q.PublishUser(ctx, userID, map[string]any{
		"type": "booking.updated", "trip_id": res.TripID, "state": res.Booking.State,
	})
	_ = s.q.PublishTrip(ctx, res.TripID, map[string]any{"type": "trip.updated", "trip_id": res.TripID})
	s.triggerOutbox()
	s.TriggerPromotion(res.TripID)
	return res, nil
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

	activeGw := s.ActiveGateway(ctx)
	if existing != nil && existing.Gateway != "" {
		if gwForExisting, ok := s.GatewayFor(ctx, existing.Gateway); ok {
			activeGw = gwForExisting
		}
	}

	var order *payment.Order
	if existing != nil {
		order = &payment.Order{ID: existing.GatewayOrderID, AmountPaise: existing.AmountPaise, Currency: existing.Currency}
	} else {
		// NOTE: this branch is only taken when no order exists for the booking.
		order, err = activeGw.CreateOrder(ctx, payment.OrderRequest{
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
		record, err := s.store.CreatePaymentOrder(ctx, b.ID, activeGw.Name(), order.ID, b.IdempotencyKey, b.AmountPaise)
		if err != nil {
			return nil, err
		}
		order = &payment.Order{ID: record.GatewayOrderID, AmountPaise: record.AmountPaise, Currency: record.Currency, CheckoutURL: order.CheckoutURL}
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
	checkout := activeGw.Checkout(order, b.ID, prefill)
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
	targetGw, ok := s.GatewayFor(ctx, pay.Gateway)
	if !ok {
		targetGw = s.ActiveGateway(ctx)
	}
	switch gw := targetGw.(type) {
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


// ResetDemo clears synthetic demo.*@payqueue.dev riders (or performs a full trip reset
// in DEV_MODE when fullTripReset is true), rebuilds Redis queue state from PostgreSQL,
// and triggers immediate promotion for any real waiting riders.
func (s *Service) ResetDemo(ctx context.Context, tripID string, fullTripReset bool, actorID string) (*store.DemoResetResult, error) {
	res, err := s.store.ResetDemoBookings(ctx, tripID, fullTripReset)
	if err != nil {
		return nil, err
	}
	for _, tid := range res.AffectedTrips {
		snap, sErr := s.store.QueueSnapshot(ctx, tid)
		if sErr == nil {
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
				labels := make([]string, len(seats))
				for i, st := range seats {
					labels[i] = st.Label
				}
				exp := time.Time{}
				if a.HoldExpiresAt != nil {
					exp = *a.HoldExpiresAt
				}
				slots = append(slots, queue.AdmittedSlot{
					BookingID: a.BookingID, UserID: a.UserID, Token: a.Token,
					SeatCount: len(seats), Seats: labels, HoldExpiresAt: exp,
				})
			}
			_ = s.q.Rebuild(ctx, tid, snap.MaxToken, waiting, slots)
		}
		_ = s.q.PublishTrip(ctx, tid, map[string]any{"type": "trip.updated", "trip_id": tid})
		s.TriggerPromotion(tid)
	}
	_ = s.store.InsertAudit(ctx, actorID, tripID, "admin.demo_reset", map[string]any{
		"full_reset":     fullTripReset,
		"affected_trips": len(res.AffectedTrips),
		"released_holds": res.ReleasedHolds,
		"cleared_wait":   res.ClearedWaiting,
	})
	return res, nil
}
