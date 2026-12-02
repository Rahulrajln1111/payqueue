// Package queue implements the dual-queue mechanism from the HLD:
//
//	q:{trip}:waiting   ZSET  (score = monotonic queue token) — strict FIFO overflow queue
//	q:{trip}:admitted  HASH  (user -> slot JSON)              — payment queue, 1:1 with held seats
//	q:{trip}:token     INCR  — strictly increasing token, so FIFO never depends on wall clock
//
// Every structure is a hot-path cache: the durable ordering lives in PostgreSQL
// (bookings + queue_entries) and is restored with Restore after a Redis loss.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const keyPrefix = "pq:"

var (
	ErrNotInQueue = errors.New("user is not in the waiting queue")
)

type AdmittedSlot struct {
	BookingID     string    `json:"booking_id"`
	UserID        string    `json:"user_id"`
	Token         int64     `json:"token"`
	SeatCount     int       `json:"seat_count"`
	Seats         []string  `json:"seats"`
	HoldExpiresAt time.Time `json:"hold_expires_at"`
}

type WaitingItem struct {
	UserID        string
	Token         int64
	LBTimestampNs int64
}

// FairScore returns the Redis ZSET priority score for a waiting rider.
// When stamped by the NTP-synchronized Load Balancer (lbTimestampNs > 0), ordering
// uses Unix microseconds (exact in 53-bit IEEE-754 float64 up to year 2255; LB guarantees
// >=1us monotonic separation). Otherwise it falls back to the monotonic Redis token.
func FairScore(token int64, lbTimestampNs int64) float64 {
	if lbTimestampNs > 0 {
		return float64(lbTimestampNs / 1000)
	}
	return float64(token)
}

type Manager struct {
	rdb *redis.Client
}

func New(rdb *redis.Client) *Manager { return &Manager{rdb: rdb} }

func (m *Manager) Client() *redis.Client { return m.rdb }

func (m *Manager) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return m.rdb.Ping(ctx).Err()
}

func waitingKey(tripID string) string  { return keyPrefix + tripID + ":waiting" }
func admittedKey(tripID string) string { return keyPrefix + tripID + ":admitted" }
func tokenKey(tripID string) string    { return keyPrefix + tripID + ":token" }
func promoteLockKey(tripID string) string {
	return keyPrefix + tripID + ":promote_lock"
}

// AcquirePromoteLease implements the HLD single-writer Admission Controller lease
// across horizontally scaled backend replicas, avoiding redundant FOR UPDATE contention.
func (m *Manager) AcquirePromoteLease(ctx context.Context, tripID string, ttl time.Duration) (func(), bool) {
	ok, err := m.rdb.SetNX(ctx, promoteLockKey(tripID), "1", ttl).Result()
	if err != nil {
		// If Redis is transiently unreachable, fail-open: PostgreSQL FOR UPDATE remains authoritative.
		return func() {}, true
	}
	if !ok {
		return nil, false
	}
	return func() {
		_ = m.rdb.Del(context.Background(), promoteLockKey(tripID)).Err()
	}, true
}

func UserChannel(userID string) string  { return keyPrefix + "user:" + userID }
func TripChannel(tripID string) string  { return keyPrefix + "trip:" + tripID }
func EventChannel(topic string) string  { return keyPrefix + "event:" + topic }

// NextToken allocates the next strictly increasing queue token. INCR is atomic, so
// two simultaneous joins can never share a position.
func (m *Manager) NextToken(ctx context.Context, tripID string) (int64, error) {
	return m.rdb.Incr(ctx, tokenKey(tripID)).Result()
}

// Enqueue adds a user to the waiting queue. NX keeps a re-join idempotent: a
// duplicate join can never move a user forward or backward in line.
func (m *Manager) Enqueue(ctx context.Context, tripID, userID string, token int64) error {
	return m.EnqueueWithTimestamp(ctx, tripID, userID, token, 0)
}

// EnqueueWithTimestamp orders waiting users by their authoritative Load Balancer
// NTP arrival timestamp when present (lbTimestampNs > 0), falling back to token.
func (m *Manager) EnqueueWithTimestamp(ctx context.Context, tripID, userID string, token, lbTimestampNs int64) error {
	return m.rdb.ZAddNX(ctx, waitingKey(tripID), redis.Z{
		Score:  FairScore(token, lbTimestampNs),
		Member: userID,
	}).Err()
}

// Head peeks at the front of the waiting queue without removing it. The caller only
// removes the member after the seat hold is durably committed, so a crash never loses
// a waiting user.
func (m *Manager) Head(ctx context.Context, tripID string) (WaitingItem, bool, error) {
	res, err := m.rdb.ZRangeWithScores(ctx, waitingKey(tripID), 0, 0).Result()
	if err != nil {
		return WaitingItem{}, false, err
	}
	if len(res) == 0 {
		return WaitingItem{}, false, nil
	}
	member, ok := res[0].Member.(string)
	if !ok {
		return WaitingItem{}, false, fmt.Errorf("unexpected waiting member type %T", res[0].Member)
	}
	return WaitingItem{UserID: member, Token: int64(res[0].Score)}, true, nil
}

// Admit atomically moves a user from the waiting queue into the payment queue.
func (m *Manager) Admit(ctx context.Context, tripID string, slot AdmittedSlot) error {
	raw, err := json.Marshal(slot)
	if err != nil {
		return err
	}
	const script = `
		redis.call('ZREM', KEYS[1], ARGV[1])
		redis.call('HSET', KEYS[2], ARGV[1], ARGV[2])
		return 1`
	return m.rdb.Eval(ctx, script, []string{waitingKey(tripID), admittedKey(tripID)},
		slot.UserID, string(raw)).Err()
}

