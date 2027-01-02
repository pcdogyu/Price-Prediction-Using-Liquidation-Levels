package app

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/gammastats"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

const minuteMS = domain.GEXMinuteMS

var makerPeriods = []int64{5, 15, 60, 240, 720, 1440, 4320, 10080, 20160, 43200}

type MakerFlow struct {
	Spot                                                                *float64     `json:"Spot,omitempty"`
	SpotTime                                                            int64        `json:"SpotTime,omitempty"`
	Flip                                                                *float64     `json:"Flip,omitempty"`
	Crosses                                                             []MakerCross `json:"Crosses,omitempty"`
	Start, Minutes                                                      int64
	Net, Change, Position, Trade, Buy, Sell, Premium, Volume, VolumePCR *float64
	Coverage, Expired                                                   int
	Snapshots                                                           bool
}
type MakerAsset struct {
	Coin                                                                                 string
	Index                                                                                gammastats.MarketMakerIndex
	FlipAboveSign                                                                        int
	Crossings                                                                            MakerCrossHistory
	Spot, Positive, Negative, Flip, Wall, CallWall, PutWall, OI, OIChange, PCR, IV, Move *float64
	Levels                                                                               []domain.GammaLevel
	Expiries                                                                             []domain.GammaExpiry
	Pain                                                                                 map[string]float64
	Latest                                                                               MakerFlow
	Windows, Bars                                                                        []MakerFlow
	Archive                                                                              []store.MakerDay
	Progress                                                                             store.MakerProgress
}
type MakerReport struct {
	Cutoff, End, Step int64
	Assets            []MakerAsset
}
type makerCache struct {
	sync.Mutex
	updated time.Time
	last    *MakerReport
	span    int64
}

func makerSummary(g domain.GammaFlipSnapshot, c domain.OptionChainSnapshot, p store.MakerProfile, cutoff time.Time) MakerAsset {
	a := MakerAsset{Coin: strings.TrimSuffix(g.Symbol, "USDT"), Index: marketMakerIndex(g, cutoff)}
	if a.Index.State != "ok" {
		return a
	}
	a.Spot = &g.SpotPrice
	if g.FlipState == "ok" && g.GammaFlip != nil {
		a.Flip = g.GammaFlip
		a.FlipAboveSign = g.FlipAboveSign
	}
	a.Wall = c.GammaWall
	a.Expiries = c.Expiries
	a.IV = c.ATMIV24h
	if a.IV != nil {
		v := g.SpotPrice * *a.IV / math.Sqrt(365)
		a.Move = &v
	}
	if len(p.Levels) == 0 {
		return a
	}
	a.Levels = p.Levels
	a.Pain = p.Pain
	var calls, puts, callWall, putWall, pos, neg float64
	for _, l := range p.Levels {
		calls += l.CallOI
		puts += l.PutOI
		pos += (l.AbsoluteGEXUSD + l.NetGEXUSD) / 2
		neg += (l.NetGEXUSD - l.AbsoluteGEXUSD) / 2
		if l.CallOI > callWall {
			callWall = l.CallOI
			a.CallWall = &l.Strike
		}
		if l.PutOI > putWall {
			putWall = l.PutOI
			a.PutWall = &l.Strike
		}
	}
	oi := calls + puts
	a.OI = &oi
	a.Positive = &pos
	a.Negative = &neg
	if calls > 0 {
		v := puts / calls
		a.PCR = &v
	}
	return a
}

func makerFlow(rows []store.MakerPoint, end, minutes int64) MakerFlow {
	f := MakerFlow{Start: end - minutes*minuteMS, Minutes: minutes}
	i := sort.Search(len(rows), func(i int) bool { return rows[i].At >= f.Start })
	var p domain.Premium
	var trade, position float64
	nt, no := 0, 0
	for ; i < len(rows) && rows[i].At < end; i++ {
		r := rows[i]
		if r.At == end-minuteMS {
			f.Net = r.Close
		}
		if r.Trade != nil {
			trade += *r.Trade
			nt++
		}
		if r.Position != nil {
			position += *r.Position
			no++
		}
		f.Expired += r.Expired
		if v := r.Premium; v != nil {
			p.Buy += v.Buy
			p.Sell += v.Sell
			p.Calls += v.Calls
			p.Puts += v.Puts
			f.Coverage++
		}
	}
	if int64(no) == minutes {
		f.Position = &position
	}
	if int64(nt) == minutes {
		f.Trade = &trade
	}
	if int64(f.Coverage) == minutes {
		f.Buy = &p.Buy
		f.Sell = &p.Sell
		v := p.Buy - p.Sell
		f.Premium = &v
		vol := p.Puts + p.Calls
		f.Volume = &vol
		if p.Calls > 0 {
			ratio := p.Puts / p.Calls
			f.VolumePCR = &ratio
		}
	}
	return f
}

