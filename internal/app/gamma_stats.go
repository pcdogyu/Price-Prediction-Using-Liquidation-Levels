package app

import (
	"context"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/gammastats"
)

// Keep just the most recent grid. Switching horizons reuses the same raw
// observations. Serialize large reads so refreshes cannot exhaust SQLite.
type gammaStatsCache struct {
	once   sync.Once
	gate   chan struct{}
	grid   *gammastats.Series
	report *gammastats.Report
}

func (s *Service) GammaStatistics(ctx context.Context, source, target string, from, to time.Time, h int) (*gammastats.Report, error) {
	c := &s.statsCache
	c.once.Do(func() { c.gate = make(chan struct{}, 1) })
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	grid := c.grid
	if grid == nil || grid.Source != source || grid.Target != target || !grid.From.Equal(from) || !grid.To.Equal(to) {
		grid = gammastats.New(from, to, source, target)
		first := to
		// End each read transaction before moving to the next batch.
		// MM collection starts can fall late in a minute. Include the full
		// 150s legacy budget and the wait for the next open.
		for start := from.Add(-4 * time.Minute); start.Before(to); {
			end := start.Add(48 * time.Hour)
			if end.After(to) {
				end = to
			}
			points, err := s.store.GammaStatsObservations(ctx, source+"USDT", start, end)
			if err != nil {
				return nil, err
			}
			grid.AddGamma(points, false)
			if len(points) > 0 {
				if points[0].Time.Before(first) {
					first = points[0].Time
				}
				if source != target {
					peer, err := s.store.GammaStatsObservations(ctx, target+"USDT", start, end)
					if err != nil {
						return nil, err
					}
					grid.AddGamma(peer, true)
				}
			}
			start = end
		}
		if first.Before(to) {
			start := first.Add(-245 * time.Minute).Truncate(time.Minute)
			if start.Before(from) {
				start = from
			}
			for start.Before(to) {
				end := start.Add(48 * time.Hour)
				if end.After(to) {
					end = to
				}
				cs, err := s.store.CandlesRange(ctx, target+"USDT", start, end)
				if err != nil {
					return nil, err
				}
				grid.AddCandles(cs)
				start = end
			}
		}
		c.grid, c.report = grid, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.report == nil || c.report.Horizon != h {
		report := grid.Analyze(h)
		c.report = &report
	}
	// Keep the optional snapshot separate from the cached Deribit statistics.
	report := *c.report
	g, err := s.store.GammaSnapshotBefore(ctx, source+"USDT", to)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.log.Warn("gamma statistics GEX unavailable", "source", source, "error", err)
	}
	report.MarketMaker = marketMakerIndex(g, to)
	return &report, nil
}

func marketMakerIndex(g domain.GammaFlipSnapshot, to time.Time) gammastats.MarketMakerIndex {
	index := gammastats.MarketMakerIndex{State: "unavailable"}
	if g.Time.IsZero() || !g.Time.Before(to) {
		return index
	}
	index.Time = g.Time.UnixMilli()
	switch {
	case g.Time.Before(optionSettlement(to)) || to.Sub(g.Time) > domain.GammaFlipSnapshotMaxAge:
		index.State = "stale"
	case g.State == "partial":
		index.State = "partial"
	case g.State == "ok":
		index.State, index.NetGEXUSD = "ok", &g.GammaValue
	}
	return index
}
