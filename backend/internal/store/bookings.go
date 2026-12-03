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
	// ErrDeparturePassed means post-booking cancellation was attempted after departure.
	ErrDeparturePassed = errors.New("cannot cancel after the bus has departed")
)

const bookingColumns = `id, trip_id, user_id, state, seat_count, requested_seat_ids, amount_paise, refunded_paise,
	boarding_point, dropping_point, passengers, queue_token, lb_timestamp_ns, request_timestamp, idempotency_key,
	hold_expires_at, failure_code, cancellation_reason, created_at, updated_at, confirmed_at, cancelled_at`

type JoinInput struct {
	TripID           string
	UserID           string
	SeatCount        int
	RequestedSeats   []string
	AmountPaise      int64
	BoardingPoint    string
	DroppingPoint    string
	Passengers       []domain.Passenger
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
	passengersJSON, err := json.Marshal(in.Passengers)
	if err != nil || len(in.Passengers) == 0 {
		passengersJSON = []byte(`[]`)
	}
	err = s.withTx(ctx, func(tx pgx.Tx) error {
		state := domain.BookingQueued
		var status string
		var baseFare int64
		if err := tx.QueryRow(ctx, `SELECT status, base_fare_paise FROM trips WHERE id = $1`, in.TripID).Scan(&status, &baseFare); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if domain.TripStatus(status) == domain.TripOpen {
			state = domain.BookingWaiting
		}
		estAmount := in.AmountPaise
		if estAmount <= 0 {
			estAmount = int64(in.SeatCount) * baseFare
		}
		const q = `
			INSERT INTO bookings (trip_id, user_id, state, seat_count, requested_seat_ids, amount_paise,
			                      boarding_point, dropping_point, passengers,
			                      queue_token, lb_timestamp_ns, request_timestamp, idempotency_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13)
			RETURNING ` + bookingColumns
		b, err := scanBooking(tx.QueryRow(ctx, q, in.TripID, in.UserID, string(state),
			in.SeatCount, in.RequestedSeats, estAmount, in.BoardingPoint, in.DroppingPoint, string(passengersJSON),
			in.QueueToken, in.LBTimestampNs, reqTime, in.IdempotencyKey))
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

// ActiveBookingForUser returns the user's in-progress queue/hold booking on a trip, if any.
// Already-paid CONFIRMED bookings do NOT block new bookings, matching real-world booking apps.
func (s *Store) ActiveBookingForUser(ctx context.Context, tripID, userID string) (*domain.Booking, error) {
	if !validUUID(tripID) || !validUUID(userID) {
		return nil, ErrNotFound
	}
	b, err := scanBooking(s.Pool.QueryRow(ctx, `SELECT `+bookingColumns+` FROM bookings
		WHERE trip_id = $1 AND user_id = $2
		  AND state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING')
		ORDER BY created_at DESC LIMIT 1`,
		tripID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// ConfirmedBookingsForUserTrip lists all CONFIRMED tickets owned by userID on tripID.
func (s *Store) ConfirmedBookingsForUserTrip(ctx context.Context, tripID, userID string) ([]domain.Booking, error) {
	if !validUUID(tripID) || !validUUID(userID) {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT `+bookingColumns+` FROM bookings
		WHERE trip_id = $1 AND user_id = $2 AND state = 'CONFIRMED'
		ORDER BY confirmed_at DESC NULLS LAST, created_at DESC`, tripID, userID)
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

// LatestTerminalBookingForUserTrip returns the most recent terminal outcome on this trip.
func (s *Store) LatestTerminalBookingForUserTrip(ctx context.Context, tripID, userID string) (*domain.Booking, error) {
	if !validUUID(tripID) || !validUUID(userID) {
		return nil, ErrNotFound
	}
	b, err := scanBooking(s.Pool.QueryRow(ctx, `SELECT `+bookingColumns+` FROM bookings
		WHERE trip_id = $1 AND user_id = $2
		  AND state IN ('FAILED', 'EXPIRED', 'SOLD_OUT', 'CANCELLED')
		ORDER BY updated_at DESC LIMIT 1`, tripID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return b, err
}

// UserHeldOrConfirmedSeats returns how many seats userID currently holds or owns on tripID.
func (s *Store) UserHeldOrConfirmedSeats(ctx context.Context, tripID, userID string) (int, error) {
	if !validUUID(tripID) || !validUUID(userID) {
		return 0, nil
	}
	var total int
	err := s.Pool.QueryRow(ctx, `
		SELECT COALESCE(sum(seat_count), 0) FROM bookings
		WHERE trip_id = $1 AND user_id = $2
		  AND state IN ('SEAT_HELD', 'PAYMENT_PENDING', 'CONFIRMED')`,
		tripID, userID).Scan(&total)
	return total, err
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
	rows, err := s.Pool.Query(ctx, `
		SELECT bs.seat_id, bs.label, bs.fare_paise, s.deck, s.seat_type
		FROM booking_seats bs
		JOIN seats s ON s.id = bs.seat_id
		WHERE bs.booking_id = $1 AND bs.released_at IS NULL
		ORDER BY bs.label`, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seats []domain.BookedSeat
	for rows.Next() {
		var seat domain.BookedSeat
		if err := rows.Scan(&seat.SeatID, &seat.Label, &seat.FarePaise, &seat.Deck, &seat.SeatType); err != nil {
			return nil, err
		}
		seats = append(seats, seat)
	}
	return seats, rows.Err()
}

// AllBookingSeats returns both live and previously released seats for a booking,
// so cancelled/expired tickets preserve their historical seat numbers.
func (s *Store) AllBookingSeats(ctx context.Context, bookingID string) ([]domain.BookedSeat, error) {
	if !validUUID(bookingID) {
		return nil, nil
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT bs.seat_id, bs.label, bs.fare_paise, s.deck, s.seat_type, bs.released_at
		FROM booking_seats bs
		JOIN seats s ON s.id = bs.seat_id
		WHERE bs.booking_id = $1
		ORDER BY bs.released_at NULLS FIRST, bs.label`, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seats []domain.BookedSeat
	for rows.Next() {
		var seat domain.BookedSeat
		if err := rows.Scan(&seat.SeatID, &seat.Label, &seat.FarePaise, &seat.Deck, &seat.SeatType, &seat.ReleasedAt); err != nil {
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

		// RedBus style: cap a single unpaid checkout hold at maxPerBooking (default 6) to
		// prevent unpaid hold-TTL hoarding, while allowing unlimited repeat bookings once CONFIRMED.
		var activeHeld int
		var maxPerBooking int
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE((SELECT sum(seat_count) FROM bookings
			                 WHERE trip_id = $1 AND user_id = $2 AND id <> $3
			                   AND state IN ('SEAT_HELD', 'PAYMENT_PENDING')), 0),
			       LEAST((SELECT max_seats_per_user FROM trips WHERE id = $1),
			             COALESCE((SELECT max_seats_per_booking FROM users WHERE id = $2), 6))`,
			in.TripID, in.UserID, in.BookingID).Scan(&activeHeld, &maxPerBooking); err != nil {
			return err
		}
		want := b.SeatCount
		if allowed := maxPerBooking - activeHeld; want > allowed {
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

		passengers := make([]domain.Passenger, len(picked))
		for i, seat := range picked {
			if i < len(b.Passengers) {
				passengers[i] = b.Passengers[i]
			}
			if passengers[i].Name == "" {
				passengers[i].Name = fmt.Sprintf("Passenger %d", i+1)
			}
			passengers[i].SeatLabel = seat.Label
		}
		passengersRaw, _ := json.Marshal(passengers)

		updated, err := scanBooking(tx.QueryRow(ctx, `
			UPDATE bookings
			SET state = 'SEAT_HELD', seat_count = $2, amount_paise = $3, passengers = $4::jsonb,
			    hold_expires_at = $5, failure_code = '', version = version + 1, updated_at = now()
			WHERE id = $1
			RETURNING `+bookingColumns, in.BookingID, len(picked), amount, string(passengersRaw), expiresAt))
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
	var passengersRaw []byte
	if err := row.Scan(&b.ID, &b.TripID, &b.UserID, &state, &b.SeatCount, &b.RequestedSeats,
		&b.AmountPaise, &b.RefundedPaise, &b.BoardingPoint, &b.DroppingPoint, &passengersRaw,
		&b.QueueToken, &b.LBTimestampNs, &b.RequestTimestamp,
		&b.IdempotencyKey, &b.HoldExpiresAt, &b.FailureCode, &b.CancellationReason,
		&b.CreatedAt, &b.UpdatedAt, &b.ConfirmedAt, &b.CancelledAt); err != nil {
		return nil, err
	}
	b.State = domain.BookingState(state)
	if len(passengersRaw) > 0 {
		_ = json.Unmarshal(passengersRaw, &b.Passengers)
	}
	return &b, nil
}

// StandardCancellationTiers returns the time-slabbed cancellation policy mirroring real intercity bus operators.
func StandardCancellationTiers() []domain.CancellationTier {
	return []domain.CancellationTier{
		{Label: "More than 24 hours before departure", MinHours: 24, RefundPercent: 90},
		{Label: "12 to 24 hours before departure", MinHours: 12, RefundPercent: 75},
		{Label: "4 to 12 hours before departure", MinHours: 4, RefundPercent: 50},
		{Label: "Less than 4 hours before departure", MinHours: 0, RefundPercent: 25},
	}
}

// ComputeCancellationPreview calculates the exact refund and cancellation fee for baseAmountPaise.
func ComputeCancellationPreview(baseAmountPaise int64, departureAt, now time.Time) domain.CancellationPreview {
	tiers := StandardCancellationTiers()
	if !departureAt.After(now) {
		return domain.CancellationPreview{
			Allowed:              false,
			Reason:               "The bus has already departed; tickets can no longer be cancelled.",
			HoursUntilDeparture:  0,
			AppliedTier:          "After departure (0% refund)",
			RefundPercent:        0,
			BaseAmountPaise:      baseAmountPaise,
			RefundAmountPaise:    0,
			CancellationFeePaise: baseAmountPaise,
			Tiers:                tiers,
		}
	}
	hours := departureAt.Sub(now).Hours()
	applied := tiers[len(tiers)-1]
	for _, tier := range tiers {
		if hours >= float64(tier.MinHours) {
			applied = tier
			break
		}
	}
	refund := (baseAmountPaise * int64(applied.RefundPercent)) / 100
	fee := baseAmountPaise - refund
	return domain.CancellationPreview{
		Allowed:              true,
		HoursUntilDeparture:  hours,
		AppliedTier:          applied.Label,
		RefundPercent:        applied.RefundPercent,
		BaseAmountPaise:      baseAmountPaise,
		RefundAmountPaise:    refund,
		CancellationFeePaise: fee,
		Tiers:                tiers,
	}
}

type CancelBookingInput struct {
	BookingID string
	UserID    string
	SeatIDs   []string // optional: empty cancels all live seats; subset performs partial seat cancellation
	Reason    string
}

type CancelBookingResult struct {
	Booking        *domain.Booking
	TripID         string
	CancelledSeats []domain.BookedSeat
	RemainingSeats []domain.BookedSeat
	FullCancel     bool
	TripReopened   bool
	Preview        domain.CancellationPreview
	RefundID       string
}

// CancelConfirmedBooking cancels all or selected seats of a CONFIRMED booking before departure,
// returns the seats to AVAILABLE, re-opens a COMPLETE trip if applicable, and queues a gateway refund.
func (s *Store) CancelConfirmedBooking(ctx context.Context, in CancelBookingInput) (*CancelBookingResult, error) {
	if !validUUID(in.BookingID) || !validUUID(in.UserID) {
		return nil, ErrNotFound
	}
	reason := in.Reason
	if reason == "" {
		reason = "Passenger requested ticket cancellation"
	}
	var out *CancelBookingResult
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var tripID string
		if err := tx.QueryRow(ctx, `SELECT trip_id FROM bookings WHERE id = $1 AND user_id = $2`,
			in.BookingID, in.UserID).Scan(&tripID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var departureAt time.Time
		var tripStatus string
		if err := tx.QueryRow(ctx, `SELECT departure_at, status FROM trips WHERE id = $1 FOR UPDATE`, tripID).
			Scan(&departureAt, &tripStatus); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		now := time.Now().UTC()
		if !departureAt.After(now) {
			return ErrDeparturePassed
		}

		b, err := scanBooking(tx.QueryRow(ctx, `SELECT `+bookingColumns+`
			FROM bookings WHERE id = $1 AND user_id = $2 FOR UPDATE`, in.BookingID, in.UserID))
		if err != nil {
			return err
		}
		if b.State != domain.BookingConfirmed {
			return ErrConflict
		}

		rows, err := tx.Query(ctx, `
			SELECT bs.seat_id, bs.label, bs.fare_paise, s.deck, s.seat_type
			FROM booking_seats bs
			JOIN seats s ON s.id = bs.seat_id
			WHERE bs.booking_id = $1 AND bs.released_at IS NULL
			ORDER BY bs.label FOR UPDATE OF bs, s`, in.BookingID)
		if err != nil {
			return err
		}
		var liveSeats []domain.BookedSeat
		for rows.Next() {
			var st domain.BookedSeat
			if err := rows.Scan(&st.SeatID, &st.Label, &st.FarePaise, &st.Deck, &st.SeatType); err != nil {
				rows.Close()
				return err
			}
			liveSeats = append(liveSeats, st)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(liveSeats) == 0 {
			return ErrConflict
		}

		var cancelSeats, keepSeats []domain.BookedSeat
		if len(in.SeatIDs) == 0 {
			cancelSeats = liveSeats
		} else {
			want := make(map[string]bool, len(in.SeatIDs))
			for _, id := range in.SeatIDs {
				want[id] = true
			}
			for _, st := range liveSeats {
				if want[st.SeatID] {
					cancelSeats = append(cancelSeats, st)
				} else {
					keepSeats = append(keepSeats, st)
				}
			}
			if len(cancelSeats) == 0 || len(cancelSeats) != len(want) {
				return ErrConflict
			}
		}

		fullCancel := len(keepSeats) == 0
		var cancelFare, keepFare int64
		cancelIDs := make([]string, len(cancelSeats))
		cancelLabels := make([]string, len(cancelSeats))
		cancelledLabelSet := make(map[string]bool, len(cancelSeats))
		for i, st := range cancelSeats {
			cancelFare += st.FarePaise
			cancelIDs[i] = st.SeatID
			cancelLabels[i] = st.Label
			cancelledLabelSet[st.Label] = true
		}
		for _, st := range keepSeats {
			keepFare += st.FarePaise
		}

		preview := ComputeCancellationPreview(cancelFare, departureAt, now)
		if !preview.Allowed {
			return ErrDeparturePassed
		}

		tag, err := tx.Exec(ctx, `
			UPDATE seats
			SET status = 'AVAILABLE', holder_user_id = NULL, booking_id = NULL,
			    hold_expires_at = NULL, version = version + 1
			WHERE trip_id = $1 AND booking_id = $2 AND id::text = ANY($3) AND status = 'SOLD'`,
			tripID, in.BookingID, cancelIDs)
		if err != nil {
			return err
		}
		if int(tag.RowsAffected()) != len(cancelIDs) {
			return ErrConflict
		}
		if _, err := tx.Exec(ctx, `
			UPDATE booking_seats SET released_at = now()
			WHERE booking_id = $1 AND seat_id::text = ANY($2) AND released_at IS NULL`,
			in.BookingID, cancelIDs); err != nil {
			return err
		}

		var updated *domain.Booking
		if fullCancel {
			updated, err = scanBooking(tx.QueryRow(ctx, `
				UPDATE bookings
				SET state = 'CANCELLED', failure_code = 'user_cancelled',
				    cancellation_reason = $2, cancelled_at = now(),
				    refunded_paise = refunded_paise + $3,
				    version = version + 1, updated_at = now()
				WHERE id = $1
				RETURNING `+bookingColumns,
				in.BookingID, reason, preview.RefundAmountPaise))
		} else {
			keptPassengers := make([]domain.Passenger, 0, len(keepSeats))
			for _, p := range b.Passengers {
				if !cancelledLabelSet[p.SeatLabel] {
					keptPassengers = append(keptPassengers, p)
				}
			}
			keptJSON, _ := json.Marshal(keptPassengers)
			updated, err = scanBooking(tx.QueryRow(ctx, `
				UPDATE bookings
				SET seat_count = $2, amount_paise = $3, passengers = $4::jsonb,
				    cancellation_reason = $5, refunded_paise = refunded_paise + $6,
				    version = version + 1, updated_at = now()
				WHERE id = $1
				RETURNING `+bookingColumns,
				in.BookingID, len(keepSeats), keepFare, string(keptJSON), reason, preview.RefundAmountPaise))
		}
		if err != nil {
			return err
		}

		reopened := false
		if domain.TripStatus(tripStatus) == domain.TripComplete {
			rTag, rErr := tx.Exec(ctx, `
				UPDATE trips SET status = 'OPEN', updated_at = now()
				WHERE id = $1 AND status = 'COMPLETE' AND departure_at > now()`, tripID)
			if rErr != nil {
				return rErr
			}
			reopened = rTag.RowsAffected() == 1
		}

		var refundID string
		if preview.RefundAmountPaise > 0 {
			var gateway, gatewayPaymentID string
			pErr := tx.QueryRow(ctx, `
				SELECT gateway, gateway_payment_id FROM payment_transactions WHERE booking_id = $1`,
				in.BookingID).Scan(&gateway, &gatewayPaymentID)
			if pErr == nil && gatewayPaymentID != "" {
				refundReason := fmt.Sprintf("Ticket cancellation (%s, %d%% refund on seats %s)",
					preview.AppliedTier, preview.RefundPercent, joinLabels(cancelLabels))
				if err := tx.QueryRow(ctx, `
					INSERT INTO refunds (booking_id, payment_id, gateway, amount_paise, reason, status)
					VALUES ($1, $2, $3, $4, $5, 'PENDING')
					RETURNING id`,
					in.BookingID, gatewayPaymentID, gateway, preview.RefundAmountPaise, refundReason).Scan(&refundID); err != nil {
					return err
				}
			}
		}

		title := "Ticket cancelled"
		if !fullCancel {
			title = "Partial seat cancellation confirmed"
		}
		body := fmt.Sprintf("Seats %s have been cancelled and released. Refund of ₹%.2f (%d%%) has been initiated.",
			joinLabels(cancelLabels), float64(preview.RefundAmountPaise)/100.0, preview.RefundPercent)
		if err := notify(ctx, tx, b.UserID, tripID, "booking_cancelled", title, body); err != nil {
			return err
		}
		if err := emit(ctx, tx, "booking.cancelled", in.BookingID, map[string]any{
			"trip_id": tripID, "booking_id": in.BookingID, "user_id": b.UserID,
			"cancelled_seats": cancelLabels, "full_cancel": fullCancel,
			"refund_paise": preview.RefundAmountPaise, "reopened": reopened,
		}); err != nil {
			return err
		}

		out = &CancelBookingResult{
			Booking:        updated,
			TripID:         tripID,
			CancelledSeats: cancelSeats,
			RemainingSeats: keepSeats,
			FullCancel:     fullCancel,
			TripReopened:   reopened,
			Preview:        preview,
			RefundID:       refundID,
		}
		return nil
	})
	return out, err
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


type DemoResetResult struct {
	AffectedTrips   []string `json:"affected_trips"`
	ReleasedHolds   int      `json:"released_holds"`
	ClearedWaiting  int      `json:"cleared_waiting"`
	ResetSoldSeats  int      `json:"reset_sold_seats"`
}

// ResetDemoBookings releases synthetic demo.*@payqueue.dev holds and waiting entries
// (either on one trip when tripID != "", or across all trips when tripID == "").
// When fullTripReset is true (for a specific tripID in DEV_MODE), it resets all seats
// on that trip back to AVAILABLE and reopens the sale for a fresh live demonstration.
func (s *Store) ResetDemoBookings(ctx context.Context, tripID string, fullTripReset bool) (*DemoResetResult, error) {
	if tripID != "" && !validUUID(tripID) {
		return nil, ErrNotFound
	}
	out := &DemoResetResult{AffectedTrips: []string{}}
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		var tripIDs []string
		if tripID != "" {
			if err := lockTrip(ctx, tx, tripID); err != nil {
				return err
			}
			tripIDs = []string{tripID}
		} else {
			rows, err := tx.Query(ctx, `
				SELECT DISTINCT b.trip_id::text
				FROM bookings b
				JOIN users u ON u.id = b.user_id
				WHERE u.email LIKE 'demo.%@payqueue.dev'
				  AND b.state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING')`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				tripIDs = append(tripIDs, id)
			}
			rows.Close()
			for _, id := range tripIDs {
				if err := lockTrip(ctx, tx, id); err != nil {
					return err
				}
			}
		}
		out.AffectedTrips = tripIDs
		if len(tripIDs) == 0 {
			return nil
		}

		if fullTripReset && tripID != "" {
			sTag, err := tx.Exec(ctx, `
				UPDATE seats
				SET status = 'AVAILABLE', holder_user_id = NULL, booking_id = NULL,
				    hold_expires_at = NULL, version = version + 1
				WHERE trip_id = $1 AND status IN ('HELD', 'SOLD')`, tripID)
			if err != nil {
				return err
			}
			out.ResetSoldSeats = int(sTag.RowsAffected())
			if _, err := tx.Exec(ctx, `
				UPDATE booking_seats SET released_at = now()
				WHERE trip_id = $1 AND released_at IS NULL`, tripID); err != nil {
				return err
			}
			bTag, err := tx.Exec(ctx, `
				UPDATE bookings
				SET state = 'CANCELLED', failure_code = 'admin_trip_reset',
				    cancellation_reason = 'Admin reset departure for fresh demo',
				    hold_expires_at = NULL, cancelled_at = COALESCE(cancelled_at, now()),
				    version = version + 1, updated_at = now()
				WHERE trip_id = $1
				  AND state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING', 'CONFIRMED')`, tripID)
			if err != nil {
				return err
			}
			out.ReleasedHolds = int(bTag.RowsAffected())
			if _, err := tx.Exec(ctx, `
				UPDATE queue_entries SET state = 'LEFT', terminal_at = now()
				WHERE trip_id = $1 AND state IN ('WAITING', 'ADMITTED')`, tripID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE trips SET status = 'OPEN', updated_at = now()
				WHERE id = $1 AND status IN ('COMPLETE', 'CLOSED', 'SCHEDULED')`, tripID); err != nil {
				return err
			}
			return nil
		}

		// Demo-only cleanup: release seats held by demo.*@payqueue.dev and cancel their waiting/held rows.
		hTag, err := tx.Exec(ctx, `
			UPDATE seats s
			SET status = 'AVAILABLE', holder_user_id = NULL, booking_id = NULL,
			    hold_expires_at = NULL, version = s.version + 1
			FROM users u
			WHERE s.holder_user_id = u.id
			  AND u.email LIKE 'demo.%@payqueue.dev'
			  AND s.status = 'HELD'
			  AND s.trip_id::text = ANY($1)`, tripIDs)
		if err != nil {
			return err
		}
		out.ReleasedHolds = int(hTag.RowsAffected())

		if _, err := tx.Exec(ctx, `
			UPDATE booking_seats bs
			SET released_at = now()
			FROM bookings b
			JOIN users u ON u.id = b.user_id
			WHERE bs.booking_id = b.id
			  AND bs.released_at IS NULL
			  AND u.email LIKE 'demo.%@payqueue.dev'
			  AND b.trip_id::text = ANY($1)
			  AND b.state IN ('SEAT_HELD', 'PAYMENT_PENDING')`, tripIDs); err != nil {
			return err
		}

		wTag, err := tx.Exec(ctx, `
			UPDATE bookings b
			SET state = 'CANCELLED', failure_code = 'admin_demo_reset',
			    cancellation_reason = 'Cleared synthetic demo riders',
			    hold_expires_at = NULL, cancelled_at = now(),
			    version = b.version + 1, updated_at = now()
			FROM users u
			WHERE b.user_id = u.id
			  AND u.email LIKE 'demo.%@payqueue.dev'
			  AND b.trip_id::text = ANY($1)
			  AND b.state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING')`, tripIDs)
		if err != nil {
			return err
		}
		out.ClearedWaiting = int(wTag.RowsAffected()) - out.ReleasedHolds
		if out.ClearedWaiting < 0 {
			out.ClearedWaiting = 0
		}

		if _, err := tx.Exec(ctx, `
			UPDATE queue_entries qe
			SET state = 'LEFT', terminal_at = now()
			FROM users u
			WHERE qe.user_id = u.id
			  AND u.email LIKE 'demo.%@payqueue.dev'
			  AND qe.trip_id::text = ANY($1)
			  AND qe.state IN ('WAITING', 'ADMITTED')`, tripIDs); err != nil {
			return err
		}
		return nil
	})
	return out, err
}
