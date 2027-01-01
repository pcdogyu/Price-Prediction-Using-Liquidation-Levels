package gammastats

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func sample(n int) *Series {
	t := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	s := New(t, t.Add(time.Duration(n)*time.Minute), "BTC", "ETH")
	for i := range s.rows {
		at := t.Add(time.Duration(i) * time.Minute)
		s.AddGamma([]domain.GammaObservation{{Time: at.Add(-time.Minute), Available: at.Add(-time.Second), Value: .2}}, false)
		s.AddCandles([]domain.Candle{{Time: at, Open: 100, High: 105, Low: 97, Close: 102}})
	}
	return s
}

func TestAlignmentAndMissingSamples(t *testing.T) {
	s := sample(16)
	s.rows[2].open = 0
	s.rows[4].has = false
	s.rows[5].gamma = -.5
	s.rows[6].gamma = 0
	s.rows[7].gamma = .7
	s.rows[8].gamma = -.3
	s.rows[9].gamma = -.3
	s.rows[15].gamma = -.1
	r := s.Analyze(5)
	// First complete window starts at 3. No crossing through the missing
	// minute 4. True zero bridges signs, then suppress overlapping events.
	if r.Base.N != 2 || len(r.Events) != 1 || !r.Events[0].Up || r.Events[0].Time != s.at(7) || r.Delta != nil {
		t.Fatalf("base=%+v events=%+v", r.Base, r.Events)
	}
	if math.Abs(r.Base.Mean-2) > 1e-9 || math.Abs(r.Base.Range-8) > 1e-9 || r.Base.RV <= 0 || r.Heat[11][0].N != 1 {
		t.Fatal(r.Base)
	}
	for step, grid := range r.Volatility {
		prob := r.OtherGrids[step]
		if step == "0.05" {
			prob = &r.ProbabilityGrid
		}
		total := 0
		for i, v := range grid.Rows {
			total += v.N
			if v != prob.Heat[i][0].Volatility {
				t.Fatalf("%s grid differs from heatmap at %d", step, i)
			}
		}
		if total != r.Base.N {
			t.Fatalf("%s grid: %d samples, want %d", step, total, r.Base.N)
		}
	}
	if r.Curve[12].NUp != 1 || *r.Curve[12].Up != 0 || r.Curve[12].Down != nil {
		t.Fatal(r.Curve[12])
	}
	if _, err := json.Marshal(r); err != nil {
		t.Fatal(err)
	}
}

func TestVolatilityGrids(t *testing.T) {
	samples := []Outcome{
		{Gamma: -1}, {Gamma: -.4}, {Gamma: -.2}, {Gamma: -.05},
		{Gamma: 0, High: .5, RV: 1}, {Gamma: .025, High: .5, Low: -.5, RV: 2},
		{Gamma: .049, High: 1, Low: -1, RV: 3},
		{Gamma: .05, High: 3}, {Gamma: .15}, {Gamma: .2}, {Gamma: 1},
	}
	grids := make(map[string]VolatilityGrid)
	for step, grid := range probabilityGrids(nil) {
		grid.fillColumn(grid.Heat, 0, samples, samples)
		grids[step] = grid.volatility(0)
	}
	for step, count := range map[string]int{"0.025": 22, "0.05": 14, "0.10": 10, "0.20": 8} {
		g := grids[step]
		if len(g.Rows) != count || len(g.Levels) != count-1 || !slices.IsSorted(g.Levels) {
			t.Fatalf("bad %s grid: %v", step, g.Levels)
		}
	}
	g := grids["0.05"]
	if !slices.Equal(g.Levels, []float64{-.4, -.3, -.2, -.15, -.1, -.05, 0, .05, .1, .15, .2, .3, .4}) {
		t.Fatal(g.Levels)
	}
	for i, n := range []int{1, 1, 0, 1, 0, 0, 1, 3, 1, 0, 1, 1, 0, 1} {
		if g.Rows[i].N != n {
			t.Fatalf("bin %d: got %d want %d", i, g.Rows[i].N, n)
		}
	}
	v := g.Rows[7]
	if math.Abs(v.Range-3.5/3) > 1e-10 || v.RV != 2 || v.Above != [3]float64{200.0 / 3, 100.0 / 3, 0} ||
		g.Rows[8].Above[2] != 100 || grids["0.025"].Rows[12].N != 2 {
		t.Fatal(g.Rows)
	}
}

