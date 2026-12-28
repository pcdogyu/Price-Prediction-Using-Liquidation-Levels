package app

import (
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestQuantGlassProfileSharesSameBoundsAndPOC(t *testing.T) {
	at := time.Date(2026, 12, 28, 8, 10, 0, 0, time.UTC)
	profile := domain.VolumeProfile{Source: domain.DataSourceBinanceUSDM, State: "ok", SessionStart: at.Add(-time.Hour), SessionEnd: at.Add(time.Hour),
		DataThrough: at.Add(-30 * time.Second), VAL: new(1500.), VAH: new(1530.),
		Bins: []domain.VolumeProfileBin{{PriceLow: 1501, PriceHigh: 1504, VolumeRank: 2, VolumeUSD: 1}, {PriceLow: 1510, PriceHigh: 1512, VolumeRank: 1, VolumeUSD: 400}}}
	v := quantGlassProfileAt(profile, at)
	if v.State != "ok" || *v.VAL != 1500 || *v.VAH != 1530 || *v.POC != 1511 || !v.DataThrough.Equal(profile.DataThrough) {
		t.Fatal(v)
	}
	stale := quantGlassProfileAt(profile, at.Add(time.Millisecond))
	if stale.State != "stale" || stale.VAL != nil || stale.VAH != nil || stale.POC != nil || !stale.DataThrough.Equal(profile.DataThrough) {
		t.Fatal(stale)
	}
}
