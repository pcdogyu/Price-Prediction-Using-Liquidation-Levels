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

func TestQuantGlassLiquidationsDecisionSnapshot(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := OpenWithMarketDatabase(filepath.Join(dir, "main.db"), filepath.Join(dir, "market.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 12, 28, 16, 10, 1, 868000000, time.FixedZone("CST", 8*60*60))
	for _, tc := range []struct {
		id, exchange, symbol, side string
		offset, received           time.Duration
		amount                     float64
	}{
		{"start-30", "binance", "ETHUSDT", "long", -30 * time.Minute, 0, 145000},
		{"start-10", "binance", "ETHUSDT", "long", -10 * time.Minute, 0, 200000},
		{"now", "binance", "ETHUSDT", "long", 0, 0, 50000},
		{"before-10", "binance", "ETHUSDT", "short", -10*time.Minute - time.Millisecond, 0, 300001},
		{"recent", "binance", "ETHUSDT", "short", -time.Minute, 0, 199999},
		{"late", "binance", "ETHUSDT", "short", -2 * time.Minute, time.Millisecond, 1},
		{"expired", "binance", "ETHUSDT", "long", -30*time.Minute - time.Millisecond, 0, 900000},
		{"future", "binance", "ETHUSDT", "short", time.Second, 0, 900000},
		{"other-symbol", "binance", "BTCUSDT", "short", 0, 0, 900000},
		{"other-exchange", "okx", "ETHUSDT", "long", 0, 0, 900000},
		{"unknown-side", "binance", "ETHUSDT", "both", 0, 0, 900000},
	} {
		event := domain.LiquidationEvent{
			ID: tc.id, Exchange: tc.exchange, Symbol: tc.symbol, PositionSide: tc.side,
			EventTime: at.Add(tc.offset), ReceivedAt: at.Add(tc.received), Price: 1,
			Quantity: tc.amount, NotionalUSD: tc.amount, Coverage: "sampled",
		}
		if err := s.InsertLiquidation(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	check := func(symbol string, when time.Time, long, short domain.QuantGlassLiquidationSide, wantLong, wantShort bool) {
		t.Helper()
		got, err := s.QuantGlassLiquidations(ctx, symbol, when)
		if err != nil || got.At != when.UTC() || got.Long != long || got.Short != short {
			t.Fatalf("%s at %s: %+v, err=%v", symbol, when, got, err)
		}
		for side, want := range map[string]bool{"long": wantLong, "short": wantShort, "both": false} {
			matched, err := s.HasQuantGlassLiquidation(ctx, symbol, side, when)
			if err != nil || matched != want || got.Matches(side) != want {
				t.Fatalf("%s %s at %s: gate=%v snapshot=%v want=%v err=%v", symbol, side, when, matched, got.Matches(side), want, err)
			}
		}
	}
	type side = domain.QuantGlassLiquidationSide
	check("ETHUSDT", at,
		side{Events30m: 3, Total30mUSD: 395000, Largest10mUSD: 200000},
		side{Events30m: 2, Total30mUSD: 500000, Largest10mUSD: 199999}, true, false)
	// The long events on the two left edges roll out of their respective
	// windows, while the delayed short receipt lifts the sum above 500k.
	check("ETHUSDT", at.Add(time.Millisecond),
		side{Events30m: 2, Total30mUSD: 250000, Largest10mUSD: 50000},
		side{Events30m: 3, Total30mUSD: 500001, Largest10mUSD: 199999}, false, true)
	check("BTCUSDT", at, side{}, side{Events30m: 1, Total30mUSD: 900000, Largest10mUSD: 900000}, false, true)
	check("SOLUSDT", at, side{}, side{}, false, false)
}