func TestProbabilityGridResolutions(t *testing.T) {
	s := sample(240)
	for i := range s.rows {
		s.rows[i].gamma = []float64{-.05, 0, .025, .05}[i/60]
		if i >= 180 {
			s.rows[i].close = 99
		}
	}
	r := s.Analyze(60)
	if len(r.OtherGrids) != 3 || len(r.Heat) != 14 || r.CurrentBin != 8 || r.Heat[7][3].N != 2 || r.Heat[8][3].Up != 0 {
		t.Fatal("incorrect default grid", r.CurrentBin, r.Levels)
	}
	if r.OtherGrids["0.025"].Heat[12][3].N != 1 || r.OtherGrids["0.20"].Heat[4][3].N != 3 {
		t.Fatal("fine and coarse grids did not regroup raw samples")
	}
	for step, want := range map[string]struct{ rows, cols, plus50, plus25 int }{
		"0.025": {22, 18, 11, 10},
		"0.05":  {14, 10, 6, 5},
		"0.10":  {10, 6, 3, 3},
		"0.20":  {8, 4, 2, 2},
	} {
		grid := r.OtherGrids[step]
		if step == "0.05" {
			grid = &r.ProbabilityGrid
		}
		if len(grid.Heat) != want.rows || len(grid.Matrix) != want.rows || grid.CurrentBin != bin(.05, grid.Levels) {
			t.Fatalf("bad %s grid", step)
		}
		for j, h := range Horizons {
			n := 0
			for _, row := range grid.Heat {
				n += row[j].N
			}
			if n != 240/h {
				t.Fatalf("%s %dm: %d samples", step, h, n)
			}
		}
		// Entry zero has no prior 15 minutes. The other changes are
		// +0.05, +0.025, +0.025 and share the same two-up, one-down base.
		cols := want.cols
		if len(grid.Changes) != cols-1 || grid.Changes[0] != -.2 || grid.Changes[cols-2] != .2 {
			t.Fatalf("%s change edges: %v", step, grid.Changes)
		}
		totals := make([]int, cols)
		for _, row := range grid.Matrix {
			if len(row) != cols {
				t.Fatalf("%s: %d columns", step, len(row))
			}
			for j, cell := range row {
				totals[j] += cell.N
				if cell.N > 0 && (cell.Baseline == nil || math.Abs(*cell.Baseline-200.0/3) > 1e-9) {
					t.Fatalf("%s change column %d: %+v", step, j, cell)
				}
			}
		}
		expected := make([]int, cols)
		expected[want.plus50]++
		expected[want.plus25] += 2
		if !slices.Equal(totals, expected) {
			t.Fatalf("%s matrix counts: %v want %v", step, totals, expected)
		}
	}
}

func TestMatrixChangeEdges(t *testing.T) {
	s := sample(6 * 60)
	// A shared current Gamma puts all five eligible samples in one row.
	for i, prior := range []float64{.4, .35, .2, .1, -.05} {
		s.rows[(i+1)*60-15].gamma = prior
		s.rows[(i+1)*60].gamma = .15
	}
	s.rows[344].gamma = .1
	s.rows[359].gamma = .15
	r := s.Analyze(60)
	if r.Delta == nil || *r.Delta != .05 || !slices.Equal(r.Changes, []float64{-.2, -.15, -.1, -.05, 0, .05, .1, .15, .2}) {
		t.Fatal(r.Delta, r.Changes)
	}
	for i, n := range []int{1, 1, 0, 0, 1, 0, 1, 0, 0, 1} {
		if v := r.Matrix[r.CurrentBin][i]; v.N != n {
			t.Fatalf("column %d: got %d want %d", i, v.N, n)
		}
	}
}

func TestObservationDelayExclusionAndStaleness(t *testing.T) {
	s := sample(12)
	clear(s.rows)
	s.AddGamma([]domain.GammaObservation{
		{Time: s.From, Available: s.From.Add(80 * time.Second), Value: .1},
		{Time: s.From, Estimated: true, Value: 0},
		{Time: s.From.Add(3 * time.Minute), Value: .4, CombinedBTC: true},
	}, false)
	r := s.Analyze(5)
	if r.Count != 2 || r.First != s.at(2) || r.Last != s.at(3) || r.Removed != 1 || r.Estimated != 1 || r.Current != nil || r.Base.N != 0 || r.Line[1].Gamma == nil || *r.Line[1].Gamma != 0 {
		t.Fatal(r.Line)
	}
}

