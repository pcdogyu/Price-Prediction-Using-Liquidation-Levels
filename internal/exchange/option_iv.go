package exchange

import (
	"math"
	"time"
)

// Interpolate ATM total variance, never extrapolate across missing maturities.
func atmIV24h(spot float64, rows []OptionExposure, at time.Time) *float64 {
	if spot <= 0 || !finite(spot) {
		return nil
	}
	type quote struct {
		strike, sum float64
		count       int
	}
	byExpiry := map[int64]quote{}
	for _, r := range rows {
		k, expiry := f(r.Contract.Strike), r.Contract.Expiry
		if r.IV == nil || !finite(*r.IV) || *r.IV <= 0 || !finite(k) || k <= 0 || math.Abs(k-spot) > spot*.05 ||
			expiry <= at.UnixMilli() || expiry > at.Add(48*time.Hour).UnixMilli() {
			continue
		}
		q := byExpiry[expiry]
		if q.count == 0 || math.Abs(k-spot) < math.Abs(q.strike-spot) ||
			(math.Abs(k-spot) == math.Abs(q.strike-spot) && k < q.strike) {
			q = quote{strike: k}
		}
		if q.strike == k {
			q.sum += *r.IV
			q.count++
			byExpiry[expiry] = q
		}
	}
	target := at.Add(24 * time.Hour).UnixMilli()
	var lo, hi int64
	for t := range byExpiry {
		if t <= target && t > lo {
			lo = t
		}
		if t >= target && (hi == 0 || t < hi) {
			hi = t
		}
	}
	if lo == 0 || hi == 0 {
		return nil
	}
	iv := func(t int64) float64 { return byExpiry[t].sum / float64(byExpiry[t].count) }
	v := iv(lo)
	if lo != hi {
		days := func(t int64) float64 { return float64(t-at.UnixMilli()) / float64((24 * time.Hour).Milliseconds()) }
		w := float64(target-lo) / float64(hi-lo)
		v = math.Sqrt((1-w)*days(lo)*v*v + w*days(hi)*iv(hi)*iv(hi))
	}
	if !finite(v) || v <= 0 {
		return nil
	}
	return &v
}
