package store

import (
	"testing"
	"time"
)

func TestComputeCancellationPreviewSlabs(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name      string
		depOffset time.Duration
		wantAllow bool
		wantPct   int
		wantRef   int64
		wantFee   int64
	}{
		{"gt_24h_90pct", 30 * time.Hour, true, 90, 1800_00, 200_00},
		{"12_to_24h_75pct", 18 * time.Hour, true, 75, 1500_00, 500_00},
		{"4_to_12h_50pct", 6 * time.Hour, true, 50, 1000_00, 1000_00},
		{"lt_4h_25pct", 2 * time.Hour, true, 25, 500_00, 1500_00},
		{"after_departure_disallowed", -10 * time.Minute, false, 0, 0, 2000_00},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ComputeCancellationPreview(2000_00, now.Add(tc.depOffset), now)
			if p.Allowed != tc.wantAllow {
				t.Fatalf("allowed=%v, want %v", p.Allowed, tc.wantAllow)
			}
			if p.RefundPercent != tc.wantPct {
				t.Fatalf("pct=%d, want %d", p.RefundPercent, tc.wantPct)
			}
			if p.RefundAmountPaise != tc.wantRef || p.CancellationFeePaise != tc.wantFee {
				t.Fatalf("refund=%d fee=%d, want refund=%d fee=%d",
					p.RefundAmountPaise, p.CancellationFeePaise, tc.wantRef, tc.wantFee)
			}
		})
	}
}
