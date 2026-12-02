// Command simulate is the HLD evaluation harness: a discrete-event simulation of the
// dual-queue mechanism with stochastic payment outcomes, a hold TTL and abandonment.
// It validates the design's invariants (no duplicate seat, no oversubscription) and
// reports the metrics from section 9.2, including Jain's fairness index.
package main

import (
	"container/heap"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"time"
)

type event struct {
	at    float64
	user  int
	seat  int
	ok    bool
	order int
}

type eventHeap []event

func (h eventHeap) Len() int { return len(h) }
func (h eventHeap) Less(i, j int) bool {
	return h[i].at < h[j].at || (h[i].at == h[j].at && h[i].order < h[j].order)
}
func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *eventHeap) Push(x any)   { *h = append(*h, x.(event)) }
func (h *eventHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

type result struct {
	Seats              int     `json:"seats"`
	Users              int     `json:"users"`
	SuccessProbability float64 `json:"success_probability"`
	HoldTTLSeconds     float64 `json:"hold_ttl_seconds"`
	Seed               int64   `json:"seed"`
	Completed          bool    `json:"completed"`
	Sold               int     `json:"sold"`
	SellThrough        float64 `json:"sell_through"`
	CompletionSeconds  float64 `json:"completion_seconds"`
	Promotions         int     `json:"promotions"`
	DuplicateAllocs    int     `json:"duplicate_allocations"`
	Oversubscribed     int     `json:"oversubscription_events"`
	PeakCheckouts      int     `json:"peak_concurrent_checkouts"`
	WastedHoldSeconds  float64 `json:"wasted_hold_seconds"`
	WaitP50            float64 `json:"wait_p50_seconds"`
	WaitP95            float64 `json:"wait_p95_seconds"`
	WaitP99            float64 `json:"wait_p99_seconds"`
	JainFairness       float64 `json:"jain_fairness_index"`
	UnservedUsers      int     `json:"unserved_users"`
	Rounds             float64 `json:"expected_rounds"`
}

func main() {
	seats := flag.Int("seats", 1000, "seats available in the sale")
	users := flag.Int("users", 50000, "users attempting to book")
	successP := flag.Float64("p", 0.80, "payment success probability")
	ttl := flag.Float64("ttl", 300, "hold TTL in seconds")
	abandon := flag.Float64("abandon", 0.10, "probability a user abandons before paying")
	median := flag.Float64("median", 60, "median payment time in seconds")
	sigma := flag.Float64("sigma", 0.5, "log-normal sigma of payment time")
	trials := flag.Int("trials", 3, "number of independent runs")
	seed := flag.Int64("seed", 42, "base RNG seed")
	jsonOut := flag.Bool("json", false, "emit JSON instead of a table")
	flag.Parse()

	if *seats <= 0 || *users <= 0 {
		fmt.Fprintln(os.Stderr, "seats and users must be positive")
		os.Exit(2)
	}

	results := make([]result, 0, *trials)
	for t := 0; t < *trials; t++ {
		results = append(results, run(simConfig{
			seats: *seats, users: *users, p: *successP, ttl: *ttl,
			abandon: *abandon, median: *median, sigma: *sigma, seed: *seed + int64(t),
		}))
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(results)
		return
	}

	fmt.Printf("\nDual-queue simulation · seats=%d users=%d p=%.2f ttl=%.0fs abandon=%.2f (median pay %.0fs)\n\n",
		*seats, *users, *successP, *ttl, *abandon, *median)
	fmt.Printf("%-7s %-9s %-11s %-10s %-9s %-8s %-9s %-10s %-9s %-8s\n",
		"run", "sold", "sell-thru", "T_complete", "promo", "dups", "oversub", "wait p95", "jain", "peak")
	for i, r := range results {
		fmt.Printf("%-7d %-9d %-11.1f%% %-10s %-9d %-8d %-9d %-10s %-9.4f %-8d\n",
			i+1, r.Sold, r.SellThrough*100, fmtSeconds(r.CompletionSeconds), r.Promotions,
			r.DuplicateAllocs, r.Oversubscribed, fmtSeconds(r.WaitP95), r.JainFairness, r.PeakCheckouts)
	}
	fmt.Println()
	fmt.Printf("invariants: duplicate allocations=%d, oversubscription events=%d (both must be 0)\n",
		results[0].DuplicateAllocs, results[0].Oversubscribed)
	fmt.Printf("expected rounds to sell out ≈ %.2f; measured completion %.0fs; unserved users=%d\n",
		results[0].Rounds, results[0].CompletionSeconds, results[0].UnservedUsers)
	fmt.Println()
}

type simConfig struct {
	seats, users  int
	p, ttl        float64
	abandon       float64
	median, sigma float64
	seed          int64
}

// run executes one discrete-event simulation. Seats are the only capacity bound:
// admitted checkouts never exceed free seats, which is the structural property that
// makes over-selling impossible.
func run(c simConfig) result {
	rng := rand.New(rand.NewSource(c.seed))
	waiting := make([]int, 0, c.users)
	joinedAt := make([]float64, c.users)
	for u := 0; u < c.users; u++ {
		waiting = append(waiting, u)
		joinedAt[u] = 0
	}
	freeSeats := make([]int, 0, c.seats)
	for s := 0; s < c.seats; s++ {
		freeSeats = append(freeSeats, s)
	}

	type admission struct {
		user   int
		seat   int
		start  float64
		expiry float64
	}
	admitted := map[int]admission{}
	seatOwner := make([]int, c.seats)
	for i := range seatOwner {
		seatOwner[i] = -1
	}
	sold := make([]bool, c.seats)
	waits := make([]float64, 0, c.seats)
	events := &eventHeap{}
	heap.Init(events)
	order := 0
	t := 0.0
	soldCount, promotions, peak := 0, 0, 0
	wasted := 0.0
	dup, oversub := 0, 0
	completion := 0.0

	admit := func(u int, now float64) {
		if len(freeSeats) == 0 {
			return
		}
		seat := freeSeats[len(freeSeats)-1]
		freeSeats = freeSeats[:len(freeSeats)-1]
		if seatOwner[seat] != -1 || sold[seat] {
			dup++
			return
		}
		seatOwner[seat] = u
		payTime := math.Exp(rng.NormFloat64()*c.sigma) * c.median
		abandoned := rng.Float64() < c.abandon
		if abandoned {
			payTime = math.Min(payTime, rng.Float64()*c.ttl*0.6+5)
		}
		if payTime > c.ttl {
			payTime = c.ttl
		}
		ok := !abandoned && rng.Float64() < c.p && payTime < c.ttl
		admitted[u] = admission{user: u, seat: seat, start: now, expiry: now + c.ttl}
		waits = append(waits, now-joinedAt[u])
		order++
		heap.Push(events, event{at: now + payTime, user: u, seat: seat, ok: ok, order: order})
		if len(admitted) > peak {
			peak = len(admitted)
		}
	}

	for u := 0; u < c.seats && u < c.users; u++ {
		w := waiting[0]
		waiting = waiting[1:]
		admit(w, 0)
	}
	if peak > c.seats {
		oversub++
	}

	for events.Len() > 0 && soldCount < c.seats {
		ev := heap.Pop(events).(event)
		t = ev.at
		a, ok := admitted[ev.user]
		if !ok {
			continue
		}
		delete(admitted, ev.user)
		if sold[a.seat] {
			dup++
			continue
		}
		if ev.ok && t < a.expiry {
			sold[a.seat] = true
			seatOwner[a.seat] = -2 // sold
			soldCount++
			if soldCount == c.seats {
				completion = t
				break
			}
			continue
		}
		// Failure or timeout: free the seat and promote the head of the queue.
		if seatOwner[a.seat] != ev.user {
			dup++
			continue
		}
		seatOwner[a.seat] = -1
		wasted += t - a.start
		if len(waiting) > 0 {
			w := waiting[0]
			waiting = waiting[1:]
			promotions++
			freeSeats = append(freeSeats, a.seat)
			admit(w, t)
		} else {
			freeSeats = append(freeSeats, a.seat)
		}
		if len(admitted) > c.seats {
			oversub++
		}
	}

	if completion == 0 && soldCount == c.seats {
		completion = t
	}
	r := result{
		Seats: c.seats, Users: c.users, SuccessProbability: c.p, HoldTTLSeconds: c.ttl,
		Seed: c.seed, Sold: soldCount, SellThrough: float64(soldCount) / float64(c.seats),
		CompletionSeconds: completion, Promotions: promotions,
		DuplicateAllocs: dup, Oversubscribed: oversub, PeakCheckouts: peak,
		WastedHoldSeconds: wasted, UnservedUsers: len(waiting),
		Completed: soldCount == c.seats,
	}
	r.WaitP50, r.WaitP95, r.WaitP99 = percentiles(waits)
	r.JainFairness = jain(waits)
	if c.p > 0 && c.p < 1 {
		r.Rounds = math.Log(0.5) / math.Log(1-c.p)
	}
	return r
}

func percentiles(values []float64) (p50, p95, p99 float64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	pick := func(q float64) float64 {
		idx := int(math.Ceil(q*float64(len(sorted)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sorted) {
			idx = len(sorted) - 1
		}
		return sorted[idx]
	}
	return pick(0.50), pick(0.95), pick(0.99)
}

// jain is Jain's fairness index: (Σx)² / (n·Σx²). 1.0 is perfectly fair.
func jain(values []float64) float64 {
	if len(values) == 0 {
		return 1
	}
	var sum, sq float64
	for _, v := range values {
		sum += v + 1 // add one second so zero waits do not collapse the index
		sq += (v + 1) * (v + 1)
	}
	return (sum * sum) / (float64(len(values)) * sq)
}

func fmtSeconds(v float64) string {
	if v <= 0 {
		return "—"
	}
	d := time.Duration(v * float64(time.Second)).Round(time.Second)
	if d > time.Hour {
		return fmt.Sprintf("%.1fh", d.Hours())
	}
	return d.String()
}
