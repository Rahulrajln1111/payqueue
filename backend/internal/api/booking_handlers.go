package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/store"
)

type Ticket struct {
	PNR         string    `json:"pnr"`
	BookingID   string    `json:"booking_id"`
	Passenger   string    `json:"passenger"`
	Operator    string    `json:"operator"`
	BusName     string    `json:"bus_name"`
	BusType     string    `json:"bus_type"`
	Origin      string    `json:"origin"`
	Destination string    `json:"destination"`
	DepartureAt time.Time `json:"departure_at"`
	ArrivalAt   time.Time `json:"arrival_at"`
	Seats       []string  `json:"seats"`
	AmountPaise int64     `json:"amount_paise"`
	IssuedAt    time.Time `json:"issued_at"`
}

type bookingView struct {
	Booking *domain.Booking     `json:"booking"`
	Trip    *domain.Trip        `json:"trip,omitempty"`
	Seats   []domain.BookedSeat `json:"seats"`
	Payment *domain.Payment     `json:"payment,omitempty"`
	Refund  *store.Refund       `json:"refund,omitempty"`
	Ticket  *Ticket             `json:"ticket,omitempty"`
}

func (s *Server) bookingView(r *http.Request, b *domain.Booking, includeTicket bool, tripCache map[string]*domain.Trip) (*bookingView, error) {
	view := &bookingView{Booking: b, Seats: []domain.BookedSeat{}}
	if tripCache != nil {
		view.Trip = tripCache[b.TripID]
	}
	if view.Trip == nil {
		if trip, err := s.store.GetTrip(r.Context(), b.TripID); err == nil {
			view.Trip = trip
			if tripCache != nil {
				tripCache[b.TripID] = trip
			}
		}
	}
	seats, err := s.store.LiveBookingSeats(r.Context(), b.ID)
	// Keep the array contract ([] not null) once a hold has been released.
	if err == nil && seats != nil {
		view.Seats = seats
	}
	if pay, err := s.store.GetPaymentByBooking(r.Context(), b.ID); err == nil {
		view.Payment = pay
	}
	if refund, rerr := s.store.RefundByBookingID(r.Context(), b.ID); rerr == nil {
		view.Refund = refund
	}
	if includeTicket && b.State == domain.BookingConfirmed && view.Trip != nil {
		view.Ticket, err = s.buildTicket(r, b, view.Trip, view.Seats)
		if err != nil {
			return nil, err
		}
	}
	return view, nil
}

func (s *Server) buildTicket(r *http.Request, b *domain.Booking, trip *domain.Trip, seats []domain.BookedSeat) (*Ticket, error) {
	user, err := s.store.GetUserByID(r.Context(), b.UserID)
	if err != nil {
		return nil, err
	}
	labels := make([]string, len(seats))
	for i, seat := range seats {
		labels[i] = seat.Label
	}
	issued := time.Now()
	if b.ConfirmedAt != nil {
		issued = *b.ConfirmedAt
	}
	return &Ticket{
		PNR:         s.pnr(b.ID),
		BookingID:   b.ID,
		Passenger:   user.FullName,
		Operator:    trip.OperatorName,
		BusName:     trip.BusName,
		BusType:     trip.BusType,
		Origin:      trip.OriginCity,
		Destination: trip.DestinationCity,
		DepartureAt: trip.DepartureAt,
		ArrivalAt:   trip.ArrivalAt,
		Seats:       labels,
		AmountPaise: b.AmountPaise,
		IssuedAt:    issued,
	}, nil
}

// pnr is deterministic per booking, so the same ticket always shows the same code.
func (s *Server) pnr(bookingID string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.JWTSecret))
	mac.Write([]byte("ticket:" + bookingID))
	sum := strings.ToUpper(hex.EncodeToString(mac.Sum(nil)))
	return "PQ" + sum[:8]
}

