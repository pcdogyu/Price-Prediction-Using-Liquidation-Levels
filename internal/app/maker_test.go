package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestMakerUnderlyingPrice(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "maker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st}
	const symbol = "BTCUSDT"
	sample := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	const spot = 49421.05
	flip := 49617.83
	if err := st.SaveGamma(ctx, domain.GammaView{Symbol: symbol, State: "ok", Time: sample, SpotPrice: spot, NetGEXUSD: -123, GammaFlip: &flip, FlipState: "ok"}); err != nil {
		t.Fatal(err)
	}
	chain, _, err := st.MakerSnapshot(ctx, symbol, sample)
	if err != nil {
		t.Fatal(err)
	}
	first := chain.ObservedAt.Truncate(time.Minute)
	end := sample.Add(17 * time.Minute)
	a, err := s.makerAsset(ctx, symbol, end, end.UnixMilli(), 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, bar := range a.Bars {
		want := bar.Start >= first.UnixMilli() && bar.Start+minuteMS <= sample.Add(15*time.Minute).UnixMilli()
		if want != (bar.Spot != nil) || want && (*bar.Spot != spot || bar.SpotTime != sample.UnixMilli()) {
			t.Fatalf("incorrect index price at %d: %+v", bar.Start, bar)
		}
		wantFlip := want && !sample.Before(optionSettlement(time.UnixMilli(bar.Start+minuteMS)))
		if wantFlip != (bar.Flip != nil) || wantFlip && *bar.Flip != flip {
			t.Fatalf("incorrect Flip at %d: %+v", bar.Start, bar)
		}
		if (bar.Net != nil) != (bar.Start == first.UnixMilli()) {
			t.Fatal("price carry-forward changed GEX coverage")
		}
	}
	// The first bar can use a recent sample just before the chart starts.
	a, err = s.makerAsset(ctx, symbol, end, end.UnixMilli(), 10, 5)
	if err != nil || len(a.Bars) != 2 || a.Bars[0].Spot == nil || *a.Bars[0].Spot != spot || a.Bars[1].Spot != nil {
		t.Fatalf("five-minute prices: %+v, %v", a.Bars, err)
	}
}

func TestMakerFlipDirection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "maker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Keep the cutoff after collection and away from settlement.
	at := time.Now().UTC().Truncate(24 * time.Hour).Add(33 * time.Hour)
	flip := 100.
	for i, tc := range []struct {
		name, state string
		above       int
		wantFlip    bool
	}{
		{"positive above", "ok", 1, true},
		{"negative above", "ok", -1, true},
		{"legacy snapshot", "ok", 0, true},
		{"incomplete coverage", "partial", 1, false},
	} {
		view := domain.GammaView{Symbol: "BTCUSDT", State: "ok", Time: at.Add(time.Duration(i) * time.Minute),
			SpotPrice: flip, GammaFlip: &flip, FlipState: tc.state, FlipAboveSign: tc.above}
		if err := st.SaveGamma(ctx, view); err != nil {
			t.Fatal(err)
		}
		cutoff := view.Time.Add(time.Minute)
		g, err := st.GammaSnapshotBefore(ctx, view.Symbol, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		a := makerSummary(g, domain.OptionChainSnapshot{}, store.MakerProfile{}, cutoff)
		if tc.wantFlip {
			if a.Flip == nil || *a.Flip != flip || a.FlipAboveSign != tc.above {
				t.Fatalf("%s: flip=%v sign=%d", tc.name, a.Flip, a.FlipAboveSign)
			}
		} else if a.Flip != nil || a.FlipAboveSign != 0 {
			t.Fatalf("%s: unexpected flip direction", tc.name)
		}
	}
}
