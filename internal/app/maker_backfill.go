package app

import (
	"context"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func addMakerCandles(dst map[int64]*store.MakerBucket, rows []exchange.MakerKline) {
	for _, v := range rows {
		b := dst[v.At]
		if b == nil {
			b = &store.MakerBucket{}
			dst[v.At] = b
		}
		b.Contracts++
		b.Trades += v.Trades
		b.Buy += v.Buy
		b.Sell += v.Sell
		b.Calls += v.Calls
		b.Puts += v.Puts
	}
}

func (s *Service) makerBackfill(ctx context.Context) {
	// One low priority request at a time, shared budget with the real-time
	// collector. Alternate symbols and persist a bounded batch on each pass.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		idle := true
		for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
			busy, err := s.makerBatch(ctx, sym, tick.C)
			if err != nil {
				s.log.Warn("maker history checkpoint", "symbol", sym, "error", err)
			} else if busy {
				idle = false
			}
		}
		if idle {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Minute):
			}
		}
	}
}

func (s *Service) makerBatch(ctx context.Context, sym string, ticks <-chan time.Time) (bool, error) {
	j, err := s.store.LoadMakerJob(ctx, sym)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	midnight := now.Truncate(24 * time.Hour).UnixMilli()
	if j.Finished && j.End >= midnight {
		return false, nil
	}
	if j.Total == 0 || j.Finished {
		names, err := exchange.MakerContracts(ctx, sym)
		if err != nil {
			return false, err
		}
		ends, err := s.store.MakerGaps(ctx, sym, now.Add(-time.Minute).Truncate(time.Minute).UnixMilli())
		if err != nil {
			return false, err
		}
		j = store.MakerJob{Names: names, Days: map[int64]*store.MakerBucket{}, Minutes: map[int64]*store.MakerBucket{}}
		j.Start = midnight - 365*86400000
		j.End = midnight
		j.Total = len(names) * (1 + len(ends))
		if len(ends) > 0 {
			j.MinuteEnd = ends[0]
			j.OlderEnds = ends[1:]
		}
		return true, s.store.SaveMakerJob(ctx, sym, j)
	}
	for n := 0; n < 10 && j.Done < j.Total; n++ {
		// Interleave day samples and verified minute repairs so that neither
		// the long history nor a near-term gap blocks the other.
		index := j.Done
		daily := true
		if j.Done >= 2*len(j.Names) {
			index = j.Done % len(j.Names)
			daily = false
		} else if j.MinuteEnd != 0 {
			index = j.Done / 2
			daily = j.Done%2 == 0
		}
		name := j.Names[index]
		start, end, dst := j.Start, j.End, j.Days
		if !daily {
			start, end, dst = j.MinuteEnd-1000*60000, j.MinuteEnd, j.Minutes
		}
		var rows []exchange.MakerKline
		for attempt := 0; attempt < 3; attempt++ {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-ticks:
			}
			rows, err = exchange.MakerKlines(ctx, name, start, end, daily)
			if err == nil {
				break
			}
		}
		if err == nil {
			addMakerCandles(dst, rows)
		} else {
			j.Failed++
			if j.Failed <= 2 {
				s.log.Warn("maker history request unavailable", "symbol", sym, "daily", daily, "error", err)
			}
		}
		j.Done++
		if j.Done >= 2*len(j.Names) && j.Done%len(j.Names) == 0 {
			break
		}
	}
	j.Finished = j.Done == j.Total
	return true, s.store.SaveMakerJob(ctx, sym, j)
}
