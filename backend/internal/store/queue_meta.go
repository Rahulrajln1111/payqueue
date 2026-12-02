package store

import (
	"context"
	"time"
)

// OpenTripIDs lists trips whose sale is live. The admission controller iterates this
// set; it deliberately has no departure cutoff so a trip that is still selling is
// never dropped from promotion.
func (s *Store) OpenTripIDs(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id FROM trips WHERE status = 'OPEN' ORDER BY sale_open_at ASC LIMIT 500`)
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

func (s *Store) WaitingCount(ctx context.Context, tripID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM bookings
		WHERE trip_id = $1 AND state IN ('QUEUED', 'WAITING')`, tripID).Scan(&n)
	return n, err
}

func (s *Store) ActiveHoldCount(ctx context.Context, tripID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM bookings
		WHERE trip_id = $1 AND state IN ('SEAT_HELD', 'PAYMENT_PENDING')`, tripID).Scan(&n)
	return n, err
}

func (s *Store) RecordRefundAttempt(ctx context.Context, id, lastError string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE refunds
		SET attempts = attempts + 1, last_error = $2,
		    status = CASE WHEN attempts + 1 >= 5 THEN 'FAILED' ELSE status END
		WHERE id = $1`, id, lastError)
	return err
}

func (s *Store) RefundProgress(ctx context.Context, since time.Duration) (attempted, processed int64, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE status = 'PROCESSED')
		FROM refunds WHERE created_at > now() - make_interval(secs => $1)`, since.Seconds()).
		Scan(&attempted, &processed)
	return
}
