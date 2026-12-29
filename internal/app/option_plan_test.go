package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/market"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func optionTestBars() []domain.MarketCandle {
	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	bars := make([]domain.MarketCandle, optionLookback+1+optionRetestBars)
	for j := range bars {
		bars[j] = domain.MarketCandle{Time: start.Add(time.Duration(j) * market.Interval15m), Open: 99, High: 100, Low: 98, Close: 99, VolumeUSD: 100}
	}
	return bars
}

func TestOptionPriceConfirmation(t *testing.T) {
	for _, up := range []bool{true, false} {
		bars := optionTestBars()
		b, r := &bars[8], &bars[9]
		b.VolumeUSD = 150
		b.High, b.Close = 102, 101
		r.Open, r.High, r.Low, r.Close = 100.2, 101, 99.9, 100.5
		level, dir := 100., "up"
		if !up {
			b.Low, b.Close = 96, 97
			r.Open, r.High, r.Low, r.Close = 97.8, 98.1, 97, 97.5
			level, dir = 98, "down"
		}
		check := func(n int, want string) {
			t.Helper()
			p := optionBreakout(bars[:n])
			if p.State != want || p.Level != level || p.Direction != dir || p.RetestAt.IsZero() != (want != "held") {
				t.Fatalf("want %s %s, got %+v", dir, want, p)
			}
		}
		check(9, "retest")
		check(10, "held")
		check(11, "failed")
		b.VolumeUSD = 149.99
		check(10, "weak")
		b.VolumeUSD = 150
		r.Open, r.Close = r.Close, r.Open
		check(10, "retest")
		r.Open, r.Close = r.Close, r.Open
		if up {
			r.Low = 100.19
		} else {
			r.High = 97.8
		}
		check(10, "retest")
		for j := 10; j < 12; j++ {
			bars[j].Open, bars[j].High, bars[j].Low, bars[j].Close = r.Open, r.High, r.Low, r.Close
		}
		check(12, "timeout")
		if up {
			bars[11].Low = 100
		} else {
			bars[11].High = 98
		}
		check(12, "held")
	}
	bars := optionTestBars()
	bars[11].High, bars[11].Close, bars[11].VolumeUSD = 102, 100, 200
	if p := optionBreakout(bars); p.State != "range" || !p.VolumeOK {
		t.Fatal("wick/equal close", p)
	}
	bars[8].Close, bars[8].High, bars[8].VolumeUSD = 101, 102, 180
	bars[9].Open, bars[9].Low, bars[9].High, bars[9].Close = 101, 100.5, 104, 103
	bars[10].Open, bars[10].Low, bars[10].High, bars[10].Close = 100.2, 100, 103, 102
	if p := optionBreakout(bars[:11]); p.Level != 100 || p.State != "held" || p.VolumeRatio != 1.8 {
		t.Fatal("moving reference", p)
	}
}

func TestOptionPlanFilters(t *testing.T) {
	now := time.Date(2026, 12, 29, 13, 1, 0, 0, time.UTC)
	mark, net, flip, wall, iv, gamma := 101., -30., 105., 99., .5, -.2
	i := domain.OptionInsights{State: "ok", Mark: &mark, MarkTime: now, Net: &net, Flip: &flip, Wall: &wall, IV: &iv, Projected: &net, Confirmed: true,
		Settlement: now.Add(-5 * time.Hour), NextExpiry: now.Add(19 * time.Hour)}
	p := domain.OptionPriceSetup{State: "held", Direction: "up", Level: 100, Close: 101, VolumeOK: true, ClosedAt: now.Add(-time.Minute), BreakAt: now.Add(-16 * time.Minute), ExpiresAt: now.Add(44 * time.Minute)}
	point := domain.OptionGammaPoint{State: "ok", Time: now, Gamma: &gamma}
	check := func(want string) {
		t.Helper()
		got := evaluateOptionPlan(now, &i, "ok", &point, p)
		if got.State != want {
			t.Fatalf("want %s, got %+v", want, got)
		}
	}
	check("confirmed")
	gamma = .2
	check("deribit")
	gamma = 0
	check("deribit")
	gamma = -.2
	point.State = "partial"
	check("deribit")
	point.State = "ok"
	point.SourceTo = now.Add(-5 * time.Minute)
	check("deribit")
	point.SourceTo = now
	point.Time = now.Add(time.Minute)
	check("deribit")
	point.Time = now
	if evaluateOptionPlan(now, &i, "partial", &point, p).State != "deribit" {
		t.Fatal("reused last success")
	}
	wall = 103
	check("barrier")
	wall = 99
	net, gamma = 20, .2
	check("barrier")
	flip = 95
	check("confirmed")
	p.Direction, p.Level = "down", 102
	check("barrier")
	flip, wall = 105, 104
	check("confirmed")
	mark = 102
	check("reversed")
	mark = 101
	i.MarkTime = now.Add(-2 * time.Minute)
	check("mark")
	i.MarkTime = now
	p.ExpiresAt = now
	check("expired")
	p.ExpiresAt = now.Add(time.Minute)
	p.State = "weak"
	check("weak")
	p.State = "held"
	i.Confirmed = false
	check("gex")
	flip = 101
	check("near_flip")
	i.NextExpiry = now.Add(30 * time.Minute)
	check("delivery")
	i.Mark = nil
	check("incomplete")
}

func TestOptionClosedMinutesAndRepair(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "options.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := New(config.Config{}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.marketSyncStarted = true
	end := time.Date(2026, 12, 29, 13, 0, 0, 0, time.UTC)
	var rows []domain.Candle
	for at := end.Add(-optionWindow); !at.After(end); at = at.Add(time.Minute) {
		c := domain.Candle{Symbol: "BTCUSDT", Exchange: "binance", Time: at, Open: 99, Close: 99, High: 100, Low: 98, VolumeUSD: 100}
		if at.Equal(end) {
			c.High, c.Close, c.VolumeUSD = 110, 109, 999999
		}
		rows = append(rows, c)
	}
	if err = st.UpsertCandles(ctx, rows[1:]); err != nil {
		t.Fatal(err)
	}
	run := func() domain.OptionPriceSetup { return s.optionPriceSetup(ctx, "BTCUSDT", end.Add(14*time.Minute)) }
	if run().State != "incomplete" || run().State != "incomplete" || len(s.marketSyncQueue) != 1 {
		t.Fatal("gap or repair queue")
	}
	if err = st.UpsertCandles(ctx, rows[:1]); err != nil {
		t.Fatal(err)
	}
	if p := run(); p.State != "range" || p.Close != 99 || !p.ClosedAt.Equal(end) || p.VolumeRatio != 1 {
		t.Fatal("unclosed bar leaked", p)
	}
	rows[2].VolumeUSD = 0
	if closedOptionBars(rows[:len(rows)-1], end) != nil {
		t.Fatal("zero volume")
	}
	rows[2] = rows[1]
	if closedOptionBars(rows[:len(rows)-1], end) != nil {
		t.Fatal("duplicate minute")
	}
}
