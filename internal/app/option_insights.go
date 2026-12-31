package app

import (
	"context"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// Read only persisted chain data and the same minute mark as market-info.
// No per-browser exchange requests or chart-window dependencies.
func (s *Service) optionInsights(ctx context.Context, symbol string, now time.Time) *domain.OptionInsights {
	s.dashboard.RLock()
	m := s.dashboard.metrics[symbol]
	s.dashboard.RUnlock()
	if m.MarkPrice == nil || now.Sub(m.Time) > 4*time.Minute {
		if rows, err := s.store.MarketMetrics(ctx, symbol, now.Add(-4*time.Minute), now.Add(time.Second)); err == nil {
			for _, row := range rows {
				if row.MarkPrice != nil && (m.MarkPrice == nil || row.Time.After(m.Time)) {
					m = row
				}
			}
		}
	}
	g, err := s.store.LatestGamma(ctx, symbol)
	if err != nil {
		g = domain.GammaView{State: "unavailable"}
	}
	history, err := s.GammaFlipHistory(ctx, symbol, now.Add(-25*time.Hour), now.Add(time.Millisecond))
	out := buildOptionInsights(now, m, g, history)
	out.HistoryOK = err == nil && len(history) > 0
	return out
}

// Binance daily options expire at 08:00 UTC. Do not carry pre-expiry
// chain exposures into the next delivery cycle.
func optionSettlement(now time.Time) time.Time {
	cut := now.UTC().Truncate(24 * time.Hour).Add(8 * time.Hour)
	if cut.After(now) {
		cut = cut.Add(-24 * time.Hour)
	}
	return cut
}

func buildOptionInsights(now time.Time, m domain.MarketMetric, g domain.GammaView, history []domain.GammaFlipSnapshot) *domain.OptionInsights {
	now = now.UTC()
	cut := optionSettlement(now)
	out := &domain.OptionInsights{Settlement: cut, State: g.State, ChainTime: g.Time, MarkTime: m.Time}
	if m.MarkPrice != nil && *m.MarkPrice > 0 && !m.Time.After(now) && now.Sub(m.Time) <= 4*time.Minute {
		out.Mark = m.MarkPrice
	}
	var prev *domain.GEXSample
	for _, p := range history {
		if p.Time.After(now) || p.State != "ok" {
			prev = nil
			continue
		}
		sample := &domain.GEXSample{Time: p.Time, Net: p.GammaValue}
		if d := p.Time.Sub(cut); d >= -domain.GammaFlipSnapshotMaxAge && d <= domain.GammaFlipSnapshotMaxAge {
			if d < 0 {
				out.Before = sample
			} else if out.After == nil {
				out.After = sample
			}
		}
		if sample.Net == 0 {
			continue
		}
		if prev != nil && sample.Time.Sub(prev.Time) <= domain.GammaFlipSnapshotMaxAge && prev.Net*sample.Net < 0 && now.Sub(sample.Time) <= 24*time.Hour {
			out.Crossing = sample
		}
		prev = sample
	}
	if g.State != "ok" && g.State != "partial" {
		out.State = "unavailable"
		return out
	}
	if g.Time.Before(cut) || now.Sub(g.Time) > domain.GammaFlipSnapshotMaxAge || g.Time.After(now) {
		out.State = "stale"
		return out
	}
	out.Net, out.Flip, out.Wall, out.IV = &g.NetGEXUSD, g.GammaFlip, g.GammaWall, g.ATMIV24h
	if g.State != "ok" {
		return out
	}
	for _, exp := range g.Expiries {
		t, err := time.Parse("2006-01-02", exp.Expiry)
		t = t.Add(8 * time.Hour)
		if err == nil && t.After(now) && (out.NextExpiry.IsZero() || t.Before(out.NextExpiry)) {
			out.NextExpiry, out.Expiring = t, &exp.NetGEXUSD
			projected := g.NetGEXUSD - exp.NetGEXUSD
			out.Projected = &projected
		}
	}
	// Confirm two separate, complete samples from the current delivery cycle.
	if len(history) >= 2 && out.Mark != nil && g.GammaFlip != nil && g.FlipState == "ok" {
		a, b := history[len(history)-2], history[len(history)-1]
		out.Confirmed = !a.Time.Before(cut) && b.Time.After(a.Time) && b.Time.Equal(g.Time) &&
			a.State == "ok" && a.FlipState == "ok" && a.GammaValue*g.NetGEXUSD > 0 &&
			math.Abs(*out.Mark-*g.GammaFlip) > (optionFlipBufferPct/100)*(*out.Mark) &&
			domain.EvaluateGammaFlip([]domain.GammaFlipSnapshot{a, b}, now, optionFlipBufferPct, optionConfirmations).Confirmed
	}
	return out
}
