package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/payqueue/busqueue/internal/domain"
)

type OutboxEvent struct {
	ID          int64
	Topic       string
	AggregateID string
	Payload     []byte
}

func (s *Store) FetchOutbox(ctx context.Context, limit int) ([]OutboxEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, topic, aggregate_id, payload FROM outbox
		WHERE published_at IS NULL ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEvent
	for rows.Next() {
		var e OutboxEvent
		if err := rows.Scan(&e.ID, &e.Topic, &e.AggregateID, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) MarkOutboxPublished(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE outbox SET published_at = now(), attempts = attempts + 1
		WHERE id = ANY($1)`, ids)
	return err
}

// DrainOutbox claims unpublished outbox rows with SKIP LOCKED, invokes publish for
// each row, marks succeeded rows published, and increments attempts on failures.
func (s *Store) DrainOutbox(ctx context.Context, limit int, publish func(OutboxEvent) error) (int, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	publishedCount := 0
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, topic, aggregate_id, payload
			FROM outbox
			WHERE published_at IS NULL AND attempts < 10
			ORDER BY id ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED`, limit)
		if err != nil {
			return err
		}
		var events []OutboxEvent
		for rows.Next() {
			var e OutboxEvent
			if err := rows.Scan(&e.ID, &e.Topic, &e.AggregateID, &e.Payload); err != nil {
				rows.Close()
				return err
			}
			events = append(events, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		var okIDs, failIDs []int64
		for _, e := range events {
			if err := publish(e); err != nil {
				failIDs = append(failIDs, e.ID)
			} else {
				okIDs = append(okIDs, e.ID)
			}
		}
		if len(okIDs) > 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE outbox SET published_at = now(), attempts = attempts + 1
				WHERE id = ANY($1)`, okIDs); err != nil {
				return err
			}
			publishedCount = len(okIDs)
		}
		if len(failIDs) > 0 {
			if _, err := tx.Exec(ctx, `
				UPDATE outbox SET attempts = attempts + 1
				WHERE id = ANY($1)`, failIDs); err != nil {
				return err
			}
		}
		return nil
	})
	return publishedCount, err
}

func (s *Store) OutboxBacklog(ctx context.Context) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE published_at IS NULL AND attempts < 10`).Scan(&n)
	return n, err
}

func (s *Store) InsertAudit(ctx context.Context, actorUserID, tripID, action string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO audit_events (actor_user_id, trip_id, action, detail)
		VALUES (NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, $3, $4)`,
		actorUserID, tripID, action, detail)
	if err != nil {
		return fmt.Errorf("insert audit: %w", err)
	}
	return nil
}

func (s *Store) ListNotifications(ctx context.Context, userID string, limit int) ([]domain.Notification, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT id, type, title, body, created_at, read_at
		FROM notifications WHERE user_id = $1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Notification
	for rows.Next() {
		var n domain.Notification
		if err := rows.Scan(&n.ID, &n.Type, &n.Title, &n.Body, &n.CreatedAt, &n.ReadAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) MarkNotificationsRead(ctx context.Context, userID string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE notifications SET read_at = now() WHERE user_id = $1 AND read_at IS NULL`, userID)
	return err
}

func (s *Store) UnreadNotificationCount(ctx context.Context, userID string) (int64, error) {
	var n int64
	err := s.Pool.QueryRow(ctx,
		`SELECT count(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL`, userID).Scan(&n)
	return n, err
}
