package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestHasQuantGlassLiquidation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	base := domain.LiquidationEvent{ID: "event", Exchange: "binance", Symbol: "ETHUSDT", PositionSide: "long", EventTime: at, ReceivedAt: at, Price: 1, Quantity: 200000, NotionalUSD: 200000, Coverage: "sampled"}
	for _, tc := range []struct {
		name   string
		change func(*domain.LiquidationEvent)
		want   bool
	}{
		{"exact threshold and end", func(*domain.LiquidationEvent) {}, true},
		{"inclusive start", func(e *domain.LiquidationEvent) { e.EventTime = at.Add(-10 * time.Minute) }, true},
		{"too old", func(e *domain.LiquidationEvent) { e.EventTime = at.Add(-10*time.Minute - time.Millisecond) }, false},
		{"future event", func(e *domain.LiquidationEvent) { e.EventTime = at.Add(time.Millisecond) }, false},
		{"late receipt", func(e *domain.LiquidationEvent) { e.ReceivedAt = at.Add(time.Millisecond) }, false},
		{"below threshold", func(e *domain.LiquidationEvent) { e.NotionalUSD = 199999.99 }, false},
		{"different side", func(e *domain.LiquidationEvent) { e.PositionSide = "short" }, false},
		{"different symbol", func(e *domain.LiquidationEvent) { e.Symbol = "SOLUSDT" }, false},
		{"different exchange", func(e *domain.LiquidationEvent) { e.Exchange = "okx" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.market().ExecContext(ctx, "DELETE FROM liquidations"); err != nil {
				t.Fatal(err)
			}
			event := base
			tc.change(&event)
			if err := s.InsertLiquidation(ctx, event); err != nil {
				t.Fatal(err)
			}
			got, err := s.HasQuantGlassLiquidation(ctx, "ETHUSDT", "long", at)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, want %v, error %v", got, tc.want, err)
			}
		})
	}
	if _, err := s.market().ExecContext(ctx, "DELETE FROM liquidations"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"small-a", "small-b"} {
		event := base
		event.ID, event.NotionalUSD = id, 150000
		if err := s.InsertLiquidation(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.HasQuantGlassLiquidation(ctx, "ETHUSDT", "long", at); err != nil || got {
		t.Fatalf("multiple small events must not be summed: got %v, error %v", got, err)
	}
	// Two sub-threshold events in the 30-minute window may sum to >500k.
	// They are deliberately older than the 10-minute individual window.
	for _, tc := range []struct {
		name    string
		amounts []float64
		offset  time.Duration
		want    bool
	}{
		{"exact total threshold", []float64{250000, 250000}, -20 * time.Minute, false},
		{"strictly above total", []float64{250000, 250001}, -20 * time.Minute, true},
		{"inclusive thirty minute start", []float64{250000, 250001}, -30 * time.Minute, true},
		{"outside rolling window", []float64{250000, 250001}, -30*time.Minute - time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.market().ExecContext(ctx, "DELETE FROM liquidations"); err != nil {
				t.Fatal(err)
			}
			for i, amt := range tc.amounts {
				event := base
				event.ID = []string{"roll-a", "roll-b"}[i]
				event.EventTime = at.Add(tc.offset)
				event.NotionalUSD = amt
				if err := s.InsertLiquidation(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
			got, err := s.HasQuantGlassLiquidation(ctx, "ETHUSDT", "long", at)
			if err != nil || got != tc.want {
				t.Fatalf("got %v want %v: %v", got, tc.want, err)
			}
		})
	}

}
