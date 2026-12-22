package server

import (
	"testing"
	"time"
)

func TestQuantGlassConfirmationSequences(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		mode string
		want int
	}{{"consecutive", 1}, {"cumulative", 3}} {
		t.Run(tc.mode, func(t *testing.T) {
			var s quantGlassConfirmation
			for i, reverse := range []bool{true, true, false, true} {
				s = advanceQuantGlassConfirmation(s, start.Add(time.Duration(i)*10*time.Minute), reverse, tc.mode)
			}
			if s.Count != tc.want {
				t.Fatalf("count = %d, want %d", s.Count, tc.want)
			}
			if got := advanceQuantGlassConfirmation(s, s.LastSlot, true, tc.mode); got.Count != s.Count {
				t.Fatal("duplicate slot counted")
			}
		})
	}
	s := advanceQuantGlassConfirmation(quantGlassConfirmation{Count: 4, LastSlot: start}, start.Add(20*time.Minute), true, "consecutive")
	if s.Count != 1 {
		t.Fatalf("missing slot did not reset: %d", s.Count)
	}
}
