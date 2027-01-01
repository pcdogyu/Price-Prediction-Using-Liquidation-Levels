package gammastats

import (
	"math"
	"math/rand/v2"
	"sort"

	"gonum.org/v1/gonum/stat"
)

type Summary struct {
	Volatility
	Days                                int
	Up, Down, Mean, High, Low, Drawdown float64
	Baseline, Lift                      *float64
	CI, LiftCI                          []float64
}

type Volatility struct {
	N         int
	Range, RV float64
	Above     [3]float64
}

func (v *Volatility) add(o Outcome) {
	v.N++
	v.Range += o.High - o.Low
	v.RV += o.RV
	for i, threshold := range [...]float64{0.5, 1, 2} {
		if o.High-o.Low > threshold {
			v.Above[i]++
		}
	}
}

func (v *Volatility) normalize() {
	if v.N == 0 {
		return
	}
	n := float64(v.N)
	v.Range /= n
	v.RV /= n
	for i := range v.Above {
		v.Above[i] *= 100 / n
	}
}

type VolatilityGrid struct {
	Levels []float64
	Rows   []Volatility
}

type ProbabilityGrid struct {
	Levels, Changes []float64
	CurrentBin      int
	Heat, Matrix    [][]Summary
}

const defaultPrecision = "0.05"

// Subdivide the dense centre in integer thousandths so exact boundary
// observations start a new bin at every shared boundary.
func probabilityGrids(current *float64) map[string]*ProbabilityGrid {
	grids := make(map[string]*ProbabilityGrid, 4)
	for label, step := range map[string]int{"0.025": 25, "0.05": 50, "0.10": 100, "0.20": 200} {
		// The change axis has one open-ended column on either side.
		var changes []float64
		for i := -200; i <= 200; i += step {
			changes = append(changes, float64(i)/1000)
		}
		levels := Levels[:]
		if step < 200 {
			levels = append([]float64{-.4, -.3}, changes...)
			levels = append(levels, .3, .4)
		}
		n := len(levels) + 1
		grid := &ProbabilityGrid{Levels: levels, Changes: changes, CurrentBin: -1, Heat: make([][]Summary, n), Matrix: make([][]Summary, n)}
		if current != nil {
			grid.CurrentBin = bin(*current, levels)
		}
		for i := range n {
			grid.Heat[i] = make([]Summary, len(Horizons))
			grid.Matrix[i] = make([]Summary, len(changes)+1)
		}
		grids[label] = grid
	}
	return grids
}

// Group the original observations, preserving the reference population for
// lift and paired day-block intervals even when a column only covers a subset.
func (g *ProbabilityGrid) fillColumn(table [][]Summary, col int, samples, baseline []Outcome) {
	bins := make([][]Outcome, len(g.Levels)+1)
	for _, o := range samples {
		i := bin(o.Gamma, g.Levels)
		bins[i] = append(bins[i], o)
	}
	for i, group := range bins {
		table[i][col] = summarize(group, baseline)
	}
}

func (g *ProbabilityGrid) volatility(col int) VolatilityGrid {
	rows := make([]Volatility, len(g.Heat))
	for i, row := range g.Heat {
		rows[i] = row[col].Volatility
	}
	return VolatilityGrid{Levels: g.Levels, Rows: rows}
}

type counts struct{ n, up int }

func (c *counts) add(o Outcome) {
	c.n++
	if o.Return > 0 {
		c.up++
	}
}
func (c counts) rate() float64 { return 100 * float64(c.up) / float64(c.n) }
func day(ms int64) int64       { return (ms + 8*3600000) / 86400000 }

