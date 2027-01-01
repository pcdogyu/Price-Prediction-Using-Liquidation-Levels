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
}

type MakerCrossHistory struct {
	Events   []MakerCross
	Compared int
	Current  *MakerCross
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

func makerEffect(p store.MakerFlipPoint, side int) int {
	if p.FlipAboveSign == 1 || p.FlipAboveSign == -1 {
		return p.FlipAboveSign * side
	}
	return 0
}

// Use the same already published level for both closes. Repricing the chain
// alone must never create a price crossing. A touch waits for a strict exit.
func makerCrosses(candles []domain.Candle, points []store.MakerFlipPoint, from, end time.Time) MakerCrossHistory {
	h := MakerCrossHistory{Events: []MakerCross{}}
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
			h.Events = append(h.Events, MakerCross{At: at.UnixMilli(), Price: c.Close, Flip: flip, Direction: after, Effect: makerEffect(p, after)})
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
			side := makerSide(last.Close, *p.GammaFlip)
			h.Current = &MakerCross{At: end.UnixMilli(), Price: last.Close, Flip: *p.GammaFlip, Direction: side, Effect: makerEffect(p, side)}
		}
	}
	return h
}
