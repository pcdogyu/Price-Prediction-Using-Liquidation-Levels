package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestOptionHistoryMatchesLiveWithoutPageOrNewSamples(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(config.Config{}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Date(2025, 10, 15, 13, 0, 50, 0, time.UTC)
	minute := now.Truncate(time.Minute)
	const symbol = "BTCUSDT"
	wall, flip, iv, mark, deribit := 99., 105., .55, 101., -.3
	g := domain.GammaView{Symbol: symbol, State: "ok", SpotPrice: mark, NetGEXUSD: -200, GammaWall: &wall, GammaFlip: &flip,
		FlipState: "ok", ATMIV24h: &iv, Expiries: []domain.GammaExpiry{{Expiry: "2025-10-16", Contracts: 17, NetGEXUSD: -10}, {Expiry: "2025-10-17", Contracts: 22, NetGEXUSD: -190}}}
	for _, ago := range []time.Duration{7 * time.Minute, 2 * time.Minute} {
		g.Time = now.Add(-ago)
		if err = st.SaveGamma(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	s.dashboard.metrics[symbol] = domain.MarketMetric{Symbol: symbol, Time: minute, MarkPrice: &mark}
	s.dashboard.deribit[symbol] = domain.OptionGammaPoint{Symbol: symbol, Time: minute, SourceTo: minute, State: "ok", Gamma: &deribit}
	bars := optionTestBars()
	bars[10].High, bars[10].Close, bars[10].VolumeUSD = 102, 101, 200
	bars[11].Open, bars[11].Low, bars[11].High, bars[11].Close = 100.2, 99.9, 101, 100.5
	var candles []domain.Candle
	for k, b := range bars {
		for j := 0; j < 15; j++ {
			at := minute.Add(-optionWindow + time.Duration(15*k+j)*time.Minute)
			candles = append(candles, domain.Candle{Symbol: symbol, Exchange: "binance", Time: at, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, VolumeUSD: b.VolumeUSD})
		}
	}
	if err = st.UpsertCandles(ctx, candles); err != nil {
		t.Fatal(err)
	}
	s.recordOptionDecisions(ctx, now)
	live, err := s.currentOptionSeries(ctx, symbol, now)
	if err != nil || live.Insights.Plan.Action() != "long" {
		t.Fatal(err, live.Insights)
	}
	s.dashboard.deribitAttempts[symbol] = optionGammaAttempt{at: now.Add(time.Second), error: "failed"}
	s.recordOptionDecisions(ctx, now.Add(2*time.Second))
	s.recordOptionDecisions(ctx, now.Add(time.Minute))
	got, err := s.OptionHistory(ctx, symbol, minute, minute.Add(2*time.Minute))
	if err != nil || len(got) != 2 {
		t.Fatal(err, len(got))
	}
	first := got[0]
	if first.Action != "long" || !reflect.DeepEqual(first.Insights, *live.Insights) || first.Parameters.Lookback != 8 ||
		first.PreviousMinute == nil || !first.PreviousMinute.Time.Equal(minute.Add(-time.Minute)) || first.PreviousMinute.Close != 100.5 ||
		first.Chain == nil || !reflect.DeepEqual(first.Chain.Expiries, g.Expiries) || first.Chain.ATMIV24h == nil || *first.Chain.ATMIV24h != iv ||
		first.Chain.GammaWall == nil || *first.Chain.GammaWall != wall || !first.Chain.Time.Equal(g.Time) || first.Action != first.Insights.Plan.Action() {
		t.Fatalf("incorrect first sample %+v", first)
	}
	if got[1].Action != "wait" || !got[1].AttemptFailed || got[1].DeribitState != "partial" || got[1].Insights.Plan.State != "deribit" || got[1].PreviousMinute != nil {
		t.Fatalf("failure not represented %+v", got[1])
	}
	other, err := s.OptionHistory(ctx, "ETHUSDT", minute, minute.Add(time.Minute))
	if err != nil || len(other) != 1 || other[0].Action != "wait" || other[0].Insights.Plan.State != "incomplete" || other[0].Chain != nil || other[0].Deribit != nil {
		t.Fatal("missing inputs must produce a separate wait", err, other)
	}
	if !s.Health()["option_history_ETHUSDT"].Connected || !s.Health()["option_history_BTCUSDT"].Connected {
		t.Fatal("missing recorder health")
	}
	p := live.Insights.Plan
	p.Price.Direction = "down"
	if p.Action() != "short" {
		t.Fatal("confirmed down breakout")
	}
	p.Price.VolumeOK = false
	if p.Action() != "wait" {
		t.Fatal("unconfirmed volume")
	}
}