func summarize(group, baseline []Outcome) Summary {
	var s Summary
	if len(group) == 0 {
		return s
	}
	days := map[int64]int{}
	var blocks [][2]counts
	add := func(o Outcome, k int) {
		d := day(o.Time)
		idx, ok := days[d]
		if !ok {
			idx = len(blocks)
			days[d] = idx
			blocks = append(blocks, [2]counts{})
		}
		blocks[idx][k].add(o)
	}
	for _, o := range group {
		add(o, 0)
		if o.Return > 0 {
			s.Up++
		} else if o.Return < 0 {
			s.Down++
		}
		s.Mean += o.Return
		s.High += o.High
		s.Low += o.Low
		s.Volatility.add(o)
		s.Drawdown += o.Drawdown
	}
	s.Days = len(days)
	n := float64(s.N)
	s.Up *= 100 / n
	s.Down *= 100 / n
	s.Mean /= n
	s.High /= n
	s.Low /= n
	s.Volatility.normalize()
	s.Drawdown /= n
	var total counts
	for _, o := range baseline {
		total.add(o)
		add(o, 1)
	}
	if total.n > 0 {
		b := total.rate()
		lift := s.Up - b
		s.Baseline = &b
		s.Lift = &lift
	}
	// Paired day-block bootstrap keeps the sample and its reference on the
	// same resampled calendar. Avoid degenerate limits for rare groups.
	if s.Days < 5 || s.N < 10 || s.Up == 0 || s.Down == 0 {
		return s
	}
	rng := rand.New(rand.NewPCG(1921, 2026))
	var rates, lifts []float64
	for range 1000 {
		var a, b counts
		for range blocks {
			pair := blocks[rng.IntN(len(blocks))]
			a.n += pair[0].n
			a.up += pair[0].up
			b.n += pair[1].n
			b.up += pair[1].up
		}
		if a.n == 0 {
			continue
		}
		rates = append(rates, a.rate())
		if b.n > 0 {
			lifts = append(lifts, a.rate()-b.rate())
		}
	}
	s.CI = interval(rates)
	s.LiftCI = interval(lifts)
	return s
}
func interval(xs []float64) []float64 {
	if len(xs) < 950 {
		return nil
	}
	sort.Float64s(xs)
	return []float64{xs[len(xs)*25/1000], xs[len(xs)*975/1000]}
}

func corr(x, y []float64) *float64 {
	if len(x) < 3 {
		return nil
	}
	r := stat.Correlation(x, y, nil)
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return nil
	}
	return &r
}
func ranks(xs []float64) []float64 {
	idx := make([]int, len(xs))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool { return xs[idx[i]] < xs[idx[j]] })
	out := make([]float64, len(xs))
	for i := 0; i < len(idx); {
		j := i + 1
		for j < len(idx) && xs[idx[j]] == xs[idx[i]] {
			j++
		}
		for _, k := range idx[i:j] {
			out[k] = float64(i+j-1) / 2
		}
		i = j
	}
	return out
}

// Both 5m differences end at the named timestamp. A positive offset
// means the return ends later than the gamma difference.
func (s *Series) lags() []Lag {
	var out []Lag
	for _, offset := range []int{-240, -60, -30, -15, -5, 0, 5, 15, 30, 60, 240} {
		var x, y []float64
		for i := 5; i < len(s.rows); i += 5 {
			if s.rows[i].run < 6 || !s.valid(i+offset-5, 5) {
				continue
			}
			x = append(x, s.rows[i].gamma-s.rows[i-5].gamma)
			y = append(y, s.change(i+offset-5, 5))
		}
		out = append(out, Lag{offset, len(x), corr(x, y), corr(ranks(x), ranks(y))})
	}
	return out
}

func (s *Series) rolling(obs []Outcome, h int) []Rolling {
	var out []Rolling
	for d := 29; d >= 0; d-- {
		end := s.To.AddDate(0, 0, -d).UnixMilli()
		if end <= s.From.UnixMilli() {
			continue
		}
		var x, y []float64
		hit, n := 0, 0
		for _, o := range obs {
			if o.Time < end-7*86400000 || o.Time+int64(h)*60000 > end {
				continue
			}
			x = append(x, o.Gamma)
			y = append(y, o.Return)
			if o.Gamma != 0 {
				n++
				if o.Gamma*o.Return > 0 {
					hit++
				}
			}
		}
		r := Rolling{Time: end, N: len(x), IC: corr(x, y)}
		if n > 0 {
			rate := float64(hit) * 100 / float64(n)
			r.Hit = &rate
		}
		out = append(out, r)
	}
	return out
}