func (s *Server) handleListBookings(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	bookings, err := s.store.ListBookingsForUser(r.Context(), user.ID, 40)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load your bookings.")
		return
	}
	tripCache := make(map[string]*domain.Trip, len(bookings))
	views := make([]*bookingView, 0, len(bookings))
	for i := range bookings {
		v, err := s.bookingView(r, &bookings[i], false, tripCache)
		if err != nil {
			continue
		}
		views = append(views, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bookings": views})
}

func (s *Server) handleGetBooking(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	b, err := s.store.GetBookingForUser(r.Context(), r.PathValue("id"), user.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "BOOKING_NOT_FOUND", "That booking does not exist.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the booking.")
		return
	}
	view, err := s.bookingView(r, b, b.State == domain.BookingConfirmed, nil)
	if err != nil {
		s.log.Error("build booking view", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the booking.")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePay(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" {
		writeError(w, r, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED",
			"Missing Idempotency-Key. Use the key issued with your seat hold.")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), user.ID)
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Session is no longer valid.")
		return
	}
	prefill := map[string]string{"name": u.FullName, "email": u.Email}
	if u.Phone != "" {
		prefill["contact"] = u.Phone
	}
	session, err := s.svc.StartPayment(r.Context(), r.PathValue("id"), user.ID, idemKey, prefill)
	switch {
	case errors.Is(err, booking.ErrIdempotency):
		writeError(w, r, http.StatusUnprocessableEntity, "IDEMPOTENCY_MISMATCH",
			"That Idempotency-Key was not issued for this hold.")
		return
	case errors.Is(err, booking.ErrHoldExpired), errors.Is(err, booking.ErrNoActiveHold):
		writeError(w, r, http.StatusConflict, "HOLD_EXPIRED", "Your seat hold is no longer active. Rejoin the sale.")
		return
	case errors.Is(err, booking.ErrAlreadyPaid):
		writeError(w, r, http.StatusConflict, "ALREADY_PAID", "This booking is already paid.")
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "BOOKING_NOT_FOUND", "That booking does not exist.")
		return
	case err != nil:
		s.log.Error("start payment", "err", err, "booking_id", r.PathValue("id"))
		writeError(w, r, http.StatusBadGateway, "GATEWAY_UNAVAILABLE",
			"The payment gateway could not create an order. Your seat is still held; try again.")
		return
	}
	s.metrics.Inc("pq_checkout_started_total", map[string]string{"gateway": session.Checkout.Gateway})
	writeJSON(w, http.StatusOK, session)
}

type verifyPaymentRequest struct {
	OrderID         string `json:"razorpay_order_id"`
	PaymentID       string `json:"razorpay_payment_id"`
	Signature       string `json:"razorpay_signature"`
	StripeSessionID string `json:"stripe_session_id"`
}

func (s *Server) handleVerifyPayment(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	var req verifyPaymentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
		return
	}
	orderID := req.OrderID
	if orderID == "" {
		orderID = req.StripeSessionID
	}
	_, err := s.svc.VerifyCheckoutReturn(r.Context(), r.PathValue("id"), user.ID,
		orderID, req.PaymentID, req.Signature)
	switch {
	case errors.Is(err, payment.ErrSignatureInvalid):
		writeError(w, r, http.StatusBadRequest, "SIGNATURE_INVALID",
			"Payment signature verification failed. The booking was not confirmed.")
		return
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "BOOKING_NOT_FOUND", "That booking does not exist.")
		return
	case err != nil:
		s.log.Error("verify checkout return", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not verify the payment.")
		return
	}
	b, err := s.store.GetBookingForUser(r.Context(), r.PathValue("id"), user.ID)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the booking.")
		return
	}
	view, err := s.bookingView(r, b, true, nil)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the booking.")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	b, err := s.store.GetBookingForUser(r.Context(), r.PathValue("id"), user.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "BOOKING_NOT_FOUND", "That booking does not exist.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the booking.")
		return
	}
	if b.State != domain.BookingConfirmed {
		writeError(w, r, http.StatusConflict, "NOT_CONFIRMED", "The ticket is issued only after payment is confirmed.")
		return
	}
	trip, err := s.store.GetTrip(r.Context(), b.TripID)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the trip.")
		return
	}
	seats, err := s.store.LiveBookingSeats(r.Context(), b.ID)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the seats.")
		return
	}
	ticket, err := s.buildTicket(r, b, trip, seats)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not build the ticket.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket})
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	items, err := s.store.ListNotifications(r.Context(), user.ID, 30)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load notifications.")
		return
	}
	unread, _ := s.store.UnreadNotificationCount(r.Context(), user.ID)
	writeJSON(w, http.StatusOK, map[string]any{"notifications": items, "unread": unread})
}

func (s *Server) handleNotificationsRead(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if err := s.store.MarkNotificationsRead(r.Context(), user.ID); err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not update notifications.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