func TestChartCrossingsUseAllMeasuredMinutes(t *testing.T) {
	s := sample(20)
	// Touch zero without crossing, then cross down through two real zeros.
	s.rows[1].gamma = 0
	s.rows[3].gamma, s.rows[4].gamma, s.rows[5].gamma = 0, 0, -.1
	s.rows[6].gamma, s.rows[6].open = .1, 0
	s.rows[7].gamma, s.rows[7].open = -.2, 103
	s.rows[8].has = false
	s.AddGamma([]domain.GammaObservation{{Time: s.From.Add(7 * time.Minute), Value: .2, CombinedBTC: true}}, false)
	s.rows[19].gamma = -.1
	r := s.Analyze(5)
	want := map[int]int{5: -1, 6: 1, 7: -1, 19: -1}
	for i, p := range r.Line {
		if p.Crossing != want[i] {
			t.Fatalf("minute %d: crossing %d, want %d", i, p.Crossing, want[i])
		}
	}
	if r.Line[6].Price != nil || r.Line[7].Price == nil || *r.Line[7].Price != 103 {
		t.Fatal("crossing price must be the open of the same minute or missing")
	}
	if len(r.Events) != 1 || r.Events[0].Time != s.at(7) || r.Events[0].Up {
		t.Fatal("chart markers changed the statistical event filter", r.Events)
	}
}

func TestChartCrossingsSurviveSamplingAndCooldown(t *testing.T) {
	s := sample(2880)
	s.Source = "ETH"
	s.rows[18].gamma, s.rows[18].open = -.1, 98
	s.rows[19].open = 103
	s.rows[23].has = false
	s.rows[24].gamma = -.1
	r := s.Analyze(60)
	var marked []Point
	for i, p := range r.Line {
		if p.Crossing != 0 {
			if i == 0 || r.Line[i-1].Time != p.Time-60000 || p.Interpolated {
				t.Fatalf("lost crossing context: %+v", p)
			}
			marked = append(marked, p)
		}
	}
	// The gap at 23 prevents a down-crossing at 24. The up-crossing at
	// 25 is real even though the statistical cooldown is still active.
	if len(marked) != 3 || marked[0].Time != s.at(18) || marked[0].Crossing != -1 || *marked[0].Price != 98 ||
		marked[1].Time != s.at(19) || marked[1].Crossing != 1 || *marked[1].Price != 103 ||
		marked[2].Time != s.at(25) || marked[2].Crossing != 1 || len(r.Events) != 1 {
		t.Fatal(marked, r.Events)
	}
}

func TestBTCMissingGammaKeepsPriceWithoutFilling(t *testing.T) {
	for _, target := range []string{"BTC", "ETH"} {
		s := sample(20)
		s.Target = target
		s.rows[4].has, s.rows[5].has = false, false
		s.rows[4].open, s.rows[5].open = 103, 0
		s.rows[6].gamma = 0
		r := s.Analyze(5)
		if r.Interpolated != 0 || r.Count != 18 || len(r.Line) != 20 || r.Line[4].Price == nil || *r.Line[4].Price != 103 || r.Line[5].Price != nil {
			t.Fatal("unexpected BTC coverage", target, r.Line)
		}
		for i, p := range r.Line {
			if p.Interpolated || (p.Gamma == nil) != (i == 4 || i == 5) || p.Gap != (i >= 4 && i <= 6) {
				t.Fatalf("BTC to %s minute %d: %+v", target, i, p)
			}
		}
		if *r.Line[6].Gamma != 0 {
			t.Fatal("measured zero was changed")
		}
	}
}

func TestETHOverlayInterpolatesGammaWithoutChangingStatistics(t *testing.T) {
	s := sample(30)
	s.Source, s.Target = "ETH", "BTC"
	for i := range s.rows {
		s.rows[i].has = i == 3 || i == 23
	}
	s.rows[3].gamma, s.rows[23].gamma = -.4, .4
	s.rows[13].open = 103
	s.rows[17].open = 0
	r := s.Analyze(5)
	if len(r.Line) != 21 || r.Interpolated != 19 || r.Line[0].Time != s.at(3) || r.Line[20].Time != s.at(23) {
		t.Fatalf("unexpected extent or extrapolation: %+v", r.Line)
	}
	for i, p := range r.Line {
		if p.Interpolated != (i > 0 && i < 20) || p.Gap != (i > 0) || p.Gamma == nil || math.Abs(*p.Gamma-(-.4+.04*float64(i))) > 1e-12 {
			t.Fatalf("minute %d: %+v", i, p)
		}
	}
	if p := r.Line[10].Price; p == nil || *p != 103 || r.Line[14].Price != nil {
		t.Fatal("overlay must use the actual candle or leave price empty")
	}
	if r.Count != 2 || r.Paired != 0 || r.Base.N != 2 || r.Current != nil || r.Delta != nil || len(r.Events) != 0 || s.rows[13].has {
		t.Fatal("interpolated values entered the statistical grid")
	}
	for _, lag := range r.Lags {
		if lag.N != 0 {
			t.Fatal("interpolated Gamma used for lag", lag)
		}
	}
}

