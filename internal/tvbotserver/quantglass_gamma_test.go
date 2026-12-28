package server

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

func TestQuantGlassGammaOrders(t *testing.T) {
	const (
		flat  = "[]"
		long  = `[{"symbol":"ETHUSDT","positionSide":"LONG","positionAmt":"0.2","entryPrice":"105"}]`
		short = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100"}]`
	)
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true}
	srv, broker := newQuantGlassHedgeServer(t, settings)
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	negative := GammaSnapshot{State: "ok", Value: new(-0.1)}
	partial := GammaSnapshot{State: "partial", Value: new(-0.2)}
	positive := GammaSnapshot{State: "ok", Value: new(0.1)}
	// The simulated exchange mark is 101. Only the specified side has
	// qualifying liquidations. An empty expected side means no lookup.
	for _, tc := range []struct {
		name, position string
		gamma          GammaSnapshot
		val, vah       float64
		hit, lookup    string
		coinGlass      string
		order, leg     string
	}{
		{"below VAL without map", flat, negative, 102, 103, "long", "long", "", "SELL", "SHORT"},
		{"above VAH against map", flat, partial, 99, 100, "short", "short", "down", "BUY", "LONG"},
		{"below VAL wrong liquidation", flat, negative, 102, 103, "short", "long", "down", "", ""},
		{"above VAH wrong liquidation", flat, negative, 99, 100, "long", "short", "up", "", ""},
		{"at VAL", flat, negative, 101, 102, "long", "", "up", "", ""},
		{"at VAH", flat, negative, 100, 101, "short", "", "down", "", ""},
		{"inside", flat, negative, 100, 102, "short", "", "down", "", ""},
		{"unavailable value area", flat, negative, 0, 0, "long", "", "up", "", ""},
		{"invalid value area", flat, negative, 103, 102, "long", "", "up", "", ""},
		{"range retains same-side", flat, positive, 102, 103, "long", "long", "up", "BUY", "LONG"},
		{"range requires map", flat, positive, 102, 103, "long", "", "", "", ""},
		{"add short at deviation before close", short, negative, 102, 103, "long", "long", "up", "SELL", "SHORT"},
		{"add long", long, negative, 99, 100, "short", "short", "", "BUY", "LONG"},
		{"add requires deviation", `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100.5"}]`, negative, 102, 103, "long", "", "", "", ""},
		{"no add inside", long, negative, 100, 102, "long", "", "", "", ""},
		{"no opposing add or reversal", long, negative, 102, 103, "long", "", "", "", ""},
		{"opposing add falls back to close", short, negative, 99, 100, "short", "", "up", "BUY", "SHORT"},
		{"missing area allows close", long, negative, 0, 0, "long", "", "down", "SELL", "LONG"},
		{"missing liquidation allows close", short, negative, 102, 103, "short", "long", "up", "BUY", "SHORT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = now.Add(10 * time.Minute)
			broker.snapshot = tc.position
			srv.GammaProvider = func(_ context.Context, symbol string) GammaSnapshot {
				if symbol != settings.Symbol {
					t.Fatalf("wrong Gamma symbol %s", symbol)
				}
				return tc.gamma
			}
			srv.QuantGlassValueAreaProvider = func(_ context.Context, symbol string) (float64, float64, bool, error) {
				if symbol != settings.Symbol || tc.gamma == positive {
					t.Fatalf("unexpected value area lookup for %s", symbol)
				}
				return tc.val, tc.vah, tc.val != 0, nil
			}
			var lookup string
			srv.QuantGlassLiquidationProvider = func(_ context.Context, symbol, side string, at time.Time) (bool, error) {
				if symbol != settings.Symbol || !at.Equal(now) || lookup != "" {
					t.Fatal("incorrect or duplicate liquidation query")
				}
				lookup = side
				return side == tc.hit, nil
			}
			before := len(broker.requests)
			ref := 101.0
			if tc.coinGlass == "" {
				ref = 0
			}
			status, reason := srv.ExecuteQuantGlass(t.Context(), settings, testQuantGlassImbalance(tc.coinGlass), ref, now)
			if lookup != tc.lookup {
				t.Fatalf("queried %q liquidation, want %q", lookup, tc.lookup)
			}
			if tc.order == "" {
				if status != "skipped" || len(broker.requests) != before {
					t.Fatalf("expected no order, got %s: %s", status, reason)
				}
				return
			}
			if status != "submitted" || len(broker.requests) != before+1 {
				t.Fatalf("expected one order, got %s: %s", status, reason)
			}
			order := broker.requests[before]
			if order.Get("type") != "MARKET" || order.Get("side") != tc.order || order.Get("positionSide") != tc.leg {
				t.Fatalf("unexpected order %s %s", order.Get("side"), order.Get("positionSide"))
			}
		})
	}
}

