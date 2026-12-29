package app

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestGammaPaperCrossingAndPnL(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	b := paperBook{symbol: "ETHUSDT", source: domain.DeribitGammaSource}
	calls := 0
	fill := func(_ context.Context, o domain.GammaPaperOrder) (domain.GammaPaperOrder, error) {
		o.Price = []float64{100, 110, 115}[calls]
		calls++
		return o, nil
	}
	for j, v := range []float64{-.3, 0, -.2, 0, .1, .3, 0, -.1, .4} {
		at := now.Add(time.Duration(j) * time.Minute)
		p := domain.GammaObservation{Time: at, Available: at.Add(16 * time.Second), Value: v}
		if j == 4 {
			if ok, err := b.accept(context.Background(), p, at.Add(59*time.Second), fill); err != nil || ok || calls != 0 {
				t.Fatal("premature execution")
			}
		}
		for k := 0; k < 2; k++ {
			if ok, err := b.accept(context.Background(), p, at.Add(time.Minute), fill); err != nil || !ok {
				t.Fatal(err)
			}
		}
	}
	r := b.result(now)
	if r.Orders != 3 || r.Closed != 2 || r.Wins != 1 || *r.WinPct != 50 || r.Open.Side != "long" ||
		r.Trades[0].Entry.Side != "long" || !r.Trades[0].Entry.Filled.Equal(now.Add(5*time.Minute)) || r.Trades[1].Entry.Side != "short" {
		t.Fatal(r)
	}
	a, c := .1-.0007*2.1, -5./110-.0007*(1+115./110)
	if math.Abs(*r.NetPct-100*((1+a)*(1+c)-1)) > 1e-9 || math.Abs(*r.DrawdownPct+100*c) > 1e-9 {
		t.Fatal("fees, reversal or compounding", r)
	}
	// The lookback cannot manufacture an entry from a pre-window sign.
	if r = b.result(now.Add(4 * time.Minute)); r.Closed != 1 || r.Wins != 0 {
		t.Fatal(r)
	}
}

func TestGammaPaperGapsAndUnavailablePrices(t *testing.T) {
	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	b := paperBook{symbol: "BTCUSDT", source: domain.DeribitGammaSource}
	for j, v := range []struct {
		offset   int
		value    float64
		combined bool
	}{
		{0, -.1, false}, {30, .1, false}, {31, -.1, true}, {32, .1, true}, {44, -.1, true}, {45, .1, true},
	} {
		at := start.Add(time.Duration(v.offset) * time.Minute)
		p := domain.GammaObservation{Time: at, Available: at, Value: v.value, Estimated: true, CombinedBTC: v.combined}
		ok, err := b.accept(context.Background(), p, start.Add(time.Hour), func(_ context.Context, o domain.GammaPaperOrder) (domain.GammaPaperOrder, error) {
			if j == 5 {
				return o, sql.ErrNoRows
			}
			o.Price = 100
			return o, nil
		})
		if !ok || err != nil {
			t.Fatal(err)
		}
	}
	r := b.result(start)
	if r.Orders != 2 || r.Interrupted != 2 || r.MissingPrice != 1 || r.Closed != 0 || r.Open != nil || r.WinPct != nil || r.NetPct != nil {
		t.Fatal(r)
	}
}

func TestGammaPaperReplayDatabaseAndRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.OpenWithMarketAndAlertsAndOptionsDatabase(filepath.Join(dir, "main.db"), filepath.Join(dir, "market.db"), "", filepath.Join(dir, "options.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	start := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	sym := "ETHUSDT"
	for j, v := range []float64{.2, -.2, .2} {
		at := start.Add(time.Duration(j) * time.Minute)
		p := domain.OptionGammaPoint{Time: at, Source: "deribit", Symbol: sym, State: "ok", Contracts: 80, Gamma: &v, ObservedAt: at.Add(12 * time.Second)}
		if err = st.SaveOptionGamma(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	c := domain.Candle{Symbol: sym, Exchange: "binance", Time: start.Add(2 * time.Minute), Open: 100}
	if err = st.UpsertCandles(ctx, []domain.Candle{c}); err != nil {
		t.Fatal(err)
	}
	m := start.Add(4 * time.Minute)
	d := domain.OptionDecision{Symbol: sym, Minute: m, AsOf: m, EvaluatedAt: m, Action: "wait", Insights: domain.OptionInsights{Plan: domain.OptionPlan{State: "incomplete"}}, PreviousMinute: &domain.MarketCandle{Time: m.Add(-time.Minute), Open: 90}}
	if err = st.SaveOptionDecision(ctx, d); err != nil {
		t.Fatal(err)
	}
	run := func() domain.GammaPaperResult {
		b := paperBook{symbol: sym, source: domain.DeribitGammaSource}
		for _, to := range []time.Time{start.Add(80 * time.Second), m, m.Add(time.Minute)} {
			if err = b.update(ctx, st, start, to); err != nil {
				t.Fatal(err)
			}
		}
		return b.result(start)
	}
	r := run()
	if r.Closed != 1 || r.Wins != 1 || r.Trades[0].Entry.Price != 100 || r.Trades[0].ExitPrice != 90 || r.Trades[0].Entry.Estimated {
		t.Fatal(r)
	}
	c.Open = 200
	if err = st.UpsertCandles(ctx, []domain.Candle{c}); err != nil {
		t.Fatal(err)
	}
	if after := run(); !reflect.DeepEqual(r, after) {
		t.Fatal("restart repriced historical fill", after)
	}
	g := domain.GammaView{Symbol: sym, Time: start, State: "ok", NetGEXUSD: 55}
	if err = st.SaveGamma(ctx, g); err != nil {
		t.Fatal(err)
	}
	samples, err := st.GammaObservations(ctx, sym, domain.BinanceGEXSource, start, m)
	if err != nil || len(samples) != 1 || samples[0].Value != 55 || samples[0].Estimated || !samples[0].Available.After(start) {
		t.Fatal(samples, err)
	}
}
