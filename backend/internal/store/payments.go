package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/payqueue/busqueue/internal/domain"
)

const paymentColumns = `id, booking_id, gateway, gateway_order_id, gateway_payment_id, amount_paise,
	currency, status, attempts, failure_reason, created_at`

// CreatePaymentOrder records the gateway order exactly once per booking hold.
// Repeated pay attempts reuse the same gateway order (Razorpay allows retries against
// one order), so the user's money and the seat hold stay on the same idempotency key.
func (s *Store) CreatePaymentOrder(ctx context.Context, bookingID, gateway, orderID, idemKey string, amountPaise int64) (*domain.Payment, error) {
	const q = `
		INSERT INTO payment_transactions (booking_id, gateway, gateway_order_id, amount_paise, status, idempotency_key)
		VALUES ($1, $2, $3, $4, 'CREATED', $5)
		ON CONFLICT (booking_id) DO NOTHING
		RETURNING ` + paymentColumns
	p, err := scanPayment(s.Pool.QueryRow(ctx, q, bookingID, gateway, orderID, amountPaise, idemKey))
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("create payment order: %w", err)
	}
	return s.GetPaymentByBooking(ctx, bookingID)
}

func (s *Store) GetPaymentByBooking(ctx context.Context, bookingID string) (*domain.Payment, error) {
	if !validUUID(bookingID) {
		return nil, ErrNotFound
	}
	p, err := scanPayment(s.Pool.QueryRow(ctx,
		`SELECT `+paymentColumns+` FROM payment_transactions WHERE booking_id = $1`, bookingID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) GetPaymentByOrder(ctx context.Context, orderID string) (*domain.Payment, error) {
	p, err := scanPayment(s.Pool.QueryRow(ctx,
		`SELECT `+paymentColumns+` FROM payment_transactions WHERE gateway_order_id = $1`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// MarkPaymentAttempt moves a held booking to PAYMENT_PENDING. It is idempotent and
// refuses when the hold has already lapsed, so the checkout cannot outlive the seat.
func (s *Store) MarkPaymentAttempt(ctx context.Context, bookingID string) (*domain.Booking, error) {
	if !validUUID(bookingID) {
		return nil, ErrNotFound
	}
	var out *domain.Booking
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var tripID string
		if err := tx.QueryRow(ctx, `SELECT trip_id FROM bookings WHERE id = $1`, bookingID).Scan(&tripID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := lockTrip(ctx, tx, tripID); err != nil {
			return err
		}
		var expired bool
		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 FOR UPDATE`, bookingID))
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx,
			`SELECT hold_expires_at IS NOT NULL AND hold_expires_at <= now() FROM bookings WHERE id = $1`,
			bookingID).Scan(&expired); err != nil {
			return err
		}
		switch b.State {
		case domain.BookingPaymentPending:
			if expired {
				return ErrHoldLost
			}
			if _, err := tx.Exec(ctx, `
				UPDATE payment_transactions
				SET status = CASE WHEN status = 'CREATED' THEN 'PENDING' ELSE status END,
				    attempts = attempts + 1, updated_at = now()
				WHERE booking_id = $1`, bookingID); err != nil {
				return err
			}
			out = b
			return nil
		case domain.BookingSeatHeld:
			if expired {
				return ErrHoldLost
			}
		default:
			return ErrHoldLost
		}
		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings SET state = 'PAYMENT_PENDING', version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING `+bookingColumns, bookingID))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE payment_transactions
			SET status = CASE WHEN status = 'CREATED' THEN 'PENDING' ELSE status END,
			    attempts = attempts + 1, updated_at = now()
			WHERE booking_id = $1`, bookingID); err != nil {
			return err
		}
		out = updated
		return nil
	})
	return out, err
}

type PaymentSuccessInput struct {
	GatewayOrderID   string
	GatewayPaymentID string
	AmountPaise      int64
	RawEvent         []byte
}

type PaymentSuccessResult struct {
	Booking      *domain.Booking
	Seats        []domain.BookedSeat
	TripID       string
	AlreadyFinal bool
	NeedsRefund  bool
	RefundReason string
	Completed    bool
	TotalSeats   int
	SoldSeats    int
}

// ApplyPaymentSuccess is the single idempotent convergence point for gateway success
// (checkout callback, webhook, or reconciliation poll). It confirms the seat only when
// the hold is still live; a capture that arrives after expiry is refunded instead.
func (s *Store) ApplyPaymentSuccess(ctx context.Context, in PaymentSuccessInput) (*PaymentSuccessResult, error) {
	var out *PaymentSuccessResult
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var bookingID string
		if err := tx.QueryRow(ctx,
			`SELECT booking_id FROM payment_transactions WHERE gateway_order_id = $1`,
			in.GatewayOrderID).Scan(&bookingID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var tripID string
		if err := tx.QueryRow(ctx, `SELECT trip_id FROM bookings WHERE id = $1`, bookingID).Scan(&tripID); err != nil {
			return err
		}
		if err := lockTrip(ctx, tx, tripID); err != nil {
			return err
		}

		var txStatus string
		var txAmount int64
		var gateway string
		if err := tx.QueryRow(ctx, `
			SELECT status, amount_paise, gateway FROM payment_transactions
			WHERE gateway_order_id = $1 FOR UPDATE`, in.GatewayOrderID).
			Scan(&txStatus, &txAmount, &gateway); err != nil {
			return err
		}
		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 FOR UPDATE`, bookingID))
		if err != nil {
			return err
		}
		if in.AmountPaise > 0 && in.AmountPaise != txAmount {
			return fmt.Errorf("%w: captured amount %d does not match order amount %d",
				ErrConflict, in.AmountPaise, txAmount)
		}

		seats, err := txBookingSeats(ctx, tx, bookingID)
		if err != nil {
			return err
		}
		out = &PaymentSuccessResult{Booking: b, Seats: seats, TripID: tripID}

		if txStatus == string(domain.PaymentSuccess) || txStatus == string(domain.PaymentRefunded) {
			out.AlreadyFinal = true
			return nil
		}

		setTxSuccess := func() error {
			raw := in.RawEvent
			if len(raw) == 0 {
				raw = []byte(`{}`)
			}
			_, err := tx.Exec(ctx, `
				UPDATE payment_transactions
				SET status = 'SUCCESS', gateway_payment_id = $2, failure_reason = '',
				    last_event = $3, updated_at = now()
				WHERE gateway_order_id = $1`, in.GatewayOrderID, in.GatewayPaymentID, string(raw))
			return err
		}

		if b.State == domain.BookingConfirmed {
			out.AlreadyFinal = true
			return setTxSuccess()
		}

		var expired bool
		if err := tx.QueryRow(ctx,
			`SELECT hold_expires_at IS NOT NULL AND hold_expires_at <= now() FROM bookings WHERE id = $1`,
			bookingID).Scan(&expired); err != nil {
			return err
		}

		// Late capture: the hold is gone (expired, failed or purged) but money arrived.
		// Release any residual hold and queue an automatic refund; never confirm a seat.
		if b.State != domain.BookingSeatHeld && b.State != domain.BookingPaymentPending || expired {
			if err := releaseHeldSeats(ctx, tx, bookingID); err != nil {
				return err
			}
			if !b.State.IsTerminal() {
				if _, err := tx.Exec(ctx, `
					UPDATE bookings SET state = 'EXPIRED', failure_code = 'hold_expired',
					       hold_expires_at = NULL, version = version + 1, updated_at = now()
					WHERE id = $1`, bookingID); err != nil {
					return err
				}
			}
			if err := setTxSuccess(); err != nil {
				return err
			}
			reason := "payment captured after the seat hold expired"
			if _, err := tx.Exec(ctx, `
				INSERT INTO refunds (booking_id, payment_id, gateway, amount_paise, reason, status)
				VALUES ($1, $2, $3, $4, $5, 'PENDING')
				ON CONFLICT (booking_id) WHERE reason = 'payment captured after the seat hold expired'
				DO UPDATE SET payment_id = EXCLUDED.payment_id
				WHERE refunds.payment_id = ''`,
				bookingID, in.GatewayPaymentID, gateway, txAmount, reason); err != nil {
				return err
			}
			if err := notify(ctx, tx, b.UserID, tripID, "refund_initiated",
				"Payment refunded", "Your payment arrived after the seat hold expired, so a full refund has been initiated."); err != nil {
				return err
			}
			if err := emit(ctx, tx, "payment.late_captured", bookingID, map[string]any{
				"booking_id": bookingID, "gateway_order_id": in.GatewayOrderID,
				"gateway_payment_id": in.GatewayPaymentID, "amount_paise": txAmount,
			}); err != nil {
				return err
			}
			out.NeedsRefund = true
			out.RefundReason = reason
			return nil
		}

		// Live hold: CAS every held seat to SOLD and confirm the booking.
		tag, err := tx.Exec(ctx, `
			UPDATE seats SET status = 'SOLD', hold_expires_at = NULL, version = version + 1
			WHERE booking_id = $1 AND status = 'HELD'`, bookingID)
		if err != nil {
			return err
		}
		if int(tag.RowsAffected()) != b.SeatCount {
			return fmt.Errorf("%w: expected %d held seats, found %d", ErrConflict, b.SeatCount, tag.RowsAffected())
		}
		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings SET state = 'CONFIRMED', confirmed_at = now(), hold_expires_at = NULL,
			       failure_code = '', version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING `+bookingColumns, bookingID))
		if err != nil {
			return err
		}
		if err := setTxSuccess(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries SET state = 'PAID', terminal_at = now()
			WHERE trip_id = $1 AND user_id = $2 AND state IN ('WAITING', 'ADMITTED')`,
			tripID, b.UserID); err != nil {
			return err
		}

		var total, sold int
		if err := tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE status = 'SOLD')
			FROM seats WHERE trip_id = $1`, tripID).Scan(&total, &sold); err != nil {
			return err
		}
		completed := sold == total
		if completed {
			if _, err := tx.Exec(ctx, `
				UPDATE trips SET status = 'COMPLETE', updated_at = now()
				WHERE id = $1 AND status = 'OPEN'`, tripID); err != nil {
				return err
			}
		}
		labels := make([]string, len(seats))
		for i, seat := range seats {
			labels[i] = seat.Label
		}
		if err := notify(ctx, tx, b.UserID, tripID, "booking_confirmed",
			"Booking confirmed", fmt.Sprintf("Seats %s confirmed. Your e-ticket is ready.", joinLabels(labels))); err != nil {
			return err
		}
		if err := emit(ctx, tx, "booking.confirmed", bookingID, map[string]any{
			"trip_id": tripID, "booking_id": bookingID, "user_id": b.UserID,
			"seats": labels, "completed": completed,
		}); err != nil {
			return err
		}

		out.Booking = updated
		out.Completed = completed
		out.TotalSeats = total
		out.SoldSeats = sold
		return nil
	})
	return out, err
}

type PaymentFailureInput struct {
	GatewayOrderID string
	Reason         string
	RawEvent       []byte
}

type PaymentFailureResult struct {
	Booking      *domain.Booking
	TripID       string
	Released     bool
	AlreadyFinal bool
}

// ApplyPaymentFailure downgrades a live hold to FAILED and frees the seats, which is
// what triggers promotion of the next waiting user. A failure arriving after a success
// is ignored: money already captured wins.
func (s *Store) ApplyPaymentFailure(ctx context.Context, in PaymentFailureInput) (*PaymentFailureResult, error) {
	var out *PaymentFailureResult
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var bookingID string
		if err := tx.QueryRow(ctx,
			`SELECT booking_id FROM payment_transactions WHERE gateway_order_id = $1`,
			in.GatewayOrderID).Scan(&bookingID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var tripID string
		if err := tx.QueryRow(ctx, `SELECT trip_id FROM bookings WHERE id = $1`, bookingID).Scan(&tripID); err != nil {
			return err
		}
		if err := lockTrip(ctx, tx, tripID); err != nil {
			return err
		}
		var txStatus string
		if err := tx.QueryRow(ctx,
			`SELECT status FROM payment_transactions WHERE gateway_order_id = $1 FOR UPDATE`,
			in.GatewayOrderID).Scan(&txStatus); err != nil {
			return err
		}
		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 FOR UPDATE`, bookingID))
		if err != nil {
			return err
		}
		out = &PaymentFailureResult{Booking: b, TripID: tripID}

		if txStatus == string(domain.PaymentSuccess) || txStatus == string(domain.PaymentRefunded) ||
			b.State == domain.BookingConfirmed {
			out.AlreadyFinal = true
			return nil
		}

		raw := in.RawEvent
		if len(raw) == 0 {
			raw = []byte(`{}`)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE payment_transactions
			SET status = 'FAILED', failure_reason = $2, last_event = $3, updated_at = now()
			WHERE gateway_order_id = $1`, in.GatewayOrderID, in.Reason, string(raw)); err != nil {
			return err
		}
		if b.State != domain.BookingSeatHeld && b.State != domain.BookingPaymentPending {
			out.AlreadyFinal = true
			return nil
		}
		if err := releaseHeldSeats(ctx, tx, bookingID); err != nil {
			return err
		}
		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings SET state = 'FAILED', failure_code = 'payment_failed',
			       hold_expires_at = NULL, version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING `+bookingColumns, bookingID))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries SET state = 'FAILED', terminal_at = now()
			WHERE trip_id = $1 AND user_id = $2 AND state IN ('WAITING', 'ADMITTED')`,
			tripID, b.UserID); err != nil {
			return err
		}
		if err := notify(ctx, tx, b.UserID, tripID, "payment_failed",
			"Payment failed", "Your seats were released. You can rejoin the queue."); err != nil {
			return err
		}
		if err := emit(ctx, tx, "payment.failed", bookingID, map[string]any{
			"trip_id": tripID, "booking_id": bookingID, "reason": in.Reason,
		}); err != nil {
			return err
		}
		out.Booking = updated
		out.Released = true
		return nil
	})
	return out, err
}

func releaseHeldSeats(ctx context.Context, tx pgx.Tx, bookingID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE seats SET status = 'AVAILABLE', holder_user_id = NULL, booking_id = NULL,
		                 hold_expires_at = NULL, version = version + 1
		WHERE booking_id = $1 AND status = 'HELD'`, bookingID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE booking_seats SET released_at = now()
		WHERE booking_id = $1 AND released_at IS NULL`, bookingID)
	return err
}

func txBookingSeats(ctx context.Context, tx pgx.Tx, bookingID string) ([]domain.BookedSeat, error) {
	rows, err := tx.Query(ctx, `SELECT seat_id, label, fare_paise FROM booking_seats
		WHERE booking_id = $1 AND released_at IS NULL ORDER BY label`, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seats []domain.BookedSeat
	for rows.Next() {
		var seat domain.BookedSeat
		if err := rows.Scan(&seat.SeatID, &seat.Label, &seat.FarePaise); err != nil {
			return nil, err
		}
		seats = append(seats, seat)
	}
	return seats, rows.Err()
}

// RecordWebhookEvent deduplicates deliveries by gateway event id. Replays return false.
func (s *Store) RecordWebhookEvent(ctx context.Context, eventID, gateway, eventType string, payload []byte) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO webhook_events (event_id, gateway, event_type, payload)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (event_id) DO NOTHING`, eventID, gateway, eventType, string(payload))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) DeleteWebhookEvent(ctx context.Context, eventID string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM webhook_events WHERE event_id = $1`, eventID)
	return err
}

// --- Refunds -------------------------------------------------------------

type Refund struct {
	ID              string    `json:"id"`
	BookingID       string    `json:"booking_id"`
	PaymentID       string    `json:"payment_id"`
	Gateway         string    `json:"gateway"`
	GatewayRefundID string    `json:"gateway_refund_id,omitempty"`
	AmountPaise     int64     `json:"amount_paise"`
	Reason          string    `json:"reason"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
}

