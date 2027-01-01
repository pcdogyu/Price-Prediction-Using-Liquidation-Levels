package app

import (
	"context"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

// Direction is +1 for an upward crossing and -1 for a downward crossing.
// Effect is the signed model regime on the side entered, zero if unavailable.
type MakerCross struct {
	At                int64
	Price, Flip       float64
	Direction, Effect int
	Inferred          bool
}

type MakerCrossHistory struct {
	Events   []MakerCross
	Compared int
	Current  *MakerCross
	Minutes  int64
}

// A close precisely on a bar boundary belongs to the interval just ended.
func addTrendCrosses(bars []MakerFlow, events []MakerCross) {
	if len(bars) == 0 || bars[0].Minutes <= 0 {
		return
	}
	start, step := bars[0].Start, bars[0].Minutes*minuteMS
	for _, e := range events {
		if e.At <= start || e.At > start+int64(len(bars))*step {
			continue
		}
		i := (e.At - start - 1) / step
		bars[i].Crosses = append(bars[i].Crosses, e)
	}
}

// Keep each symbol's history independent of the chart span and the notification poll.
func (s *Service) makerPageCrossings(ctx context.Context, symbol string, end time.Time) (MakerCrossHistory, error) {
	start := end.Add(-3 * 24 * time.Hour)
	h, err := s.makerCrossHistory(ctx, symbol, start, end)
	if err != nil || len(h.Events) > 0 {
		return h, err
	}
	// Only the older four days need scanning. Keep the latest price and regime.
	older, err := s.makerCrossHistory(ctx, symbol, end.Add(-7*24*time.Hour), start)
	if err != nil {
		return MakerCrossHistory{}, err
	}
	h.Events = older.Events
	h.Compared += older.Compared
	h.Minutes += older.Minutes
	return h, nil
}

func (s *Service) makerCrossHistory(ctx context.Context, symbol string, from, end time.Time) (MakerCrossHistory, error) {
	// A string of exact touches may start before the requested window.
	start := from.Add(-domain.GammaFlipSnapshotMaxAge)
	points, err := s.store.MakerFlipPoints(ctx, symbol, start, end)
	if err != nil {
		return MakerCrossHistory{}, err
	}
	candles, err := s.store.CandlesRange(ctx, symbol, start, end)
	if err != nil {
		return MakerCrossHistory{}, err
	}
	return makerCrosses(candles, points, from, end), nil
}

func flipAt(p store.MakerFlipPoint, at time.Time) bool {
	return p.State == "ok" && p.FlipState == "ok" && p.GammaFlip != nil && *p.GammaFlip > 0 &&
		!p.Time.Before(optionSettlement(at)) && at.Sub(p.Time) <= domain.GammaFlipSnapshotMaxAge
}

func makerSide(price, flip float64) int {
	if price > flip {
		return 1
	}
	if price < flip {
		return -1
	}
	return 0
}

func makerCrossAt(p store.MakerFlipPoint, at time.Time, price float64) MakerCross {
	c := MakerCross{At: at.UnixMilli(), Price: price, Flip: *p.GammaFlip, Direction: makerSide(price, *p.GammaFlip)}
	if p.FlipAboveSign == 1 || p.FlipAboveSign == -1 {
		c.Effect = p.FlipAboveSign * c.Direction
	} else if p.FlipAboveSign == 0 && p.SpotPrice > 0 {
		// Legacy snapshots only contain the nearest root and the observed
		// net exposure at spot. This proxy can differ from the repriced curve.
		spotSide := makerSide(p.SpotPrice, c.Flip)
		c.Effect = makerSide(p.GammaValue, 0) * spotSide * c.Direction
		c.Inferred = c.Effect != 0
	}
	return c
}

// Use the same already published level for both closes. Repricing the chain
// alone must never create a price crossing. A touch waits for a strict exit.
func makerCrosses(candles []domain.Candle, points []store.MakerFlipPoint, from, end time.Time) MakerCrossHistory {
	h := MakerCrossHistory{Events: []MakerCross{}, Minutes: int64(end.Sub(from) / time.Minute)}
	var p store.MakerFlipPoint
	var touchLevel float64
	var touchSide int
	for i, c := range candles {
		at := c.Time.Add(time.Minute)
		if at.After(end) {
			break
		}
		for len(points) > 0 && !points[0].ObservedAt.After(c.Time) {
			p, points = points[0], points[1:]
		}
		if i == 0 || !c.Time.Equal(candles[i-1].Time.Add(time.Minute)) ||
			c.Close <= 0 || candles[i-1].Close <= 0 || !flipAt(p, at) {
			touchSide = 0
			continue
		}
		flip := *p.GammaFlip
		before, after := makerSide(candles[i-1].Close, flip), makerSide(c.Close, flip)
		if before == 0 && touchLevel == flip {
			before = touchSide
		}
		if !c.Time.Before(from) {
			h.Compared++
		}
		touchSide = 0
		if after == 0 {
			touchLevel, touchSide = flip, before
		} else if before == -after && !c.Time.Before(from) {
			h.Events = append(h.Events, makerCrossAt(p, at, c.Close))
		}
	}
	// The current regime uses the newest known flip, even if it changed
	// during the last minute. Never carry a stale close forward to the cutoff.
	for _, next := range points {
		if next.ObservedAt.Before(end) {
			p = next
		}
	}
	if len(candles) > 0 && flipAt(p, end) {
		last := candles[len(candles)-1]
		if last.Time.Add(time.Minute).Equal(end) && last.Close > 0 {
			current := makerCrossAt(p, end, last.Close)
			h.Current = &current
		}
	}
	return h
}