func TestLegacyBTCExcludedFromChartAndStatistics(t *testing.T) {
	s := sample(20)
	for i := range s.rows {
		s.rows[i].has = false
	}
	add := func(i int, v float64, legacy, peer bool) {
		s.AddGamma([]domain.GammaObservation{{Time: s.From.Add(time.Duration(i-1) * time.Minute), Value: v, CombinedBTC: legacy}}, peer)
	}
	add(0, math.NaN(), true, false)
	add(1, -.2, true, false)
	add(2, 2, true, false)
	add(3, .4, true, false)
	r := s.Analyze(5)
	if r.Count != 0 || r.Current != nil || r.Base.N != 0 || r.Removed != 4 || r.Interpolated != 0 || len(r.Line) != 0 {
		t.Fatal(r.Count, r.Removed, r.Line)
	}
	add(1, -.1, false, false)
	add(1, .7, true, false)
	add(1, .7, true, true)
	add(4, .1, false, false)
	r = s.Analyze(5)
	if r.Count != 2 || r.Paired != 0 || len(r.Line) != 4 || *r.Line[0].Gamma != -.1 || len(r.Events) != 0 {
		t.Fatal("legacy overrode a measurement or was counted", r.Line)
	}
	if r.Line[2].Gamma != nil || r.Line[2].Price == nil || r.Line[3].Crossing != 0 || *r.Line[3].Gamma != .1 {
		t.Fatal("legacy bridged a gap or created a crossing", r.Line)
	}
}

func TestStatsBackfillUsesAvailableMinuteAndNeverReplacesNative(t *testing.T) {
	s := sample(18)
	clear(s.rows)
	normal := domain.GammaObservation{Time: s.From, Available: s.From.Add(50 * time.Second), Value: .4}
	fill := domain.GammaObservation{Time: s.From.Add(10 * time.Second), Available: s.From.Add(45 * time.Second), Value: -.2, Backfill: "mm_deribit"}
	for _, peer := range []bool{false, true} {
		s.AddGamma([]domain.GammaObservation{fill}, peer)
		s.AddGamma([]domain.GammaObservation{normal}, peer)
		s.AddGamma([]domain.GammaObservation{fill}, peer)
	}
	legacy := domain.GammaObservation{Time: s.From.Add(time.Minute), Value: -.3, CombinedBTC: true}
	recomputed := domain.GammaObservation{Time: s.From.Add(55 * time.Second), Available: s.From.Add(64 * time.Second), Value: 0, Backfill: "mm_chain80"}
	delayed := domain.GammaObservation{Time: s.From.Add(35 * time.Second), Estimated: true, Value: .6, Backfill: "mm_deribit"}
	s.AddGamma([]domain.GammaObservation{legacy, recomputed, delayed}, false)
	s.AddGamma([]domain.GammaObservation{recomputed}, true)
	r := s.Analyze(5)
	if r.Count != 3 || r.Backfilled != 2 || r.Recomputed != 1 || r.Removed != 1 || r.Estimated != 1 || r.Paired != 2 || r.Interpolated != 0 || r.Last != s.at(4) {
		t.Fatal(r.Count, r.Backfilled, r.Recomputed, r.Line)
	}
	if s.rows[1].peer != .4 || r.Line[0].Backfill != "" || *r.Line[0].Gamma != .4 || *r.Line[1].Gamma != 0 || r.Line[1].Backfill != "mm_chain80" || r.Line[2].Backfill != "" || r.Line[2].Gamma != nil || r.Line[3].Backfill != "mm_deribit" {
		t.Fatal(r.Line)
	}
}