func (s *Store) PendingRefunds(ctx context.Context, limit int) ([]Refund, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, booking_id, payment_id, gateway, gateway_refund_id, amount_paise, reason, status, created_at
		FROM refunds WHERE status = 'PENDING' ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Refund
	for rows.Next() {
		var r Refund
		if err := rows.Scan(&r.ID, &r.BookingID, &r.PaymentID, &r.Gateway, &r.GatewayRefundID,
			&r.AmountPaise, &r.Reason, &r.Status, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) MarkRefundProcessed(ctx context.Context, id, gatewayRefundID, status string) error {
	return s.withTx(ctx, func(tx pgx.Tx) error {
		var bookingID string
		var amountPaise int64
		if err := tx.QueryRow(ctx, `
			UPDATE refunds
			SET status = $2, gateway_refund_id = NULLIF($3, ''), processed_at = now()
			WHERE id = $1
			RETURNING booking_id, amount_paise`, id, status, gatewayRefundID).
			Scan(&bookingID, &amountPaise); err != nil {
			return err
		}
		if status == "PROCESSED" {
			var bookingState, userID, tripID string
			_ = tx.QueryRow(ctx, `SELECT state, user_id, trip_id FROM bookings WHERE id = $1`, bookingID).
				Scan(&bookingState, &userID, &tripID)
			// Only flip the whole payment transaction to REFUNDED when the booking is no longer CONFIRMED
			// (e.g. full cancellation or late capture); partial seat cancellations keep remaining seats CONFIRMED.
			if bookingState != string(domain.BookingConfirmed) {
				if _, err := tx.Exec(ctx, `
					UPDATE payment_transactions
					SET status = 'REFUNDED', updated_at = now()
					WHERE booking_id = $1 AND status = 'SUCCESS'`, bookingID); err != nil {
					return err
				}
			}
			if userID != "" {
				_ = notify(ctx, tx, userID, tripID, "refund_processed",
					"Refund processed",
					fmt.Sprintf("Your refund of ₹%.2f (ref %s) has been processed to your original payment method.", float64(amountPaise)/100.0, gatewayRefundID))
				_ = emit(ctx, tx, "payment.refunded", bookingID, map[string]any{
					"booking_id": bookingID, "user_id": userID, "trip_id": tripID,
					"gateway_refund_id": gatewayRefundID, "amount_paise": amountPaise,
				})
			}
		}
		return nil
	})
}

func (s *Store) CreateRefund(ctx context.Context, bookingID, paymentID, gateway string, amount int64, reason string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO refunds (booking_id, payment_id, gateway, amount_paise, reason, status)
		VALUES ($1, $2, $3, $4, $5, 'PENDING')
		RETURNING id`,
		bookingID, paymentID, gateway, amount, reason).Scan(&id)
	return id, err
}

func (s *Store) ListRefundsByBookingID(ctx context.Context, bookingID string) ([]Refund, error) {
	if !validUUID(bookingID) {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, booking_id, payment_id, gateway, gateway_refund_id, amount_paise, reason, status, created_at
		FROM refunds WHERE booking_id = $1 ORDER BY created_at DESC`, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Refund
	for rows.Next() {
		var r Refund
		if err := rows.Scan(&r.ID, &r.BookingID, &r.PaymentID, &r.Gateway, &r.GatewayRefundID,
			&r.AmountPaise, &r.Reason, &r.Status, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RefundByBookingID(ctx context.Context, bookingID string) (*Refund, error) {
	if !validUUID(bookingID) {
		return nil, ErrNotFound
	}
	var r Refund
	err := s.Pool.QueryRow(ctx, `
		SELECT id, booking_id, payment_id, gateway, gateway_refund_id, amount_paise, reason, status, created_at
		FROM refunds WHERE booking_id = $1 ORDER BY created_at DESC LIMIT 1`, bookingID).
		Scan(&r.ID, &r.BookingID, &r.PaymentID, &r.Gateway, &r.GatewayRefundID,
			&r.AmountPaise, &r.Reason, &r.Status, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) RefundByPaymentID(ctx context.Context, paymentID string) (*Refund, error) {
	if paymentID == "" {
		return nil, ErrNotFound
	}
	var r Refund
	err := s.Pool.QueryRow(ctx, `
		SELECT id, booking_id, payment_id, gateway, gateway_refund_id, amount_paise, reason, status, created_at
		FROM refunds WHERE payment_id = $1 ORDER BY created_at DESC LIMIT 1`, paymentID).
		Scan(&r.ID, &r.BookingID, &r.PaymentID, &r.Gateway, &r.GatewayRefundID,
			&r.AmountPaise, &r.Reason, &r.Status, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// StalePaymentOrders lists gateway orders that should be reconciled against the
// gateway ledger (webhook faster than poll, but webhooks can be missed).
func (s *Store) StalePaymentOrders(ctx context.Context, olderThan time.Duration, limit int) ([]domain.Payment, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT `+paymentColumns+` FROM payment_transactions
		WHERE status IN ('CREATED', 'PENDING') AND updated_at < now() - make_interval(secs => $1)
		ORDER BY updated_at ASC LIMIT $2`, olderThan.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Payment
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// TouchOrExpirePaymentOrder rotates updated_at so reconciliation polls all pending
// orders fairly, and marks long-abandoned unpaid orders on terminal bookings as FAILED.
func (s *Store) TouchOrExpirePaymentOrder(ctx context.Context, orderID string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE payment_transactions pt
		SET status = CASE
		        WHEN b.state IN ('EXPIRED', 'FAILED', 'CANCELLED', 'SOLD_OUT')
		             AND pt.created_at < now() - make_interval(secs => 900)
		        THEN 'FAILED'
		        ELSE pt.status
		    END,
		    failure_reason = CASE
		        WHEN b.state IN ('EXPIRED', 'FAILED', 'CANCELLED', 'SOLD_OUT')
		             AND pt.created_at < now() - make_interval(secs => 900)
		             AND pt.failure_reason = ''
		        THEN 'abandoned_unpaid'
		        ELSE pt.failure_reason
		    END,
		    updated_at = now()
		FROM bookings b
		WHERE pt.gateway_order_id = $1
		  AND pt.booking_id = b.id
		  AND pt.status IN ('CREATED', 'PENDING')`, orderID)
	return err
}

func scanPayment(row rowScanner) (*domain.Payment, error) {
	var p domain.Payment
	var status string
	if err := row.Scan(&p.ID, &p.BookingID, &p.Gateway, &p.GatewayOrderID, &p.GatewayPaymentID,
		&p.AmountPaise, &p.Currency, &status, &p.Attempts, &p.FailureReason, &p.CreatedAt); err != nil {
		return nil, err
	}
	p.Status = domain.PaymentStatus(status)
	return &p, nil
}
