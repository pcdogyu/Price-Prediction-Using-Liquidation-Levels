package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

func TestQuantGlassDecisionUsesObservedTradeInputs(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true, NotionalUSD: 50, EntryConfirmationCount: 6}
	s, broker := newQuantGlassHedgeServer(t, settings)
	slot := time.Date(2026, 12, 28, 8, 10, 0, 0, time.UTC)
	at := slot.Add(2 * time.Second)
	s.Now = func() time.Time { return at }
	updated := slot.Add(-time.Minute)
	var profiles, totals, gammas int
	s.GammaProvider = func(context.Context, string) GammaSnapshot {
		gammas++
		return GammaSnapshot{State: "ok", Value: new(-.1), UpdatedAt: &updated}
	}
	s.QuantGlassProfileProvider = func(_ context.Context, symbol string) (domain.QuantGlassProfile, error) {
		profiles++
		if symbol != settings.Symbol {
			t.Fatal(symbol)
		}
		// The exchange mark is 101. This comparison must be used both by
		// the strategy and by the record, without a second provider read.
		return domain.QuantGlassProfile{State: "ok", VAL: new(102.), VAH: new(104.), POC: new(103.), DataThrough: slot}, nil
	}
	s.QuantGlassTotalsProvider = func(_ context.Context, symbol string, stamp time.Time) (domain.QuantGlassLiquidations, error) {
		totals++
		if symbol != settings.Symbol || !stamp.Equal(at) {
			t.Fatal(symbol, stamp)
		}
		return domain.QuantGlassLiquidations{At: stamp,
			Long:  domain.QuantGlassLiquidationSide{Events30m: 4, Total30mUSD: 500001, Largest10mUSD: 199999},
			Short: domain.QuantGlassLiquidationSide{Events30m: 1, Total30mUSD: 40, Largest10mUSD: 40}}, nil
	}
	d := s.ExecuteQuantGlassWithSnapshot(context.Background(), settings, 0, 0, slot)
	if d.Status != "submitted" || !d.Submitted || len(broker.requests) != 1 || d.Plan != "open" || d.Side != "short" || d.Quantity != broker.requests[0].Get("quantity") || d.RequiredEntry != 1 {
		t.Fatalf("%+v", d)
	}
	if profiles != 1 || totals != 1 || gammas != 1 || d.CheckedLiquidationSide != "long" || d.LiquidationMatched == nil || !*d.LiquidationMatched ||
		d.Liquidations.Long.Total30mUSD != 500001 || d.Liquidations.Short.Events30m != 1 || *d.Profile.POC != 103 || *d.MarkPrice != 101 ||
		d.GammaSign != -1 || !d.Gamma.UpdatedAt.Equal(updated) || d.ReferencePrice != nil || len(d.Positions) != 0 || d.Settings.EffectiveLongAddDeviationPct() != 1 {
		t.Fatalf("snapshot diverged from live inputs: %+v", d)
	}
	data, err := json.Marshal(d)
	if err != nil || strings.Contains(string(data), "api_id") || strings.Contains(string(data), "secret") {
		t.Fatal("unexpected decision serialization", err)
	}

	// Missing Gamma still records a full observation. The first decision's
	// cached inputs and trade gate must not leak into the next slot.
	s.GammaProvider = nil
	at = at.Add(10 * time.Minute)
	d = s.ExecuteQuantGlassWithSnapshot(context.Background(), settings, .29, 101, slot.Add(10*time.Minute))
	if d.Status != "skipped" || d.GammaSign != 0 || d.Gamma.Value != nil || d.Liquidations == nil || d.LiquidationMatched != nil || d.Profile.POC == nil ||
		profiles != 2 || totals != 2 || len(broker.requests) != 1 || d.ReferencePrice == nil || *d.ReferencePrice != 101 {
		t.Fatalf("missing skipped evaluation: %+v", d)
	}
}

func TestQuantGlassDecisionUnavailableInputsNeverBlockReverseClose(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true}
	s, broker := newQuantGlassHedgeServer(t, settings)
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"LONG","positionAmt":"0.2","entryPrice":"100"}]`
	s.GammaProvider = nil
	s.QuantGlassProfileProvider = func(context.Context, string) (domain.QuantGlassProfile, error) {
		return domain.QuantGlassProfile{}, errors.New("profile unavailable")
	}
	s.QuantGlassTotalsProvider = func(context.Context, string, time.Time) (domain.QuantGlassLiquidations, error) {
		return domain.QuantGlassLiquidations{}, errors.New("history unavailable")
	}
	d := s.ExecuteQuantGlassWithSnapshot(context.Background(), settings, -.25, 101, s.now())
	if !d.Submitted || d.Plan != "close" || d.Side != "long" || len(broker.requests) != 1 || d.Liquidations != nil || d.Profile.VAL != nil || d.Profile.POC != nil || len(d.Positions) != 1 || d.Positions[0].EntryPrice != "100" {
		t.Fatalf("close: %+v", d)
	}
}

func TestQuantGlassDecisionRetainsBothFailedAddAndCloseInputs(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true}
	s, broker := newQuantGlassHedgeServer(t, settings)
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"LONG","positionAmt":"0.2","entryPrice":"105"}]`
	s.GammaProvider = func(context.Context, string) GammaSnapshot {
		return GammaSnapshot{State: "ok", Value: new(-.2)}
	}
	calls := 0
	s.QuantGlassProfileProvider = func(_ context.Context, symbol string) (domain.QuantGlassProfile, error) {
		calls++
		if calls == 1 {
			// A mark of 101 is below VAL, which disallows a long add.
			return domain.QuantGlassProfile{State: "ok", VAL: new(102.), VAH: new(105.), POC: new(104.)}, nil
		}
		return domain.QuantGlassProfile{State: "ok", VAL: new(99.), VAH: new(105.), POC: new(100.)}, nil
	}
	s.QuantGlassTotalsProvider = func(_ context.Context, _ string, at time.Time) (domain.QuantGlassLiquidations, error) {
		if len(broker.requests) != 1 {
			t.Error("unused liquidation data read before protective close")
		}
		return domain.QuantGlassLiquidations{At: at}, nil
	}
	d := s.ExecuteQuantGlassWithSnapshot(t.Context(), settings, -.2, 101, s.now())
	if !d.Submitted || d.Plan != "close" || !d.ValueAreaChecked || !d.POCChecked || calls != 2 ||
		d.CloseProfile == nil || *d.CloseProfile.POC != 100 || *d.Profile.POC != 104 || *d.Profile.VAL != 102 {
		t.Fatalf("mismatched add/close inputs: %+v", d)
	}
}
