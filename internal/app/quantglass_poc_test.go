package app

import (
	"math"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestQuantGlassValueAreaFromProfile(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	base := domain.VolumeProfile{
		Source: domain.DataSourceBinanceUSDM, State: "ok",
		SessionStart: now.Add(-time.Hour), SessionEnd: now.Add(time.Hour), DataThrough: now,
		VAL: new(99.0), VAH: new(101.0),
	}
	for _, tc := range []struct {
		name   string
		change func(*domain.VolumeProfile)
		want   bool
	}{
		{"fresh", func(*domain.VolumeProfile) {}, true},
		{"age limit", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(-30 * time.Second) }, true},
		{"clock skew limit", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(5 * time.Second) }, true},
		{"stale", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(-31 * time.Second) }, false},
		{"future", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(6 * time.Second) }, false},
		{"incomplete", func(p *domain.VolumeProfile) { p.State = "backfilling" }, false},
		{"other exchange", func(p *domain.VolumeProfile) { p.Source = "other" }, false},
		{"ended session", func(p *domain.VolumeProfile) { p.SessionEnd = now }, false},
		{"previous session data", func(p *domain.VolumeProfile) {
			p.SessionStart, p.DataThrough = now, now.Add(-time.Second)
		}, false},
		{"missing VAL", func(p *domain.VolumeProfile) { p.VAL = nil }, false},
		{"missing VAH", func(p *domain.VolumeProfile) { p.VAH = nil }, false},
		{"nonpositive", func(p *domain.VolumeProfile) { p.VAL = new(0.0) }, false},
		{"reversed", func(p *domain.VolumeProfile) { p.VAL, p.VAH = p.VAH, p.VAL }, false},
		{"empty range", func(p *domain.VolumeProfile) { p.VAL = p.VAH }, false},
		{"NaN", func(p *domain.VolumeProfile) { p.VAL = new(math.NaN()) }, false},
		{"infinite", func(p *domain.VolumeProfile) { p.VAH = new(math.Inf(1)) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			val, vah, ok := quantGlassValueAreaFromProfile(p, now)
			if ok != tc.want || ok && (val != 99 || vah != 101) || !ok && (val != 0 || vah != 0) {
				t.Fatalf("VAL=%v VAH=%v available=%v", val, vah, ok)
			}
		})
	}
}

func TestQuantGlassValueAreaPropagatesProfileError(t *testing.T) {
	s := &Service{}
	if val, vah, ok, err := s.QuantGlassValueArea(t.Context(), "ETHUSDT"); err == nil || ok || val != 0 || vah != 0 {
		t.Fatalf("missing store: VAL=%v VAH=%v available=%v err=%v", val, vah, ok, err)
	}
}

func TestQuantGlassPOCFromProfile(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	base := domain.VolumeProfile{Source: domain.DataSourceBinanceUSDM, State: "ok", SessionStart: now.Add(-time.Hour), SessionEnd: now.Add(time.Hour), DataThrough: now, Bins: []domain.VolumeProfileBin{{PriceLow: 99, PriceHigh: 101, VolumeUSD: 10, VolumeRank: 1}}}
	for _, tc := range []struct {
		name   string
		change func(*domain.VolumeProfile)
		want   bool
	}{
		{"fresh", func(*domain.VolumeProfile) {}, true},
		{"stale", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(-31 * time.Second) }, false},
		{"future", func(p *domain.VolumeProfile) { p.DataThrough = now.Add(6 * time.Second) }, false},
		{"unavailable", func(p *domain.VolumeProfile) { p.State = "backfilling" }, false},
		{"other exchange", func(p *domain.VolumeProfile) { p.Source = "other" }, false},
		{"ended session", func(p *domain.VolumeProfile) { p.SessionEnd = now }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			price, ok, err := quantGlassPOCFromProfile(p, now)
			if err != nil || ok != tc.want || ok && price != 100 {
				t.Fatalf("price=%v available=%v err=%v", price, ok, err)
			}
		})
	}
}
