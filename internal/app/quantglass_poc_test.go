package app

import (
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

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