func (s *Service) makerAsset(ctx context.Context, sym string, cutoff time.Time, end, span, step int64) (MakerAsset, error) {
	var a MakerAsset
	g, err := s.store.GammaSnapshotBefore(ctx, sym, cutoff)
	if err != nil {
		return a, err
	}
	c, p, err := s.store.MakerSnapshot(ctx, sym, g.Time)
	if err != nil {
		return a, err
	}
	a = makerSummary(g, c, p, cutoff)
	a.Coin = strings.TrimSuffix(sym, "USDT")
	if a.OI != nil {
		at := cutoff.Add(-24 * time.Hour)
		prior, err := s.store.GammaSnapshotBefore(ctx, sym, at)
		if err != nil {
			return a, err
		}
		if marketMakerIndex(prior, at).State == "ok" {
			_, prev, err := s.store.MakerSnapshot(ctx, sym, prior.Time)
			if err != nil {
				return a, err
			}
			if len(prev.Levels) > 0 {
				delta := *a.OI
				for _, l := range prev.Levels {
					delta -= l.CallOI + l.PutOI
				}
				a.OIChange = &delta
			}
		}
	}
	a.Archive, a.Progress, err = s.store.MakerArchive(ctx, sym, end)
	if err != nil {
		return a, err
	}
	rows, err := s.store.MakerMinutes(ctx, sym, end-43201*minuteMS, end)
	if err != nil {
		return a, err
	}
	a.Latest = makerFlow(rows, end, 1)
	var last *float64
	for _, m := range makerPeriods {
		f := makerFlow(rows, end, m)
		start := makerCloseAt(rows, f.Start)
		if start != nil && f.Net != nil {
			v := *f.Net - *start
			f.Change = &v
		} else {
			// Compare like-for-like snapshots if minute history does not reach
			// the window boundary. Never mix a REST baseline with a stream close.
			at := time.UnixMilli(f.Start)
			old, e := s.store.GammaSnapshotBefore(ctx, sym, at)
			if e != nil {
				return a, e
			}
			if last == nil {
				current, e := s.store.GammaSnapshotBefore(ctx, sym, time.UnixMilli(end))
				if e != nil {
					return a, e
				}
				last = marketMakerIndex(current, time.UnixMilli(end)).NetGEXUSD
			}
			if v := marketMakerIndex(old, at).NetGEXUSD; v != nil && last != nil && m >= 15 {
				change := *last - *v
				f.Change = &change
				f.Snapshots = true
			}
		}
		a.Windows = append(a.Windows, f)
	}
	from := end - span*minuteMS
	a.Crossings, err = s.makerPageCrossings(ctx, sym, time.UnixMilli(end).UTC())
	if err != nil {
		return a, err
	}
	a.Bars, err = s.makerBars(ctx, sym, rows, from, end, step)
	if err != nil {
		return a, err
	}
	// The table has its own 3/7-day window. Only replay the older portion
	// for longer charts; never extend the table or the notification window.
	historyFrom := end - a.Crossings.Minutes*minuteMS
	if from < historyFrom {
		older, err := s.makerCrossHistory(ctx, sym, time.UnixMilli(from).UTC(), time.UnixMilli(historyFrom).UTC())
		if err != nil {
			return a, err
		}
		addTrendCrosses(a.Bars, older.Events)
	}
	addTrendCrosses(a.Bars, a.Crossings.Events)
	return a, nil
}

// The dashboard and Telegram charts share the same snapshot, gap and settlement rules.
func (s *Service) makerBars(ctx context.Context, sym string, rows []store.MakerPoint, from, end, step int64) ([]MakerFlow, error) {
	bars := make([]MakerFlow, 0, (end-from)/(step*minuteMS))
	curve, err := s.store.MakerCurve(ctx, sym, from, end, step*minuteMS)
	if err != nil {
		return nil, err
	}
	price, level := curve[-1], curve[-1]
	for t := from; t < end; t += step * minuteMS {
		barEnd := t + step*minuteMS
		f := makerFlow(rows, barEnd, step)
		point := curve[(t-from)/(step*minuteMS)]
		if point.Spot != nil {
			price = point
		}
		if price.Spot != nil && barEnd-price.SpotTime <= domain.GammaFlipSnapshotMaxAge.Milliseconds() {
			f.Spot, f.SpotTime = price.Spot, price.SpotTime
		}
		if point.SnapshotTime != 0 {
			level = point
		}
		if level.Flip != nil && barEnd-level.SnapshotTime <= domain.GammaFlipSnapshotMaxAge.Milliseconds() &&
			level.SnapshotTime >= optionSettlement(time.UnixMilli(barEnd)).UnixMilli() {
			f.Flip = level.Flip
		}
		if f.Net == nil && point.Net != nil {
			f.Net = point.Net
			f.Snapshots = true
		}
		if v := makerCloseAt(rows, t); v != nil && f.Net != nil && !f.Snapshots {
			d := *f.Net - *v
			f.Change = &d
		}
		bars = append(bars, f)
	}
	return bars, nil
}

func makerCloseAt(rows []store.MakerPoint, end int64) *float64 {
	i := sort.Search(len(rows), func(i int) bool { return rows[i].At >= end-minuteMS })
	if i < len(rows) && rows[i].At == end-minuteMS {
		return rows[i].Close
	}
	return nil
}

func (s *Service) Maker(ctx context.Context, cutoff time.Time, span int64) (*MakerReport, error) {
	cache := &s.makerCache
	cache.Lock()
	defer cache.Unlock()
	end := cutoff.UnixMilli()
	// Recent requests use the last fully settled minute. The index itself
	// uses the same statistics cutoff as the Gamma page.
	if time.Now().UnixMilli()-end < 10000 {
		end -= minuteMS
	}
	if r := cache.last; r != nil && r.Cutoff == cutoff.UnixMilli() && cache.span == span && r.End == end && time.Since(cache.updated) < 15*time.Second {
		return r, nil
	}
	step := map[int64]int64{60: 1, 240: 1, 1440: 5, 4320: 15, 10080: 30, 20160: 60, 43200: 120}[span]
	if step == 0 {
		return nil, errors.New("invalid maker span")
	}
	r := &MakerReport{Cutoff: cutoff.UnixMilli(), End: end, Step: step}
	for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
		a, err := s.makerAsset(ctx, sym, cutoff, end, span, step)
		if err != nil {
			return nil, err
		}
		r.Assets = append(r.Assets, a)
	}
	cache.updated = time.Now()
	cache.last = r
	cache.span = span
	return r, nil
}
