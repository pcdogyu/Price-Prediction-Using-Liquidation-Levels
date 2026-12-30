package app

import (
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"testing"
)

func TestGEXIntervalsAndGaps(t *testing.T) {
	const min = domain.GEXMinuteMS
	var data []domain.GEXMinute
	for i := int64(0); i < 60; i++ {
		a, b, c, d := float64(i), float64(i+1), 3., 2.
		data = append(data, domain.GEXMinute{Start: i * min, Open: &a, Close: &b, OI: &d, Call: &c, Put: &d})
	}
	for _, n := range []int64{1, 5, 15, 30, 60} {
		for _, tc := range []struct {
			metric, sign string
			want         float64
		}{{"net", "", 1}, {"oi", "", 2}, {"trade", "call_put", 1}, {"trade", "taker", 5}} {
			q := GEXQuery{Step: n * min, Metric: tc.metric, Sign: tc.sign}
			bars := gexBars(data, q, 0, 60*min, 60*min)
			if int64(len(bars)) != 60/n {
				t.Fatal(len(bars))
			}
			for _, bar := range bars {
				if bar.Value == nil || *bar.Value != tc.want*float64(n) || bar.State != "ok" {
					t.Fatal(bar)
				}
			}
		}
	}
	q := GEXQuery{Metric: "oi", Step: 5 * min}
	data[2].OI = nil
	bars := gexBars(data, q, 0, 10*min, 8*min)
	if bars[0].Value != nil || bars[0].State != "gap" || bars[1].State != "building" || *bars[1].Value != 6 {
		t.Fatal(bars)
	}
}
