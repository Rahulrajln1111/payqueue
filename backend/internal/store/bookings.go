package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/payqueue/busqueue/internal/domain"
)

var (
	// ErrSeatLimit means the user already holds the maximum number of seats on this trip.
	ErrSeatLimit = errors.New("per-user seat limit reached")
	// ErrInsufficientSeats means active holds temporarily leave fewer seats free than requested.
	ErrInsufficientSeats = errors.New("fewer seats currently available than requested")
	// ErrInsufficientInventory means permanently fewer unsold seats remain than requested.
	ErrInsufficientInventory = errors.New("fewer unsold seats remain than requested")
)

const bookingColumns = `id, trip_id, user_id, state, seat_count, requested_seat_ids, amount_paise,
	queue_token, lb_timestamp_ns, request_timestamp, idempotency_key, hold_expires_at, failure_code, created_at, updated_at, confirmed_at`

type JoinInput struct {
	TripID           string
	UserID           string
	SeatCount        int
	RequestedSeats   []string
	QueueToken       int64
	LBTimestampNs    int64
	RequestTimestamp time.Time
	IdempotencyKey   string
}

// CreateQueueBooking inserts the durable WAITING/QUEUED record. The Redis waiting
// queue is written by the caller only after this succeeds, so the durable record is
// always at least as complete as the in-memory ordering structure.
func (s *Store) CreateQueueBooking(ctx context.Context, in JoinInput) (*domain.Booking, error) {
	if !validUUID(in.TripID) || !validUUID(in.UserID) {
		return nil, ErrNotFound
	}
	if in.SeatCount < 1 {
		in.SeatCount = 1
	}
	if in.RequestedSeats == nil {
		in.RequestedSeats = []string{}
	}
	reqTime := in.RequestTimestamp
	if reqTime.IsZero() {
		if in.LBTimestampNs > 0 {
			reqTime = time.Unix(0, in.LBTimestampNs).UTC()
		} else {
			reqTime = time.Now().UTC()
		}
	}
	var created *domain.Booking
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		state := domain.BookingQueued
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM trips WHERE id = $1`, in.TripID).Scan(&status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if domain.TripStatus(status) == domain.TripOpen {
			state = domain.BookingWaiting
		}
		const q = `
			INSERT INTO bookings (trip_id, user_id, state, seat_count, requested_seat_ids,
			                      queue_token, lb_timestamp_ns, request_timestamp, idempotency_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING ` + bookingColumns
		b, err := scanBooking(tx.QueryRow(ctx, q, in.TripID, in.UserID, string(state),
			in.SeatCount, in.RequestedSeats, in.QueueToken, in.LBTimestampNs, reqTime, in.IdempotencyKey))
		if err != nil {
			if isUniqueViolation(err) {
				return ErrActiveBooking
			}
			return fmt.Errorf("create booking: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO queue_entries (trip_id, user_id, queue_token, lb_timestamp_ns, request_timestamp, state, seat_count, requested_seat_ids)
			VALUES ($1, $2, $3, $4, $5, 'WAITING', $6, $7)`,
			in.TripID, in.UserID, in.QueueToken, in.LBTimestampNs, reqTime, in.SeatCount, in.RequestedSeats); err != nil {
			if isUniqueViolation(err) {
				return ErrActiveBooking
			}
			return fmt.Errorf("create queue entry: %w", err)
		}
		if err := emit(ctx, tx, "queue.joined", in.TripID, map[string]any{
			"trip_id": in.TripID, "user_id": in.UserID, "queue_token": in.QueueToken,
			"lb_timestamp_ns": in.LBTimestampNs, "request_timestamp": reqTime,
		}); err != nil {
			return err
		}
		created = b
		return nil
	})
	return created, err
}

