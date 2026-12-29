package app

import (
	"context"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/market"
)

const (
	optionFlipBufferPct   = 1.0
	optionConfirmations   = 2
	optionLookback        = 8
	optionRetestBars      = 3
	optionVolumeRatio     = 1.5
	optionRetestTolerance = 0.0015
	optionWindow          = (optionLookback + 1 + optionRetestBars) * market.Interval15m
)

func (s *Service) optionPriceSetup(ctx context.Context, symbol string, now time.Time) domain.OptionPriceSetup {
	end := now.UTC().Truncate(market.Interval15m)
	from := end.Add(-optionWindow)
	rows, err := s.store.CandlesRange(ctx, symbol, from, end)
	if err != nil {
		return domain.OptionPriceSetup{State: "unavailable"}
	}
	bars := closedOptionBars(rows, end)
	if len(bars) == 0 {
		// Use the existing deduplicated repair queue. Never fill gaps with
		// chart interpolation or block an options request on the exchange.
		s.requestMarketSync(symbol, from, end, "1m")
		return domain.OptionPriceSetup{State: "incomplete"}
	}
	return optionBreakout(bars)
}

func closedOptionBars(rows []domain.Candle, end time.Time) []domain.MarketCandle {
	if len(rows) != int(optionWindow/time.Minute) || !end.Equal(end.Truncate(market.Interval15m)) {
		return nil
	}
	// Charts tolerate sparse buckets. Decisions require every minute,
	// including the final close and its actual quote volume.
	next := end.Add(-optionWindow)
	minutes := make([]domain.MarketCandle, 0, len(rows))
	for _, m := range rows {
		if !m.Time.Equal(next) || !(m.VolumeUSD > 0 && m.Low > 0 && m.Low <= min(m.Open, m.Close) &&
			m.High >= max(m.Open, m.Close)) || math.IsInf(m.High, 0) || math.IsInf(m.VolumeUSD, 0) {
			return nil
		}
		minutes = append(minutes, domain.MarketCandle{Time: m.Time, Open: m.Open, High: m.High, Low: m.Low, Close: m.Close, VolumeUSD: m.VolumeUSD})
		next = next.Add(time.Minute)
	}
	return market.Aggregate15m(minutes, end)
}

func optionRange(bars []domain.MarketCandle) (low, high, mean float64) {
	low = bars[0].Low
	for _, c := range bars {
		low = min(low, c.Low)
		high = max(high, c.High)
		mean += c.VolumeUSD / float64(len(bars))
	}
	return
}

// Replay from oldest to newest: a continuation high/low must not move
// a live breakout's retest level. Only later closed bars can confirm it.
func optionBreakout(bars []domain.MarketCandle) domain.OptionPriceSetup {
	last := bars[len(bars)-1]
	result := domain.OptionPriceSetup{State: "range", ClosedAt: last.Time.Add(market.Interval15m), Close: last.Close}
	result.Lower, result.Upper, _ = optionRange(bars[len(bars)-optionLookback:])
	for k := optionLookback; k < len(bars); k++ {
		c := bars[k]
		at := c.Time.Add(market.Interval15m)
		if result.State == "retest" || result.State == "held" {
			up := result.Direction == "up"
			if (up && c.Close <= result.Level) || (!up && c.Close >= result.Level) {
				result.State = "failed"
				result.RetestAt = time.Time{}
				// This close can also break the opposite side of the range.
			} else {
				extreme := c.Low
				if !up {
					extreme = c.High
				}
				touched := math.Abs(extreme-result.Level) <= result.Level*optionRetestTolerance
				if result.State == "retest" && touched && ((up && c.Close > c.Open) || (!up && c.Close < c.Open)) {
					result.State = "held"
					result.RetestAt = at
				} else if result.State == "retest" && at.Equal(result.ExpiresAt.Add(-market.Interval15m)) {
					result.State = "timeout"
				}
				continue
			}
		}
		low, high, mean := optionRange(bars[k-optionLookback : k])
		direction, level := "", 0.0
		if c.Close > high {
			direction, level = "up", high
		} else if c.Close < low {
			direction, level = "down", low
		}
		if k == len(bars)-1 && direction == "" && result.State == "range" {
			result.VolumeRatio = c.VolumeUSD / mean
			result.VolumeOK = result.VolumeRatio >= optionVolumeRatio
		}
		if direction == "" {
			continue
		}
		result.Direction, result.Level = direction, level
		result.BreakAt, result.BreakClose = at, c.Close
		result.VolumeRatio = c.VolumeUSD / mean
		result.VolumeOK = result.VolumeRatio >= optionVolumeRatio
		result.ExpiresAt = at.Add((optionRetestBars + 1) * market.Interval15m)
		result.State = "weak"
		if result.VolumeOK {
			result.State = "retest"
		}
	}
	return result
}

