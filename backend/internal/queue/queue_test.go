package queue

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func openTestRedis(t *testing.T) *Manager {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "localhost:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: 14})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Skipf("redis unavailable at %s: %v", addr, err)
	}
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Fatalf("flush test redis db: %v", err)
	}
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background())
		_ = rdb.Close()
	})
	return New(rdb)
}

func TestQueueMonotonicTokensAndFIFOAdmission(t *testing.T) {
	m := openTestRedis(t)
	ctx := context.Background()
	tripID := "trip-fifo-test"

	const n = 40
	tokens := make([]int64, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tok, err := m.NextToken(ctx, tripID)
			if err != nil {
				t.Errorf("NextToken: %v", err)
				return
			}
			tokens[idx] = tok
		}(i)
	}
	wg.Wait()

	seen := make(map[int64]bool, n)
	for _, tok := range tokens {
		if tok < 1 || tok > n || seen[tok] {
			t.Fatalf("invalid or duplicate token %d in %v", tok, tokens)
		}
		seen[tok] = true
	}

	// Enqueue 3 riders; duplicate Enqueue must NOT change user-1's FIFO rank.
	_ = m.Enqueue(ctx, tripID, "user-1", 1)
	_ = m.Enqueue(ctx, tripID, "user-2", 2)
	_ = m.Enqueue(ctx, tripID, "user-3", 3)
	_ = m.Enqueue(ctx, tripID, "user-1", 999)

	pos, total, ok, err := m.Position(ctx, tripID, "user-1")
	if err != nil || !ok || pos != 1 || total != 3 {
		t.Fatalf("expected user-1 at pos=1 total=3, got pos=%d total=%d ok=%v err=%v", pos, total, ok, err)
	}

	head, ok, err := m.Head(ctx, tripID)
	if err != nil || !ok || head.UserID != "user-1" || head.Token != 1 {
		t.Fatalf("unexpected head: %+v ok=%v err=%v", head, ok, err)
	}

	// Atomic ZREM + HSET admission.
	err = m.Admit(ctx, tripID, AdmittedSlot{
		BookingID: "b-1", UserID: "user-1", Token: 1, SeatCount: 1,
		Seats: []string{"L01"}, HoldExpiresAt: time.Now().Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	admitted, _ := m.AdmittedCount(ctx, tripID)
	waiting, _ := m.WaitingSize(ctx, tripID)
	if admitted != 1 || waiting != 2 {
		t.Fatalf("expected admitted=1 waiting=2, got admitted=%d waiting=%d", admitted, waiting)
	}

	// RemoveAdmitted frees the slot cleanly.
	if err := m.RemoveAdmitted(ctx, tripID, "user-1"); err != nil {
		t.Fatalf("remove admitted: %v", err)
	}
	if admitted, _ = m.AdmittedCount(ctx, tripID); admitted != 0 {
		t.Fatalf("expected admitted=0 after removal, got %d", admitted)
	}

	// Rebuild never lowers token counter.
	if err := m.Rebuild(ctx, tripID, 5, []WaitingItem{{UserID: "user-2", Token: 2}}, nil); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	nextTok, err := m.NextToken(ctx, tripID)
	if err != nil || nextTok <= n {
		t.Fatalf("expected NextToken > %d after rebuild, got %d (err=%v)", n, nextTok, err)
	}
	_ = fmt.Sprint(nextTok)
}

func TestFairOrderingByLoadBalancerNTPTimestamp(t *testing.T) {
	m := openTestRedis(t)
	ctx := context.Background()
	tripID := "trip-lb-ntp-order"

	baseNs := time.Date(2026, 12, 2, 12, 30, 0, 0, time.UTC).UnixNano()
	// Simulate user-earlier hitting LB first (baseNs + 10us) on slow backend (token 2),
	// while user-later hit LB second (baseNs + 50us) on fast backend (token 1).
	if err := m.EnqueueWithTimestamp(ctx, tripID, "user-later", 1, baseNs+50_000); err != nil {
		t.Fatalf("enqueue later: %v", err)
	}
	if err := m.EnqueueWithTimestamp(ctx, tripID, "user-earlier", 2, baseNs+10_000); err != nil {
		t.Fatalf("enqueue earlier: %v", err)
	}

	head, ok, err := m.Head(ctx, tripID)
	if err != nil || !ok || head.UserID != "user-earlier" {
		t.Fatalf("expected user-earlier at head by LB NTP timestamp, got %+v (ok=%v err=%v)", head, ok, err)
	}
}
