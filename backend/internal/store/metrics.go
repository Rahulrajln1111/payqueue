package store

import (
	"context"
	"fmt"
)

// TripMetrics backs the admin dashboard: queue depth is filled in by the queue
// service because it lives in Redis, everything else is durable truth.
type TripMetrics struct {
	TripID          string  `json:"trip_id"`
	TotalSeats      int     `json:"total_seats"`
	SoldSeats       int     `json:"sold_seats"`
	HeldSeats       int     `json:"held_seats"`
	AvailableSeats  int     `json:"available_seats"`
	Waiting         int64   `json:"waiting"`
	Admitted        int64   `json:"admitted"`
	Promotions      int64   `json:"promotions"`
	Confirmed       int64   `json:"confirmed_bookings"`
	Failed          int64   `json:"failed_bookings"`
	Expired         int64   `json:"expired_bookings"`
	SoldOut         int64   `json:"sold_out_users"`
	AvgHoldSeconds  float64 `json:"avg_hold_seconds"`
	RevenuePaise    int64   `json:"revenue_paise"`
	PaymentAttempts int64   `json:"payment_attempts"`
	PaymentSuccess  int64   `json:"payment_success"`
}

func (s *Store) TripMetrics(ctx context.Context, tripID string) (*TripMetrics, error) {
	if !validUUID(tripID) {
		return nil, ErrNotFound
	}
	var exists bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trips WHERE id = $1)`, tripID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check trip: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}
	m := &TripMetrics{TripID: tripID}
	err := s.Pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE status = 'SOLD'),
		       count(*) FILTER (WHERE status = 'HELD'),
		       count(*) FILTER (WHERE status = 'AVAILABLE')
		FROM seats WHERE trip_id = $1`, tripID).
		Scan(&m.TotalSeats, &m.SoldSeats, &m.HeldSeats, &m.AvailableSeats)
	if err != nil {
		return nil, fmt.Errorf("seat metrics: %w", err)
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'WAITING'),
		       count(*) FILTER (WHERE state = 'ADMITTED'),
		       count(*) FILTER (WHERE promoted_from_failure_of IS NOT NULL),
		       count(*) FILTER (WHERE state = 'PAID'),
		       count(*) FILTER (WHERE state = 'FAILED'),
		       count(*) FILTER (WHERE state = 'EXPIRED'),
		       count(*) FILTER (WHERE state = 'SOLD_OUT')
		FROM queue_entries WHERE trip_id = $1`, tripID).
		Scan(&m.Waiting, &m.Admitted, &m.Promotions, &m.Confirmed, &m.Failed, &m.Expired, &m.SoldOut)
	if err != nil {
		return nil, fmt.Errorf("queue metrics: %w", err)
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT COALESCE(avg(EXTRACT(EPOCH FROM (terminal_at - admitted_at))), 0)
		FROM queue_entries
		WHERE trip_id = $1 AND admitted_at IS NOT NULL AND terminal_at IS NOT NULL`, tripID).
		Scan(&m.AvgHoldSeconds)
	if err != nil {
		return nil, fmt.Errorf("hold metrics: %w", err)
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT COALESCE(sum(b.amount_paise), 0)
		FROM bookings b WHERE b.trip_id = $1 AND b.state = 'CONFIRMED'`, tripID).
		Scan(&m.RevenuePaise)
	if err != nil {
		return nil, fmt.Errorf("revenue metrics: %w", err)
	}
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE pt.status = 'SUCCESS')
		FROM payment_transactions pt
		JOIN bookings b ON b.id = pt.booking_id
		WHERE b.trip_id = $1`, tripID).
		Scan(&m.PaymentAttempts, &m.PaymentSuccess)
	if err != nil {
		return nil, fmt.Errorf("payment metrics: %w", err)
	}
	return m, nil
}

type PlatformMetrics struct {
	OpenTrips      int64            `json:"open_trips"`
	ScheduledTrips int64            `json:"scheduled_trips"`
	Users          int64            `json:"users"`
	Bookings       int64            `json:"bookings"`
	Confirmed      int64            `json:"confirmed"`
	RevenuePaise   int64            `json:"revenue_paise"`
	PaymentSuccess int64            `json:"payment_success"`
	PaymentFailed  int64            `json:"payment_failed"`
	PendingRefunds int64            `json:"pending_refunds"`
	Webhooks       int64            `json:"webhooks_received"`
	OutboxBacklog  int64            `json:"outbox_backlog"`
	ByState        map[string]int64 `json:"bookings_by_state"`
}

func (s *Store) PlatformMetrics(ctx context.Context) (*PlatformMetrics, error) {
	m := &PlatformMetrics{ByState: map[string]int64{}}
	err := s.Pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM trips WHERE status = 'OPEN'),
		       (SELECT count(*) FROM trips WHERE status = 'SCHEDULED'),
		       (SELECT count(*) FROM users),
		       (SELECT count(*) FROM bookings),
		       (SELECT count(*) FROM bookings WHERE state = 'CONFIRMED'),
		       (SELECT COALESCE(sum(amount_paise), 0) FROM bookings WHERE state = 'CONFIRMED'),
		       (SELECT count(*) FROM payment_transactions WHERE status = 'SUCCESS'),
		       (SELECT count(*) FROM payment_transactions WHERE status = 'FAILED'),
		       (SELECT count(*) FROM refunds WHERE status = 'PENDING'),
		       (SELECT count(*) FROM webhook_events),
		       (SELECT count(*) FROM outbox WHERE published_at IS NULL AND attempts < 10)`).
		Scan(&m.OpenTrips, &m.ScheduledTrips, &m.Users, &m.Bookings, &m.Confirmed, &m.RevenuePaise,
			&m.PaymentSuccess, &m.PaymentFailed, &m.PendingRefunds, &m.Webhooks, &m.OutboxBacklog)
	if err != nil {
		return nil, fmt.Errorf("platform metrics: %w", err)
	}
	rows, err := s.Pool.Query(ctx, `SELECT state, count(*) FROM bookings GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int64
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		m.ByState[state] = n
	}
	return m, rows.Err()
}