func optionDeribit(now time.Time, net *float64, state string, point *domain.OptionGammaPoint) string {
	if state != "ok" || point == nil || point.State != "ok" || point.Gamma == nil ||
		point.Time.After(now) || now.Sub(point.Time) > domain.OptionGammaStaleAfter ||
		(!point.SourceTo.IsZero() && (point.SourceTo.After(now) || now.Sub(point.SourceTo) > domain.OptionGammaStaleAfter)) {
		return "unavailable"
	}
	if net == nil || *net == 0 || *point.Gamma == 0 {
		return "neutral"
	}
	// Compare signs only. Normalized Deribit Gamma and dollar GEX have
	// different weighting and units, and neither sign predicts direction.
	if (*net > 0) != (*point.Gamma > 0) {
		return "divergent"
	}
	return "aligned"
}

func evaluateOptionPlan(now time.Time, i *domain.OptionInsights, state string, point *domain.OptionGammaPoint, p domain.OptionPriceSetup) domain.OptionPlan {
	plan := domain.OptionPlan{Price: p, Deribit: optionDeribit(now, i.Net, state, point)}
	switch {
	case i.State != "ok" || i.Mark == nil || i.Net == nil || i.Flip == nil || i.Wall == nil || i.IV == nil || i.Projected == nil ||
		*i.Mark <= 0 || *i.Flip <= 0 || *i.Wall <= 0 || *i.IV <= 0 || i.NextExpiry.IsZero():
		plan.State = "incomplete"
	case now.Sub(i.Settlement) < market.Interval15m || i.NextExpiry.Sub(now) <= 30*time.Minute:
		plan.State = "delivery"
	case math.Abs(*i.Mark-*i.Flip) <= *i.Mark*(optionFlipBufferPct/100):
		plan.State = "near_flip"
	case !i.Confirmed || *i.Net == 0:
		plan.State = "gex"
	case plan.Deribit != "aligned":
		plan.State = "deribit"
	case p.State == "incomplete" || p.State == "unavailable":
		plan.State = "candles"
	case p.State != "held" && p.State != "retest":
		plan.State = p.State
	case !p.BreakAt.After(i.Settlement.Add(market.Interval15m)) || !now.Before(p.ExpiresAt):
		plan.State = "expired"
	case i.MarkTime.Before(p.ClosedAt):
		plan.State = "mark"
	case (p.Direction == "up" && *i.Mark <= p.Level) || (p.Direction == "down" && *i.Mark >= p.Level):
		plan.State = "reversed"
	case p.State == "retest":
		plan.State = "retest"
	default:
		// Price structure is frozen at breakout. Recheck the live options
		// barriers separately, without fitting past candles to today's Wall.
		barrier := *i.Wall
		if *i.Net > 0 {
			if p.Direction == "up" {
				barrier = max(barrier, *i.Flip)
			} else {
				barrier = min(barrier, *i.Flip)
			}
		}
		if (p.Direction == "up" && min(*i.Mark, p.Close) <= barrier) || (p.Direction == "down" && max(*i.Mark, p.Close) >= barrier) {
			plan.State = "barrier"
		} else {
			plan.State = "confirmed"
		}
	}
	return plan
}
