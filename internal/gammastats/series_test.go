package gammastats

import (
	"encoding/json"
	"math"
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
	if math.Abs(r.Base.Mean-2) > 1e-9 || math.Abs(r.Base.Range-8) > 1e-9 || r.Base.RV <= 0 || r.Heat[5][0].N != 1 {
		t.Fatal(r.Base)
	}
	if r.Curve[12].NUp != 1 || *r.Curve[12].Up != 0 || r.Curve[12].Down != nil {
		t.Fatal(r.Curve[12])
	}
	if _, err := json.Marshal(r); err != nil {
		t.Fatal(err)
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
	if r.Count != 2 || r.First != s.at(2) || r.Last != s.at(3) || r.Removed != 1 || r.Estimated != 1 || r.Current != nil || r.Base.N != 0 || r.Line[1].Gamma != 0 {
		t.Fatal(r.Line)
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
	if r.Joint[1].N != 12 || r.Joint[3].N != 12 || r.Base.Up != 50 || r.Base.N != 24 || r.CurrentBin != 3 || *r.Delta != 0 || r.Matrix[3][2].N != 11 {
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
