package exchange

import (
	"math"
	"testing"
	"time"
)

func TestATMIV24h(t *testing.T) {
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	row := func(h int, k string, iv float64) OptionExposure {
		return OptionExposure{Contract: OptionContract{Strike: k, Expiry: now.Add(time.Duration(h) * time.Hour).UnixMilli()}, IV: &iv}
	}
	rows := []OptionExposure{row(12, "1600", .4), row(12, "1600", .6), row(12, "1580", .9), row(36, "1600", .7)}
	v := atmIV24h(1599, rows, now)
	if v == nil || math.Abs(*v-math.Sqrt(.25*.25+.75*.49)) > 1e-9 {
		t.Fatalf("wrong total variance interpolation %v", v)
	}
	if v = atmIV24h(1600, append(rows, row(24, "1600", .8)), now); v == nil || *v != .8 {
		t.Fatal("exact maturity")
	}
	if atmIV24h(1600, rows[:3], now) != nil || atmIV24h(2000, rows, now) != nil {
		t.Fatal("extrapolated IV without nearby contracts")
	}
}