func TestBTCOverlayPreservesMissingMinutesAfterSampling(t *testing.T) {
	s := sample(2400) // Two minutes per chart bucket.
	s.rows[2].has = false
	s.rows[4].backfill = "mm_deribit"
	s.rows[5].has = false
	s.rows[6], s.rows[7] = minute{open: 101}, minute{open: 102}
	r := s.Analyze(60)
	if len(r.Line) != 1200 || r.Interpolated != 0 {
		t.Fatal(len(r.Line), r.Interpolated)
	}
	if !r.Line[1].Gap || r.Line[2].Gap || r.Line[2].Time != s.at(4) || r.Line[2].Backfill != "mm_deribit" {
		t.Fatal("gap or measurement lost", r.Line[:5])
	}
	if p := r.Line[3]; p.Gamma != nil || p.Price == nil || *p.Price != 102 || !r.Line[4].Gap {
		t.Fatal("missing bucket", p)
	}
}

func TestETHOverlayRetainsArchiveSamplesAndFillsLongGap(t *testing.T) {
	s := sample(7 * 1440)
	s.Source = "ETH"
	for i := range s.rows {
		s.rows[i].has = i%30 == 0 && (i <= 480 || i >= 1230)
		s.rows[i].gamma = float64(i) / 11000
	}
	r := s.Analyze(60)
	if len(r.Line) > 1200 || r.Interpolated+r.Count != len(s.rows)-29 {
		t.Fatal(len(r.Line), r.Interpolated, r.Count)
	}
	seen := 0
	for i, p := range r.Line {
		minute := int((p.Time - r.From) / 60000)
		if !p.Interpolated {
			seen++
		}
		if p.Price == nil || p.Gamma == nil || math.Abs(*p.Gamma-float64(minute)/11000) > 1e-12 || p.Gap != (i > 0) ||
			(i > 0 && (p.Time <= r.Line[i-1].Time || p.Time-r.Line[i-1].Time > 18*60000)) {
			t.Fatalf("point %d: %+v", i, p)
		}
	}
	if seen != r.Count {
		t.Fatal("lost archive measurements", seen, r.Count)
	}
}

func TestDualAndHorizons(t *testing.T) {
	s := sample(1440)
	for i := range s.rows {
		s.rows[i].peer = -.3
		s.rows[i].paired = true
		if i >= 720 {
			s.rows[i].gamma = -.2
			s.rows[i].close = 99
		}
	}
	r := s.Analyze(60)
	if r.Joint[1].N != 12 || r.Joint[3].N != 12 || r.Base.Up != 50 || r.Base.N != 24 || r.CurrentBin != 3 || *r.Delta != 0 || r.Matrix[3][5].N != 11 {
		t.Fatal(r.Joint, r.Base, r.Matrix[3])
	}
	for j, h := range Horizons {
		total := 0
		for _, row := range r.Heat {
			total += row[j].N
		}
		if total != 1440/h {
			t.Fatal(h, total)
		}
	}
	if len(r.Rolling) != 1 || *r.Rolling[0].Hit != 100 || *r.Rolling[0].IC < .999 {
		t.Fatal(r.Rolling)
	}
	if len(r.Cross[1].CI) != 0 {
		t.Fatal("small sample produced confidence interval")
	}
}
func TestDayBlocksRanksAndLagDirection(t *testing.T) {
	var group, base []Outcome
	for i := range 20 {
		o := Outcome{Time: int64(i) * 86400000, Return: 1}
		if i%4 == 0 {
			o.Return = -1
		}
		group = append(group, o)
		base = append(base, o, Outcome{Time: o.Time, Return: -1})
	}
	a := summarize(group, base)
	if a.Days != 20 || a.Up != 75 || *a.Lift != 37.5 || len(a.LiftCI) != 2 || a.LiftCI[0] <= 0 || a.CI[0] >= 75 || a.CI[1] <= 75 {
		t.Fatal(a)
	}
	rr := ranks([]float64{4, 2, 2, 9})
	if rr[1] != .5 || rr[2] != .5 || rr[0] != 2 {
		t.Fatal(rr)
	}
	s := sample(120)
	for i := range s.rows {
		s.rows[i].gamma = math.Sin(float64(i)) * .3
		if i >= 5 && i+4 < len(s.rows) {
			s.rows[i+4].close = 100 + s.rows[i].gamma - s.rows[i-5].gamma
		}
	}
	r := s.Analyze(5)
	for _, l := range r.Lags {
		if l.Offset == 5 && (l.N != 23 || l.Pearson == nil || *l.Pearson < .999 || *l.Spearman < .999) {
			t.Fatal(l)
		}
	}
}
