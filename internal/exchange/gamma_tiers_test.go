package exchange

import (
	"math"
	"testing"
	"time"
)

func TestTierMinute(t *testing.T) {
	call, put := .002, .001
	for _, asset := range []string{"BTC", "ETH"} {
		cs := []gammaContract{
			{gammaName(asset+"_USDC", "P", 3000), 500, &put, ""},
			{gammaName(asset, "C", 3000), 450, &call, ""},
			{gammaName("SOL_USDC", "P", 3000), 900, &put, ""},
			{gammaName(asset, "P", 10), 0, &put, ""},
			{asset + "-1JAN20-30-C", 500, &call, ""},
		}
		for i := 1; i <= 350; i++ {
			cs = append(cs, gammaContract{gammaName(asset, "C", i), float64(i), &call, ""})
		}
		c, _ := gammaFixture(t, cs)
		p, e := c.TierMinute(t.Context(), asset, time.Now().UTC().Truncate(time.Minute))
		if e != nil {
			t.Fatal(e)
		}
		if len(p.Contracts) != 352 || p.IndexPrice != 42000 || len(p.Groups) != 3 {
			t.Fatal(len(p.Contracts), p.IndexPrice)
		}
		for i, n := range []int{80, 100, 120, 200, 53, 71, 88, 176, 352} {
			row := p.Groups["combined"][i]
			if row.Count != n || row.Calls != n-1 || row.Value == nil || math.Abs(*row.Value-(float64(n-1)*call-put)/(float64(n-1)*call+put)) > 1e-10 {
				t.Fatal(i, row)
			}
		}
		if *p.Groups["inverse"][0].Value != 1 || *p.Groups["usdc"][0].Value != -1 {
			t.Fatal("product leakage")
		}
	}
}
func TestTierMinuteRejectsMissingOrStale(t *testing.T) {
	g := .02
	for _, bad := range []string{"stale", "http", "rate"} {
		c, _ := gammaFixture(t, []gammaContract{{gammaName("BTC", "P", 100), 1, &g, ""}, {gammaName("BTC_USDC", "C", 100), 1, &g, bad}})
		if _, e := c.TierMinute(t.Context(), "BTC", time.Now().Truncate(time.Minute)); e == nil {
			t.Fatal(bad)
		}
	}
}
