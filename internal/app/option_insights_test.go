package app

import (
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestOptionInsightsSettlement(t *testing.T) {
	cut := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	now := cut.Add(30 * time.Minute)
	mark, flip, wall := 1585., 1560., 1600.
	m := domain.MarketMetric{Time: now, MarkPrice: &mark}
	g := domain.GammaView{Time: now, SpotPrice: mark, State: "ok", FlipState: "ok", GammaFlip: &flip, GammaWall: &wall, NetGEXUSD: 90,
		Expiries: []domain.GammaExpiry{{Expiry: "2026-12-31", NetGEXUSD: -10}, {Expiry: "2026-12-30", NetGEXUSD: 100}}}
	var history []domain.GammaFlipSnapshot
	for j, offset := range []int{-17, -5, 2, 8, 25, 30} {
		p := domain.GammaFlipSnapshotFromView(g)
		p.Time = cut.Add(time.Duration(offset) * time.Minute)
		p.GammaValue = float64(j - 2)
		history = append(history, p)
	}
	out := buildOptionInsights(now, m, g, history)
	if !out.Confirmed || out.Before.Net != -1 || out.After.Net != 0 || out.Crossing.Net != 1 ||
		*out.Projected != -10 || !out.NextExpiry.Equal(cut.Add(24*time.Hour)) {
		t.Fatalf("bad settlement or confirmation %+v", out)
	}
	g.Time = cut.Add(-time.Minute)
	out = buildOptionInsights(cut, m, g, history)
	if out.State != "stale" || out.After != nil || out.Projected != nil || out.Mark != nil || out.Confirmed {
		t.Fatal("reused pre-delivery chain or future sample")
	}
	g.State, g.Time = "partial", now
	m.Time = now.Add(-5 * time.Minute)
	out = buildOptionInsights(now, m, g, history[:1])
	if out.Before != nil || out.After != nil || out.Mark != nil || out.Confirmed || out.Projected != nil {
		t.Fatal("partial chain or stale quote treated as complete")
	}
}