func (m *Manager) RemoveWaiting(ctx context.Context, tripID, userID string) (bool, error) {
	n, err := m.rdb.ZRem(ctx, waitingKey(tripID), userID).Result()
	return n > 0, err
}

func (m *Manager) RemoveAdmitted(ctx context.Context, tripID, userID string) error {
	return m.rdb.HDel(ctx, admittedKey(tripID), userID).Err()
}

// Position returns the 1-based rank in the waiting queue and the queue size.
func (m *Manager) Position(ctx context.Context, tripID, userID string) (position int64, size int64, ok bool, err error) {
	rank, err := m.rdb.ZRank(ctx, waitingKey(tripID), userID).Result()
	if errors.Is(err, redis.Nil) {
		// Not waiting; report queue size for context.
		size, err = m.rdb.ZCard(ctx, waitingKey(tripID)).Result()
		return 0, size, false, err
	}
	if err != nil {
		return 0, 0, false, err
	}
	size, err = m.rdb.ZCard(ctx, waitingKey(tripID)).Result()
	if err != nil {
		return 0, 0, false, err
	}
	return rank + 1, size, true, nil
}

func (m *Manager) WaitingSize(ctx context.Context, tripID string) (int64, error) {
	return m.rdb.ZCard(ctx, waitingKey(tripID)).Result()
}

func (m *Manager) WaitingUsers(ctx context.Context, tripID string, limit int64) ([]WaitingItem, error) {
	if limit <= 0 {
		limit = 100
	}
	res, err := m.rdb.ZRangeWithScores(ctx, waitingKey(tripID), 0, limit-1).Result()
	if err != nil {
		return nil, err
	}
	out := make([]WaitingItem, 0, len(res))
	for _, z := range res {
		member, _ := z.Member.(string)
		out = append(out, WaitingItem{UserID: member, Token: int64(z.Score)})
	}
	return out, nil
}

func (m *Manager) AdmittedSlot(ctx context.Context, tripID, userID string) (AdmittedSlot, bool, error) {
	raw, err := m.rdb.HGet(ctx, admittedKey(tripID), userID).Result()
	if errors.Is(err, redis.Nil) {
		return AdmittedSlot{}, false, nil
	}
	if err != nil {
		return AdmittedSlot{}, false, err
	}
	var slot AdmittedSlot
	if err := json.Unmarshal([]byte(raw), &slot); err != nil {
		return AdmittedSlot{}, false, err
	}
	return slot, true, nil
}

func (m *Manager) AdmittedCount(ctx context.Context, tripID string) (int64, error) {
	return m.rdb.HLen(ctx, admittedKey(tripID)).Result()
}

// PurgeWaiting drains the waiting queue and returns the removed users. Called exactly
// once when the last seat is paid for (invariant I5).
func (m *Manager) PurgeWaiting(ctx context.Context, tripID string) ([]string, error) {
	const script = `
		local members = redis.call('ZRANGE', KEYS[1], 0, -1)
		redis.call('DEL', KEYS[1])
		redis.call('DEL', KEYS[2])
		return members`
	res, err := m.rdb.Eval(ctx, script, []string{waitingKey(tripID), admittedKey(tripID)}).Result()
	if err != nil {
		return nil, err
	}
	raw, ok := res.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected purge result %T", res)
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// Initialized reports whether the trip's token counter exists. A missing counter
// means Redis lost the queue and it must be restored from PostgreSQL.
func (m *Manager) Initialized(ctx context.Context, tripID string) (bool, error) {
	n, err := m.rdb.Exists(ctx, tokenKey(tripID)).Result()
	return n > 0, err
}

// Rebuild replaces the coordination state for a trip from the durable snapshot.
// The token counter is only ever raised, never lowered, so restoring cannot hand the
// same FIFO position to two users.
func (m *Manager) Rebuild(ctx context.Context, tripID string, maxToken int64, waiting []WaitingItem, admitted []AdmittedSlot) error {
	current, err := m.rdb.Get(ctx, tokenKey(tripID)).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	if current > maxToken {
		maxToken = current
	}

	pipe := m.rdb.TxPipeline()
	pipe.Del(ctx, waitingKey(tripID))
	pipe.Del(ctx, admittedKey(tripID))
	if len(waiting) > 0 {
		zs := make([]redis.Z, 0, len(waiting))
		for _, w := range waiting {
			zs = append(zs, redis.Z{Score: FairScore(w.Token, w.LBTimestampNs), Member: w.UserID})
		}
		pipe.ZAdd(ctx, waitingKey(tripID), zs...)
	}
	for _, slot := range admitted {
		raw, err := json.Marshal(slot)
		if err != nil {
			return err
		}
		pipe.HSet(ctx, admittedKey(tripID), slot.UserID, string(raw))
	}
	pipe.Set(ctx, tokenKey(tripID), maxToken, 0)
	_, err = pipe.Exec(ctx)
	return err
}

func (m *Manager) PublishUser(ctx context.Context, userID string, payload any) error {
	return m.publish(ctx, UserChannel(userID), payload)
}

func (m *Manager) PublishTrip(ctx context.Context, tripID string, payload any) error {
	return m.publish(ctx, TripChannel(tripID), payload)
}

func (m *Manager) PublishRaw(ctx context.Context, channel string, raw []byte) error {
	return m.rdb.Publish(ctx, channel, raw).Err()
}

func (m *Manager) publish(ctx context.Context, channel string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return m.rdb.Publish(ctx, channel, raw).Err()
}

func (m *Manager) Subscribe(ctx context.Context, channels ...string) *redis.PubSub {
	return m.rdb.Subscribe(ctx, channels...)
}