func TestQuantGlassNoGammaOnlyAllowsClose(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true}
	srv, broker := newQuantGlassHedgeServer(t, settings)
	now := srv.now()
	srv.Now = func() time.Time { return now }
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) {
		t.Fatal("entry checked without valid Gamma")
		return true, nil
	}
	for _, gamma := range []GammaSnapshot{
		{}, {State: "ok"}, {State: "ok", Value: new(0.0)}, {State: "stale", Value: new(-0.2)},
		{State: "unavailable", Value: new(0.1)}, {State: "ok", Value: new(math.NaN())}, {State: "ok", Value: new(math.Inf(-1))},
	} {
		if gamma.State != "" {
			srv.GammaProvider = func(context.Context, string) GammaSnapshot { return gamma }
		}
		before := len(broker.requests)
		for _, position := range []string{"[]", `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100"}]`} {
			broker.snapshot = position
			now = now.Add(10 * time.Minute)
			status, reason := srv.ExecuteQuantGlass(t.Context(), settings, -.25, 101, now)
			if status != "skipped" || !strings.Contains(reason, "Gamma") || len(broker.requests) != before {
				t.Fatalf("expected paused entry, got %s: %s", status, reason)
			}
		}
		now = now.Add(10 * time.Minute)
		status, reason := srv.ExecuteQuantGlass(t.Context(), settings, .25, 101, now)
		if status != "submitted" || len(broker.requests) != before+1 || broker.requests[before].Get("positionSide") != "SHORT" || broker.requests[before].Get("side") != "BUY" {
			t.Fatalf("expected short close, got %s: %s", status, reason)
		}
	}
}

func TestQuantGlassTrendConfirmationIsolation(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, EntryConfirmationCount: 2}
	srv, broker := newQuantGlassHedgeServer(t, settings)
	now := srv.now()
	srv.Now = func() time.Time { return now }
	srv.GammaProvider = testQuantGlassPositiveGamma
	matched := true
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return matched, nil }
	check := func(want, detail string) {
		t.Helper()
		now = now.Add(10 * time.Minute)
		status, reason := srv.ExecuteQuantGlass(t.Context(), settings, -.25, 101, now)
		if status != want || !strings.Contains(reason, detail) {
			t.Fatalf("got %s: %s, want %s containing %q", status, reason, want, detail)
		}
	}
	check("skipped", "1/2")
	srv.GammaProvider = func(context.Context, string) GammaSnapshot { return GammaSnapshot{State: "ok", Value: new(-0.2)} }
	var areaErr error
	srv.QuantGlassValueAreaProvider = func(context.Context, string) (float64, float64, bool, error) {
		return 102, 103, true, areaErr
	}
	check("skipped", "1/2") // range and trend cannot share a vote
	matched = false
	check("skipped", "long liquidation")
	matched = true
	check("skipped", "1/2")
	areaErr = errors.New("offline")
	check("failed", "VAL/VAH")
	areaErr = nil
	check("skipped", "1/2")
	check("submitted", "open short")
	if len(broker.requests) != 1 {
		t.Fatalf("got %d orders", len(broker.requests))
	}
}

func TestQuantGlassTrendRechecksPositionBeforeEntryOrFallbackClose(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true, CloseCooldownMinutes: new(0)}
	srv, broker := newQuantGlassHedgeServer(t, settings)
	srv.GammaProvider = func(context.Context, string) GammaSnapshot { return GammaSnapshot{State: "ok", Value: new(-0.2)} }
	srv.QuantGlassValueAreaProvider = func(context.Context, string) (float64, float64, bool, error) {
		return 102, 103, true, nil
	}
	const short = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100"}]`
	for i, initial := range []string{"[]", short} {
		broker.snapshot = initial
		srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) {
			if initial == "[]" {
				broker.snapshot = short // first entry would now be an add
				return true, nil
			}
			broker.snapshot = "[]" // no position left for the CoinGlass close
			return false, nil
		}
		status, reason := srv.ExecuteQuantGlass(t.Context(), settings, .25, 101, srv.now().Add(time.Duration(i)*10*time.Minute))
		if status != "skipped" || !strings.Contains(reason, "position changed") || len(broker.requests) != 0 {
			t.Fatalf("expected position recheck to stop order, got %s: %s", status, reason)
		}
	}
}