func (s *Store) GetBooking(ctx context.Context, id string) (*domain.Booking, error) {
	if !validUUID(id) {
		return nil, ErrNotFound
	}
	b, err := scanBooking(s.Pool.QueryRow(ctx, `SELECT `+bookingColumns+` FROM bookings WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

func (s *Store) GetBookingForUser(ctx context.Context, id, userID string) (*domain.Booking, error) {
	if !validUUID(id) || !validUUID(userID) {
		return nil, ErrNotFound
	}
	b, err := scanBooking(s.Pool.QueryRow(ctx,
		`SELECT `+bookingColumns+` FROM bookings WHERE id = $1 AND user_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// ActiveBookingForUser returns the user's live booking on a trip, if any.
func (s *Store) ActiveBookingForUser(ctx context.Context, tripID, userID string) (*domain.Booking, error) {
	if !validUUID(tripID) || !validUUID(userID) {
		return nil, ErrNotFound
	}
	b, err := scanBooking(s.Pool.QueryRow(ctx, `SELECT `+bookingColumns+` FROM bookings
		WHERE trip_id = $1 AND user_id = $2
		  AND state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING', 'CONFIRMED')`,
		tripID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

func (s *Store) ListBookingsForUser(ctx context.Context, userID string, limit int) ([]domain.Booking, error) {
	if !validUUID(userID) {
		return []domain.Booking{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.Pool.Query(ctx, `SELECT `+bookingColumns+` FROM bookings
		WHERE user_id = $1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Booking
	for rows.Next() {
		b, err := scanBooking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

// LiveBookingSeats returns the seats currently attached to a booking.
func (s *Store) LiveBookingSeats(ctx context.Context, bookingID string) ([]domain.BookedSeat, error) {
	if !validUUID(bookingID) {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT seat_id, label, fare_paise FROM booking_seats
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

type PromotionInput struct {
	TripID                string
	BookingID             string
	UserID                string
	HoldTTL               time.Duration
	PromotedFromFailureOf *string
}

type Promotion struct {
	Booking       *domain.Booking
	Seats         []domain.BookedSeat
	HoldExpiresAt time.Time
	TotalSeats    int
	SoldSeats     int
	Promoted      bool
}

type availableSeat struct {
	ID        string
	Label     string
	FarePaise int64
}

// PromoteBooking is the heart of the admission controller. It converts a WAITING
// booking into a SEAT_HELD one: it picks seats, CASes them to HELD, and records the
// hold TTL. The trip row lock serialises all promotion/confirmation for this trip,
// which is what makes duplicate allocation structurally impossible.
func (s *Store) PromoteBooking(ctx context.Context, in PromotionInput) (*Promotion, error) {
	if in.HoldTTL <= 0 {
		in.HoldTTL = 5 * time.Minute
	}
	var out *Promotion
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockTrip(ctx, tx, in.TripID); err != nil {
			return err
		}
		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 AND trip_id = $2 FOR UPDATE`, in.BookingID, in.TripID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if b.State != domain.BookingQueued && b.State != domain.BookingWaiting {
			return ErrConflict
		}

		// Per-user cap across concurrent holds is part of eligibility.
		var already int
		var maxPer int
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE((SELECT sum(seat_count) FROM bookings
			                 WHERE trip_id = $1 AND user_id = $2 AND id <> $3
			                   AND state IN ('SEAT_HELD', 'PAYMENT_PENDING', 'CONFIRMED')), 0),
			       LEAST((SELECT max_seats_per_user FROM trips WHERE id = $1),
			             COALESCE((SELECT max_seats_per_booking FROM users WHERE id = $2), 4))`,
			in.TripID, in.UserID, in.BookingID).Scan(&already, &maxPer); err != nil {
			return err
		}
		want := b.SeatCount
		if allowed := maxPer - already; want > allowed {
			want = allowed
		}
		if want <= 0 {
			return ErrSeatLimit
		}

		var total, sold int
		if err := tx.QueryRow(ctx, `
			SELECT count(*), count(*) FILTER (WHERE status = 'SOLD')
			FROM seats WHERE trip_id = $1`, in.TripID).Scan(&total, &sold); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT id, label, fare_paise FROM seats
			WHERE trip_id = $1 AND status = 'AVAILABLE'
			ORDER BY CASE deck WHEN 'LOWER' THEN 0 ELSE 1 END, row_no, col_no
			FOR UPDATE`, in.TripID)
		if err != nil {
			return err
		}
		var available []availableSeat
		for rows.Next() {
			var seat availableSeat
			if err := rows.Scan(&seat.ID, &seat.Label, &seat.FarePaise); err != nil {
				rows.Close()
				return err
			}
			available = append(available, seat)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(available) == 0 {
			return ErrNoSeats
		}
		// Never silently downgrade a multi-seat booking: if unsold seats can never cover
		// the group size, mark the booking sold-out so smaller parties behind can proceed;
		// if seats are merely held by active checkouts, keep FIFO head-of-line intact.
		if want > total-sold {
			return ErrInsufficientInventory
		}
		if want > len(available) {
			return ErrInsufficientSeats
		}

		// Preferred seats are honoured first; the remainder is filled in layout order
		// so that no seat is left idle while a user waits (invariant I3).
		byID := make(map[string]availableSeat, len(available))
		for _, seat := range available {
			byID[seat.ID] = seat
		}
		picked := make([]availableSeat, 0, want)
		chosen := make(map[string]bool, want)
		for _, id := range b.RequestedSeats {
			if len(picked) == want {
				break
			}
			if seat, ok := byID[id]; ok && !chosen[id] {
				picked = append(picked, seat)
				chosen[id] = true
			}
		}
		for _, seat := range available {
			if len(picked) == want {
				break
			}
			if !chosen[seat.ID] {
				picked = append(picked, seat)
				chosen[seat.ID] = true
			}
		}

		var expiresAt time.Time
		if err := tx.QueryRow(ctx, `SELECT now() + make_interval(secs => $1)`,
			in.HoldTTL.Seconds()).Scan(&expiresAt); err != nil {
			return err
		}

		ids := make([]string, len(picked))
		var amount int64
		for i, seat := range picked {
			ids[i] = seat.ID
			amount += seat.FarePaise
		}
		tag, err := tx.Exec(ctx, `
			UPDATE seats SET status = 'HELD', holder_user_id = $1, booking_id = $2,
			                 hold_expires_at = $3, version = version + 1
			WHERE trip_id = $4 AND id::text = ANY($5) AND status = 'AVAILABLE'`,
			in.UserID, in.BookingID, expiresAt, in.TripID, ids)
		if err != nil {
			return err
		}
		if int(tag.RowsAffected()) != len(ids) {
			return ErrConflict
		}

		batch := &pgx.Batch{}
		for _, seat := range picked {
			batch.Queue(`INSERT INTO booking_seats (booking_id, seat_id, trip_id, label, fare_paise)
			             VALUES ($1, $2, $3, $4, $5)`,
				in.BookingID, seat.ID, in.TripID, seat.Label, seat.FarePaise)
		}
		br := tx.SendBatch(ctx, batch)
		for range picked {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("attach seat: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return err
		}

		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings
			SET state = 'SEAT_HELD', seat_count = $2, amount_paise = $3,
			    hold_expires_at = $4, failure_code = '', version = version + 1, updated_at = now()
			WHERE id = $1
			RETURNING `+bookingColumns, in.BookingID, len(picked), amount, expiresAt))
		if err != nil {
			return err
		}

		promotedFrom := in.PromotedFromFailureOf
		if promotedFrom == nil {
			var releasedBookingID string
			relErr := tx.QueryRow(ctx, `
				SELECT b.id::text
				FROM bookings b
				WHERE b.trip_id = $1
				  AND b.state IN ('FAILED', 'EXPIRED', 'CANCELLED')
				  AND (SELECT count(*) FROM booking_seats bs WHERE bs.booking_id = b.id AND bs.released_at IS NOT NULL) >
				      COALESCE((SELECT sum(qe.seat_count) FROM queue_entries qe WHERE qe.trip_id = $1 AND qe.promoted_from_failure_of = b.id), 0)
				ORDER BY b.updated_at ASC
				LIMIT 1`, in.TripID).Scan(&releasedBookingID)
			if relErr == nil && releasedBookingID != "" {
				promotedFrom = &releasedBookingID
			}
		}

		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries
			SET state = 'ADMITTED', admitted_at = now(), promoted_from_failure_of = $3::uuid
			WHERE trip_id = $1 AND user_id = $2 AND state = 'WAITING'`,
			in.TripID, in.UserID, promotedFrom); err != nil {
			return err
		}

		labels := make([]string, len(picked))
		for i, seat := range picked {
			labels[i] = seat.Label
		}
		if err := notify(ctx, tx, in.UserID, in.TripID, "your_turn",
			"Your turn to pay",
			fmt.Sprintf("Seats %s are held for you. Complete payment before the hold expires.", joinLabels(labels))); err != nil {
			return err
		}
		if err := emit(ctx, tx, "booking.seat_held", in.BookingID, map[string]any{
			"trip_id": in.TripID, "booking_id": in.BookingID, "user_id": in.UserID,
			"seats": labels, "hold_expires_at": expiresAt, "promoted": promotedFrom != nil,
		}); err != nil {
			return err
		}

		booked := make([]domain.BookedSeat, len(picked))
		for i, seat := range picked {
			booked[i] = domain.BookedSeat{SeatID: seat.ID, Label: seat.Label, FarePaise: seat.FarePaise}
		}
		out = &Promotion{
			Booking: updated, Seats: booked, HoldExpiresAt: expiresAt,
			TotalSeats: total, SoldSeats: sold, Promoted: promotedFrom != nil,
		}
		return nil
	})
	return out, err
}

type ReleaseInput struct {
	BookingID string
	NewState  domain.BookingState
	Code      string
	Reason    string
}

type ReleaseResult struct {
	Booking      *domain.Booking
	TripID       string
	ReleasedSeat []string
	AlreadyDone  bool
}

// ReleaseBooking frees a held seat allocation and moves the booking to a terminal
// state. It is safe to call repeatedly (e.g. sweeper racing a failure webhook).
func (s *Store) ReleaseBooking(ctx context.Context, in ReleaseInput) (*ReleaseResult, error) {
	var out *ReleaseResult
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var tripID string
		if err := tx.QueryRow(ctx, `SELECT trip_id FROM bookings WHERE id = $1`, in.BookingID).Scan(&tripID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := lockTrip(ctx, tx, tripID); err != nil {
			return err
		}
		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 FOR UPDATE`, in.BookingID))
		if err != nil {
			return err
		}
		out = &ReleaseResult{Booking: b, TripID: tripID}
		if b.State == domain.BookingConfirmed {
			return ErrConflict
		}
		if b.State.IsTerminal() {
			out.AlreadyDone = true
			return nil
		}

		rows, err := tx.Query(ctx, `SELECT label FROM booking_seats
			WHERE booking_id = $1 AND released_at IS NULL`, in.BookingID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var label string
			if err := rows.Scan(&label); err != nil {
				rows.Close()
				return err
			}
			out.ReleasedSeat = append(out.ReleasedSeat, label)
		}
		rows.Close()

		if _, err := tx.Exec(ctx, `
			UPDATE seats SET status = 'AVAILABLE', holder_user_id = NULL, booking_id = NULL,
			                 hold_expires_at = NULL, version = version + 1
			WHERE booking_id = $1 AND status = 'HELD'`, in.BookingID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE booking_seats SET released_at = now()
			WHERE booking_id = $1 AND released_at IS NULL`, in.BookingID); err != nil {
			return err
		}
		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings SET state = $2, failure_code = $3, hold_expires_at = NULL,
			                    version = version + 1, updated_at = now()
			WHERE id = $1 RETURNING `+bookingColumns, in.BookingID, string(in.NewState), in.Code))
		if err != nil {
			return err
		}
		out.Booking = updated

		queueState := domaintQueueState(in.NewState)
		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries SET state = $2, terminal_at = now()
			WHERE trip_id = $1 AND user_id = $3 AND state IN ('WAITING', 'ADMITTED')`,
			tripID, queueState, b.UserID); err != nil {
			return err
		}
		if err := notify(ctx, tx, b.UserID, tripID, "booking_"+string(in.NewState),
			"Seat hold released", in.Reason); err != nil {
			return err
		}
		return emit(ctx, tx, "booking.released", in.BookingID, map[string]any{
			"trip_id": tripID, "booking_id": in.BookingID, "state": in.NewState,
		})
	})
	return out, err
}

func domaintQueueState(state domain.BookingState) domain.QueueState {
	switch state {
	case domain.BookingFailed:
		return domain.QueueFailed
	case domain.BookingExpired:
		return domain.QueueExpired
	case domain.BookingSoldOut:
		return domain.QueueSoldOut
	case domain.BookingCancelled:
		return domain.QueueLeft
	case domain.BookingConfirmed:
		return domain.QueuePaid
	default:
		return domain.QueueLeft
	}
}

// ExpiredHoldIDs finds holds whose TTL has elapsed. The sweeper releases them.
func (s *Store) ExpiredHoldIDs(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id FROM bookings
		WHERE state IN ('SEAT_HELD', 'PAYMENT_PENDING') AND hold_expires_at < now()
		ORDER BY hold_expires_at ASC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PurgeWaitingQueue marks every still-waiting user SOLD_OUT and returns their ids so
// the caller can drop the Redis queue. Called when the last seat is paid for.
func (s *Store) PurgeWaitingQueue(ctx context.Context, tripID string) ([]string, error) {
	var userIDs []string
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT user_id FROM bookings
			WHERE trip_id = $1 AND state IN ('QUEUED', 'WAITING') FOR UPDATE`, tripID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			userIDs = append(userIDs, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(userIDs) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE bookings SET state = 'SOLD_OUT', version = version + 1, updated_at = now()
			WHERE trip_id = $1 AND state IN ('QUEUED', 'WAITING')`, tripID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries SET state = 'SOLD_OUT', terminal_at = now()
			WHERE trip_id = $1 AND state = 'WAITING'`, tripID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO notifications (user_id, trip_id, type, title, body)
			SELECT user_id, $1, 'sold_out', 'Sold out',
			       'Every seat on this trip has been paid for. Better luck next sale.'
			FROM bookings WHERE trip_id = $1 AND state = 'SOLD_OUT'`, tripID); err != nil {
			return err
		}
		return emit(ctx, tx, "trip.sold_out", tripID, map[string]any{
			"trip_id": tripID, "purged_users": len(userIDs),
		})
	})
	return userIDs, err
}

// QueueSnapshot is the durable ordering used to rebuild Redis after a restart or
// cache flush (the HLD requires the queue to be recoverable from PostgreSQL).
type QueueSnapshot struct {
	MaxToken int64
	Waiting  []SnapshotWaiting
	Admitted []SnapshotAdmitted
}

type SnapshotWaiting struct {
	BookingID     string
	UserID        string
	Token         int64
	LBTimestampNs int64
	SeatCount     int
	Requested     []string
	JoinedAt      time.Time
}

type SnapshotAdmitted struct {
	BookingID     string
	UserID        string
	Token         int64
	HoldExpiresAt *time.Time
}

func (s *Store) QueueSnapshot(ctx context.Context, tripID string) (*QueueSnapshot, error) {
	snap := &QueueSnapshot{}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, user_id, queue_token, lb_timestamp_ns, seat_count, requested_seat_ids, created_at
		FROM bookings WHERE trip_id = $1 AND state IN ('QUEUED', 'WAITING')
		ORDER BY CASE WHEN lb_timestamp_ns > 0 THEN lb_timestamp_ns ELSE queue_token END ASC,
		         queue_token ASC, created_at ASC`, tripID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var w SnapshotWaiting
		if err := rows.Scan(&w.BookingID, &w.UserID, &w.Token, &w.LBTimestampNs, &w.SeatCount, &w.Requested, &w.JoinedAt); err != nil {
			rows.Close()
			return nil, err
		}
		snap.Waiting = append(snap.Waiting, w)
		if w.Token > snap.MaxToken {
			snap.MaxToken = w.Token
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.Pool.Query(ctx, `
		SELECT id, user_id, queue_token, hold_expires_at FROM bookings
		WHERE trip_id = $1 AND state IN ('SEAT_HELD', 'PAYMENT_PENDING')
		ORDER BY queue_token ASC`, tripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a SnapshotAdmitted
		if err := rows.Scan(&a.BookingID, &a.UserID, &a.Token, &a.HoldExpiresAt); err != nil {
			return nil, err
		}
		snap.Admitted = append(snap.Admitted, a)
		if a.Token > snap.MaxToken {
			snap.MaxToken = a.Token
		}
	}
	return snap, rows.Err()
}

func scanBooking(row rowScanner) (*domain.Booking, error) {
	var b domain.Booking
	var state string
	if err := row.Scan(&b.ID, &b.TripID, &b.UserID, &state, &b.SeatCount, &b.RequestedSeats,
		&b.AmountPaise, &b.QueueToken, &b.LBTimestampNs, &b.RequestTimestamp,
		&b.IdempotencyKey, &b.HoldExpiresAt, &b.FailureCode,
		&b.CreatedAt, &b.UpdatedAt, &b.ConfirmedAt); err != nil {
		return nil, err
	}
	b.State = domain.BookingState(state)
	return &b, nil
}

func notify(ctx context.Context, tx pgx.Tx, userID, tripID, typ, title, body string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications (user_id, trip_id, type, title, body)
		VALUES ($1, $2, $3, $4, $5)`, userID, tripID, typ, title, body)
	return err
}

func emit(ctx context.Context, tx pgx.Tx, topic, aggregateID string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO outbox (topic, aggregate_id, payload) VALUES ($1, $2, $3)`,
		topic, aggregateID, string(raw))
	return err
}

func joinLabels(labels []string) string {
	out := ""
	for i, l := range labels {
		if i > 0 {
			out += ", "
		}
		out += l
	}
	if out == "" {
		return "-"
	}
	return out
}
