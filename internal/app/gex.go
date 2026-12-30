package app

import (
	"context"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
)

func (s *Service) gexLoop(ctx context.Context) { exchange.RunGEX(ctx, s.store, s.log, s.health) }

type GEXBar struct {
	Start    int64    `json:"start_ms"`
	End      int64    `json:"end_ms"`
	Value    *float64 `json:"value"`
	State    string   `json:"state"`
	Reason   string   `json:"reason,omitempty"`
	Valid    int      `json:"valid"`
	Expected int      `json:"expected"`
	Expired  int      `json:"expired,omitempty"`
	Listed   int      `json:"listed,omitempty"`
	Blocks   int      `json:"blocks,omitempty"`
	Trades   int      `json:"trades,omitempty"`
}
type GEXSeries struct {
	Symbol string   `json:"symbol"`
	First  int64    `json:"available_from_ms"`
	Last   int64    `json:"latest_ms"`
	Points []GEXBar `json:"points"`
}
type GEXQuery struct {
	Symbols        []string
	Metric, Sign   string
	From, To, Step int64
}
type GEXPage struct {
	From   int64       `json:"from_ms"`
	To     int64       `json:"to_ms"`
	Next   int64       `json:"next_ms,omitempty"`
	Series []GEXSeries `json:"series"`
	Unit   string      `json:"unit"`
	Zone   string      `json:"timezone"`
}

func gexBars(rows []domain.GEXMinute, q GEXQuery, from, to, closed int64) []GEXBar {
	bars := []GEXBar{}
	idx := 0
	for at := from; at < to; at += q.Step {
		end := at + q.Step
		bar := GEXBar{Start: at, End: end, Expected: int(q.Step / domain.GEXMinuteMS)}
		var sum, open, closeValue float64
		for idx < len(rows) && rows[idx].Start < end {
			m := rows[idx]
			idx++
			if m.Start < at || m.Start >= closed {
				continue
			}
			bar.Expired += m.Expired
			bar.Listed += m.Listed
			issue := m.PositionIssue
			switch q.Metric {
			case "oi":
				if m.OI != nil {
					sum += *m.OI
					bar.Valid++
				}
			case "net":
				if m.Open != nil && m.Close != nil {
					if bar.Valid == 0 {
						open = *m.Open
					}
					closeValue = *m.Close
					bar.Valid++
				}
			case "trade":
				issue = m.TradeIssue
				bar.Blocks += m.Blocks
				bar.Trades += m.Trades
				if m.Call != nil && m.Put != nil {
					if q.Sign == "call_put" {
						sum += *m.Call - *m.Put
					} else {
						sum += *m.Call + *m.Put
					}
					bar.Valid++
				}
			}
			if bar.Reason == "" && issue != "" {
				bar.Reason = issue
			}
		}
		wanted := int((min(end, closed) - at) / domain.GEXMinuteMS)
		switch {
		case wanted <= 0:
			bar.State = "pending"
			bar.Reason = "等待分钟结算"
		case bar.Valid != wanted:
			bar.State = "gap"
			if bar.Reason == "" {
				bar.Reason = "分钟记录不完整"
			}
		default:
			if q.Metric == "net" {
				sum = closeValue - open
			}
			bar.Value = &sum
			bar.State = "ok"
			if wanted < bar.Expected {
				bar.State = "building"
			}
		}
		bars = append(bars, bar)
	}
	return bars
}

func (s *Service) GEX(ctx context.Context, q GEXQuery, now time.Time) (GEXPage, error) {
	// Cap both output size and input work per request. Pages end at whole
	// interval boundaries so pagination cannot split or duplicate a candle.
	from := q.From / q.Step * q.Step
	end := (q.To + q.Step - 1) / q.Step * q.Step
	closed := (now.UnixMilli() - 10000) / domain.GEXMinuteMS * domain.GEXMinuteMS
	p := GEXPage{From: from, To: end, Unit: "USD/1%", Zone: "Asia/Shanghai"}
	var earliest int64
	for _, sym := range q.Symbols {
		first, last, err := s.store.GEXBounds(ctx, sym)
		if err != nil {
			return p, err
		}
		p.Series = append(p.Series, GEXSeries{Symbol: sym, First: first, Last: last, Points: []GEXBar{}})
		if first != 0 && (earliest == 0 || first < earliest) {
			earliest = first
		}
	}
	if earliest == 0 || earliest >= end {
		return p, nil
	}
	from = max(from, earliest/q.Step*q.Step)
	limit := min(int64(2000), 30000*domain.GEXMinuteMS/q.Step)
	if end > from+limit*q.Step {
		end = from + limit*q.Step
		p.Next = end
		p.To = end
	}
	for i, series := range p.Series {
		if series.First == 0 || series.First >= end {
			continue
		}
		start := max(from, series.First/q.Step*q.Step)
		rows, err := s.store.GEXMinutes(ctx, series.Symbol, start, end)
		if err != nil {
			return p, err
		}
		p.Series[i].Points = gexBars(rows, q, start, end, closed)
	}
	return p, nil
}
