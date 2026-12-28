package store

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestOptionGammaPersistenceBoundsAndZero(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "options.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
	cutoff := at.Add(-time.Duration(domain.OptionGammaMaxHours) * time.Hour)
	if start, err := s.OptionGammaAvailableFrom(ctx, cutoff); err != nil || start != nil {
		t.Fatal(start, err)
	}
	zero := 0.
	p := domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", Time: at, Gamma: &zero, Contracts: 80, SelectedContracts: 80, EligibleContracts: 100, State: "ok"}
	if err = s.SaveOptionGamma(ctx, p); err != nil {
		t.Fatal(err)
	}
	// A second collection in the same scheduled minute updates the existing row.
	p.State = "partial"
	p.Contracts = 79
	if err = s.SaveOptionGamma(ctx, p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*float64{nil, func() *float64 { v := math.NaN(); return &v }(), func() *float64 { v := 1.1; return &v }()} {
		invalid := p
		invalid.Gamma = bad
		if err = s.SaveOptionGamma(ctx, invalid); err == nil {
			t.Fatal("invalid sample accepted")
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	latest, err := s.LatestOptionGamma(ctx, "BTCUSDT")
	if err != nil || latest.Gamma == nil || *latest.Gamma != 0 || latest.Contracts != 79 || latest.State != "partial" {
		t.Fatal(latest, err)
	}
	points, err := s.OptionGammaHistory(ctx, "BTCUSDT", at, at.Add(time.Minute))
	if err != nil || len(points) != 1 || points[0].Contracts != 79 {
		t.Fatal(points, err)
	}
}

func TestOptionGammaRetentionPreservesMinuteHistoryFor365Days(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "options.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 10, 15, 12, 7, 0, 0, time.UTC)
	cutoff := at.Add(-365 * 24 * time.Hour)
	value := -.05
	p := domain.OptionGammaPoint{Symbol: "ETHUSDT", Underlying: "ETH", Source: "deribit", Gamma: &value, Contracts: 80, State: "ok"}
	// Preserve consecutive minutes and genuine gaps across both former tier boundaries.
	want := []time.Time{
		cutoff, cutoff.Add(time.Minute), cutoff.Add(2 * time.Minute),
		at.Add(-30 * 24 * time.Hour), at.Add(-14 * 24 * time.Hour),
		at.Add(-24*time.Hour - time.Minute), at.Add(-24 * time.Hour), at.Add(-time.Minute),
	}
	for _, ts := range want {
		p.Time = ts
		if err = s.SaveOptionGamma(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	p.Time = at // Exclusive upper bound of the history query.
	if err = s.SaveOptionGamma(ctx, p); err != nil {
		t.Fatal(err)
	}
	// Exercise more than one deletion batch, ending immediately before the cutoff.
	for i := 0; i <= pruneBatchSize; i++ {
		p.Time = cutoff.Add(-time.Millisecond - time.Duration(i)*time.Minute)
		if err = s.SaveOptionGamma(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	checkHistory := func() {
		t.Helper()
		points, err := s.OptionGammaHistory(ctx, p.Symbol, cutoff, at)
		if err != nil || len(points) != len(want) {
			t.Fatalf("got %d points, want %d: %v", len(points), len(want), err)
		}
		for i, point := range points {
			if !point.Time.Equal(want[i]) {
				t.Fatalf("point %d at %s, want %s", i, point.Time, want[i])
			}
		}
	}
	checkHistory()
	report, err := s.CleanupOptionGamma(ctx, at)
	if err != nil || report.Expired != pruneBatchSize+1 {
		t.Fatalf("cleanup report=%+v err=%v", report, err)
	}
	checkHistory()
	start, err := s.OptionGammaAvailableFrom(ctx, cutoff.Add(-48*time.Hour))
	if err != nil || start == nil || !start.Equal(cutoff) {
		t.Fatal(start, err)
	}
}
