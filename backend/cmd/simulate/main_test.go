package main

import "testing"

func TestSimulationInvariants(t *testing.T) {
	result := run(simConfig{
		seats: 200, users: 5000, p: 0.7, ttl: 120, abandon: 0.1,
		median: 40, sigma: 0.4, seed: 7,
	})
	if result.DuplicateAllocs != 0 {
		t.Fatalf("duplicate allocations: %d", result.DuplicateAllocs)
	}
	if result.Oversubscribed != 0 {
		t.Fatalf("concurrent checkouts exceeded capacity: %d", result.Oversubscribed)
	}
	if result.Sold > result.Seats {
		t.Fatalf("sold %d > seats %d", result.Sold, result.Seats)
	}
	if result.PeakCheckouts > result.Seats {
		t.Fatalf("peak checkouts %d > seats %d", result.PeakCheckouts, result.Seats)
	}
	if result.SellThrough <= 0 || result.SellThrough > 1 {
		t.Fatalf("sell-through out of range: %f", result.SellThrough)
	}
	if result.JainFairness <= 0 || result.JainFairness > 1 {
		t.Fatalf("jain index out of range: %f", result.JainFairness)
	}
	if result.CompletionSeconds <= 0 {
		t.Fatal("expected a positive completion time")
	}
}

func TestSimulationSellsOutWithDeepBacklog(t *testing.T) {
	result := run(simConfig{
		seats: 100, users: 100000, p: 0.9, ttl: 300, abandon: 0.05,
		median: 60, sigma: 0.5, seed: 11,
	})
	if !result.Completed || result.Sold != 100 {
		t.Fatalf("expected a sell-out, got sold=%d completed=%v", result.Sold, result.Completed)
	}
	if result.SellThrough != 1 {
		t.Fatalf("expected 100%% sell-through, got %f", result.SellThrough)
	}
	if result.DuplicateAllocs != 0 || result.Oversubscribed != 0 {
		t.Fatalf("invariant violated: duplicates=%d oversub=%d",
			result.DuplicateAllocs, result.Oversubscribed)
	}
}

func TestSimulationDeterministicPerSeed(t *testing.T) {
	config := simConfig{
		seats: 50, users: 400, p: 0.75, ttl: 180, abandon: 0.1,
		median: 50, sigma: 0.45, seed: 99,
	}
	first := run(config)
	second := run(config)
	if first.Sold != second.Sold || first.CompletionSeconds != second.CompletionSeconds ||
		first.Promotions != second.Promotions {
		t.Fatalf("simulation is not reproducible: %+v vs %+v", first, second)
	}
}
