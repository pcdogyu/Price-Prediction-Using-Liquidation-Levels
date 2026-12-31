// Package gammastats analyses observed Deribit signals and closed Binance candles.
// It has no reference to trading state, users or exchange clients.
package gammastats

import (
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

var Horizons = [...]int{5, 15, 30, 60, 240, 720, 1440}
var Levels = [...]float64{-0.6, -0.4, -0.2, 0, 0.2, 0.4, 0.6}
var Changes = [...]float64{-0.1, -0.02, 0.02, 0.1}

type minute struct {
	open, high, low, close float64
	gamma, peer            float64
	legacy                 *float64 // BTC including USDC, for the overlay only
	backfill               string
	has, paired, estimated bool
	run, prices            int
}

func (m *minute) chartGamma() *float64 {
	if m.has {
		return &m.gamma
	}
	return m.legacy
}

type Series struct {
	From, To       time.Time // [From,To), aligned to whole UTC minutes
	Source, Target string
	rows           []minute
	Removed        int
}

func New(from, to time.Time, source, target string) *Series {
	return &Series{From: from, To: to, Source: source, Target: target, rows: make([]minute, int(to.Sub(from)/time.Minute))}
}
func (s *Series) at(i int) int64        { return s.From.UnixMilli() + int64(i)*60000 }
func (s *Series) index(t time.Time) int { return int((t.UnixMilli() - s.From.UnixMilli()) / 60000) }

func (s *Series) AddGamma(points []domain.GammaObservation, peer bool) {
	for _, p := range points {
		// Legacy samples lack a completion timestamp. Allow both sequential
		// 75s collection budgets and round up to the following minute.
		available := p.Available
		if p.Estimated {
			available = maxTime(available, p.Time.Add(150*time.Second))
		}
		t := maxTime(available, p.Time).UTC().Truncate(time.Minute).Add(time.Minute)
		i := s.index(t)
		if i < 0 || i >= len(s.rows) {
			continue
		}
		m := &s.rows[i]
		valid := math.Abs(p.Value) <= 1
		if p.CombinedBTC || !valid {
			if !peer {
				s.Removed++
				if valid && (!m.has || m.backfill != "") {
					v := p.Value
					m.legacy = &v
				}
			}
			continue
		}
		// Resolve collisions after availability alignment, even across read
		// batches. Native top-80 always wins. Legacy BTC is chart-only.
		if p.Backfill != "" && ((peer && m.paired) || (!peer && m.has)) {
			continue
		}
		if peer {
			m.peer, m.paired = p.Value, true
		} else {
			if p.Backfill == "" {
				m.legacy = nil
			}
			m.backfill = p.Backfill
			m.gamma, m.has, m.estimated = p.Value, true, p.Estimated
		}
	}
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (s *Series) AddCandles(cs []domain.Candle) {
	for _, c := range cs {
		if c.Time.Before(s.From) || !c.Time.Before(s.To) || c.Low <= 0 || c.Low > math.Min(c.Close, c.Open) || c.High < math.Max(c.Close, c.Open) {
			continue
		}
		m := &s.rows[s.index(c.Time)]
		m.open, m.high, m.low, m.close = c.Open, c.High, c.Low, c.Close
	}
}

type Point struct {
	Time         int64
	Gamma        *float64 // nil keeps the price timestamp without inventing a BTC value
	Price        *float64
	Gap          bool     // the segment leading to this point spans missing Gamma
	LegacyGap    bool     `json:",omitempty"`
	Interpolated bool     `json:",omitempty"`
	CombinedBTC  bool     `json:",omitempty"`
	Backfill     string   `json:",omitempty"`
	LegacyGamma  *float64 `json:",omitempty"` // parallel reference when MM covers a legacy slot
}
type Outcome struct {
	Time                                   int64
	Gamma, Return, High, Low, RV, Drawdown float64
}
type Event struct {
	Outcome
	Up          bool
	Entry, Exit float64
	Estimated   bool
}
type Curve struct {
	Offset, NUp, NDown int
	Up, Down           *float64
}
type Rolling struct {
	Time    int64
	N       int
	IC, Hit *float64
}
type Lag struct {
	Offset, N         int
	Pearson, Spearman *float64
}
type Report struct {
	Source, Target                             string
	From, To, First, Last                      int64
	Horizon, Count, Estimated, Removed, Paired int
	Interpolated, CombinedBTC                  int
	Backfilled, Recomputed                     int
	Current, Delta                             *float64
	Levels, Changes                            []float64
	Horizons                                   []int
	Line                                       []Point
	Base                                       Summary
	CurrentBin                                 int
	Heat, Matrix                               [][]Summary
	Joint                                      []Summary
	Events                                     []Event
	Cross                                      [2]Summary
	Curve                                      []Curve
	Lags                                       []Lag
	Rolling                                    []Rolling
}

func (s *Series) prepare(r *Report) {
	var run, prices, previous int
	first, last := -1, -1
	for i := range s.rows {
		m := &s.rows[i]
		if m.chartGamma() != nil {
			if first < 0 {
				first = i
			}
			last = i
			if m.legacy != nil {
				r.CombinedBTC++
			}
		}
		if m.open > 0 {
			prices++
		} else {
			prices = 0
		}
		m.prices = prices
		if !m.has {
			run = 0
			continue
		}
		run++
		m.run = run
		r.Count++
		if m.backfill != "" {
			r.Backfilled++
			if m.backfill == "mm_chain80" {
				r.Recomputed++
			}
		}
		if m.estimated {
			r.Estimated++
		}
		if m.paired {
			r.Paired++
		}
		if r.First == 0 {
			r.First = s.at(i)
		}
		r.Last = s.at(i)
		previous = i
	}
	if first >= 0 {
		s.overlay(r, first, last)
	}
	if r.Count > 0 && r.To-r.Last <= domain.OptionGammaStaleAfter.Milliseconds() {
		m := s.rows[previous]
		r.Current = &m.gamma
		r.CurrentBin = bin(m.gamma, Levels[:])
		if m.run > 15 {
			d := m.gamma - s.rows[previous-15].gamma
			r.Delta = &d
		}
	}
}

// Keep one point per bucket, preferring measurements. Only ETH interpolates
// between observations. Track gaps before sampling so short breaks remain
// visible on both BTC curves even when a bucket also contains a measurement.
func (s *Series) overlay(r *Report, first, last int) {
	stride := (last - first + 1 + 1199) / 1200
	interpolate := s.Source == "ETH"
	left, right := first, first
	lastGap, lastLegacyGap := -1, -1
	for i := first; i <= last; i++ {
		m := &s.rows[i]
		v := m.chartGamma()
		if !m.has {
			lastGap = i
		}
		if m.legacy == nil {
			lastLegacyGap = i
		}
		if v == nil && interpolate {
			r.Interpolated++
			if right < i {
				left, right = i-1, i+1
				for s.rows[right].chartGamma() == nil {
					right++
				}
			}
		}
		// Preserve the first endpoint and the last measurement of other
		// buckets. Empty buckets still carry their actual candle price.
		if (i-first)%stride != 0 {
			n := len(r.Line)
			prev := r.Line[n-1]
			if n == 1 || (v == nil && prev.Gamma != nil && !prev.Interpolated) || (i < last && !m.has && prev.Backfill != "") {
				continue
			}
			r.Line = r.Line[:n-1]
		}
		pt := Point{Time: s.at(i), Gamma: v, CombinedBTC: !m.has && m.legacy != nil, Backfill: m.backfill, LegacyGamma: m.legacy}
		if v == nil && interpolate {
			lo, hi := *s.rows[left].chartGamma(), *s.rows[right].chartGamma()
			value := lo + (hi-lo)*float64(i-left)/float64(right-left)
			pt.Gamma = &value
			pt.Interpolated = true
		}
		if n := len(r.Line); n > 0 {
			prev := r.Line[n-1]
			pt.Gap = s.at(lastGap) >= prev.Time
			pt.LegacyGap = m.legacy != nil && s.at(lastLegacyGap) >= prev.Time
		}
		if m.open > 0 {
			pt.Price = &m.open
		}
		r.Line = append(r.Line, pt)
	}
}

func bin(x float64, levels []float64) int {
	for i, b := range levels {
		if x < b {
			return i
		}
	}
	return len(levels)
}
func (s *Series) valid(i, h int) bool {
	return i >= 0 && i+h <= len(s.rows) && s.rows[i+h-1].prices >= h
}
func (s *Series) change(i, h int) float64 { return (s.rows[i+h-1].close/s.rows[i].open - 1) * 100 }
func (s *Series) outcome(i, h int) Outcome {
	p := s.rows[i].open
	o := Outcome{Time: s.at(i), Gamma: s.rows[i].gamma, Return: s.change(i, h)}
	peak, prior := p, p
	for _, m := range s.rows[i : i+h] {
		o.High = math.Max(o.High, (m.high/p-1)*100)
		o.Low = math.Min(o.Low, (m.low/p-1)*100)
		d := math.Log(m.close / prior)
		o.RV += d * d
		prior = m.close
		peak = math.Max(peak, m.close)
		o.Drawdown = math.Min(o.Drawdown, (m.close/peak-1)*100)
	}
	o.RV = math.Sqrt(o.RV) * 100
	return o
}

// Each horizon uses a single chronological, non-overlapping sample shared
// by all bins and its baseline. Entry is at the first open after observation.
func (s *Series) Analyze(h int) Report {
	r := Report{Source: s.Source, Target: s.Target, From: s.From.UnixMilli(), To: s.To.UnixMilli(), Horizon: h, Removed: s.Removed, CurrentBin: -1,
		Levels: Levels[:], Changes: Changes[:], Horizons: Horizons[:]}
	s.prepare(&r)
	n := len(Levels) + 1
	r.Heat = make([][]Summary, n)
	r.Matrix = make([][]Summary, n)
	for b := range n {
		r.Heat[b] = make([]Summary, len(Horizons))
		r.Matrix[b] = make([]Summary, len(Changes)+1)
	}
	var selected []Outcome
	for col, period := range Horizons {
		var base []Outcome
		bins := make([][]Outcome, n)
		for i := 0; i+period <= len(s.rows); {
			if !s.rows[i].has || !s.valid(i, period) {
				i++
				continue
			}
			o := s.outcome(i, period)
			b := bin(o.Gamma, r.Levels)
			bins[b] = append(bins[b], o)
			base = append(base, o)
			i += period
		}
		for b, g := range bins {
			r.Heat[b][col] = summarize(g, base)
		}
		if period == h {
			selected = base
		}
	}
	r.Base = summarize(selected, nil)
	var joint [4][]Outcome
	var paired, withDelta []Outcome
	cells := make([][][]Outcome, n)
	for i := range cells {
		cells[i] = make([][]Outcome, len(Changes)+1)
	}
	for _, o := range selected {
		i := int((o.Time - r.From) / 60000)
		m := s.rows[i]
		if m.run > 15 {
			b, c := bin(m.gamma, r.Levels), bin(m.gamma-s.rows[i-15].gamma, r.Changes)
			cells[b][c] = append(cells[b][c], o)
			withDelta = append(withDelta, o)
		}
		if m.paired && m.gamma != 0 && m.peer != 0 {
			k := 0
			if m.gamma < 0 {
				k += 2
			}
			if m.peer < 0 {
				k++
			}
			joint[k] = append(joint[k], o)
			paired = append(paired, o)
		}
	}
	for b, row := range cells {
		for c, g := range row {
			r.Matrix[b][c] = summarize(g, withDelta)
		}
	}
	if s.Source != s.Target {
		for _, g := range joint {
			r.Joint = append(r.Joint, summarize(g, paired))
		}
	}
	s.events(&r, selected)
	r.Lags = s.lags()
	r.Rolling = s.rolling(selected, h)
	return r
}

func (s *Series) events(r *Report, base []Outcome) {
	var groups [2][]Outcome
	var indices []int
	var lastSign, cooldown int
	h := r.Horizon
	for i, m := range s.rows {
		if m.run <= 1 {
			lastSign = 0
		}
		if !m.has || m.gamma == 0 {
			continue
		}
		sign := 1
		if m.gamma < 0 {
			sign = -1
		}
		crossed := sign*lastSign < 0
		lastSign = sign
		if !crossed || i < cooldown || !s.valid(i, h) {
			continue
		}
		cooldown = i + h
		o := s.outcome(i, h)
		k := (1 - sign) / 2
		groups[k] = append(groups[k], o)
		indices = append(indices, i)
		r.Events = append(r.Events, Event{o, sign > 0, m.open, s.rows[i+h-1].close, m.estimated})
	}
	for k, g := range groups {
		r.Cross[k] = summarize(g, base)
	}
	for t := -60; t <= 240; t += 5 {
		var up, down float64
		c := Curve{Offset: t}
		for j, i := range indices {
			if !s.valid(min(i, i+t), max(1, abs(t))) {
				continue
			}
			x := 0.
			if t < 0 {
				x = (s.rows[i+t].open/s.rows[i].open - 1) * 100
			}
			if t > 0 {
				x = s.change(i, t)
			}
			if r.Events[j].Up {
				up += x
				c.NUp++
			} else {
				down += x
				c.NDown++
			}
		}
		if c.NUp > 0 {
			up /= float64(c.NUp)
			c.Up = &up
		}
		if c.NDown > 0 {
			down /= float64(c.NDown)
			c.Down = &down
		}
		r.Curve = append(r.Curve, c)
	}
}
func abs(i int) int { return max(i, -i) }
