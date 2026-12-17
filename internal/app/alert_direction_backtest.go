package app

import (
	"math"
	"sort"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// Compare directions on the same completed signals, without assuming that
// follow-ups to the original signal would also occur for an inverted trade.
func scoreAggressiveDirections(entries []alertBacktestEntry, params AlertBacktestParameters, from, to time.Time) []domain.AlertDirectionBacktestRow {
	type groupKey struct {
		symbol string
		side   string
		period string
	}

	byGroup := make(map[groupKey][]alertBacktestEntry)
	midpoint := from.Add(to.Sub(from) / 2)
	for _, entry := range entries {
		if entry.symbol == "" || entry.at.Before(from) || !entry.at.Before(to) || (entry.side != "long" && entry.side != "short") {
			continue
		}
		period := "earlier"
		if !entry.at.Before(midpoint) {
			period = "recent"
		}
		key := groupKey{symbol: entry.symbol, side: entry.side, period: period}
		byGroup[key] = append(byGroup[key], entry)
	}

	params.MaxAddOns = 0
	rows := make([]domain.AlertDirectionBacktestRow, 0, 2*len(byGroup))
	for key, group := range byGroup {
		for _, holding := range []time.Duration{15 * time.Minute, time.Hour} {
			forward := make([]alertBacktestEntry, 0, len(group))
			reverse := make([]alertBacktestEntry, 0, len(group))
			for _, entry := range group {
				candles := directionReplayCandles(entry, holding, to)
				if len(candles) == 0 {
					continue
				}
				entry.candles = candles
				entry.price = candles[0].Open
				forward = append(forward, entry)
				if entry.side == "long" {
					entry.side = "short"
				} else {
					entry.side = "long"
				}
				reverse = append(reverse, entry)
			}
			forwardScore := scoreAlertBacktestForHolding(forward, params, holding)
			reverseScore := scoreAlertBacktestForHolding(reverse, params, holding)
			rows = append(rows, domain.AlertDirectionBacktestRow{
				Symbol: key.symbol, SignalSide: key.side, Period: key.period,
				HoldingMinutes: int(holding / time.Minute), Candidates: len(group), Trades: forwardScore.trades,
				ForwardNetPnL: forwardScore.netPnL, ReverseNetPnL: reverseScore.netPnL,
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		if a.SignalSide != b.SignalSide {
			return a.SignalSide < b.SignalSide
		}
		if a.Period != b.Period {
			return a.Period < b.Period
		}
		return a.HoldingMinutes < b.HoldingMinutes
	})
	return rows
}

func directionReplayCandles(entry alertBacktestEntry, holding time.Duration, to time.Time) []domain.Candle {
	// Validate the entire window before scoring either side. Otherwise a side
	// with an early exit could be counted while its counterpart has no exit.
	first := entry.at.Truncate(time.Minute).Add(time.Minute)
	last := entry.at.Add(holding).Truncate(time.Minute)
	if last.Before(entry.at.Add(holding)) {
		last = last.Add(time.Minute)
	}
	last = last.Add(time.Minute) // Execute at the close of the next candle.
	if last.Add(time.Minute).After(to) {
		return nil
	}
	candles := entry.candles
	start := sort.Search(len(candles), func(i int) bool { return !candles[i].Time.Before(first) })
	count := int(last.Sub(first)/time.Minute) + 1
	if len(candles)-start < count {
		return nil
	}
	window := candles[start : start+count]
	if window[0].Open <= 0 || math.IsNaN(window[0].Open) || math.IsInf(window[0].Open, 0) {
		return nil
	}
	for i, candle := range window {
		if !candle.Time.Equal(first.Add(time.Duration(i)*time.Minute)) ||
			candle.Close <= 0 || math.IsNaN(candle.Close) || math.IsInf(candle.Close, 0) {
			return nil
		}
	}
	return window
}
