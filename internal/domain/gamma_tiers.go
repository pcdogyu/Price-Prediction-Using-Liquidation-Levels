package domain

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// GammaTierMinute is a research snapshot. Never feed it to trading or alerts.
type GammaTierMinute struct {
	Symbol           string
	Slot, ObservedAt time.Time
	IndexPrice       float64
	Contracts        []TierOption
	Groups           map[string][]GammaTier
}

type TierOption struct {
	Name      string
	OI, Gamma float64
	Timestamp int64
}

type GammaTier struct {
	Label                   string
	Count, Calls            int
	OI, CallGamma, PutGamma float64
	Value                   *float64
}

// Rank by base-coin OI (equivalent to notional at one index price).
// Never average normalized values or deduplicate matching strikes across products.
func (p *GammaTierMinute) Rank() error {
	p.Groups = nil
	pools := map[string][]TierOption{}
	seen := make(map[string]bool, len(p.Contracts))
	base := strings.TrimSuffix(p.Symbol, "USDT")
	if (base != "BTC" && base != "ETH") || p.Symbol != base+"USDT" {
		return fmt.Errorf("invalid tier symbol")
	}
	for _, c := range p.Contracts {
		product, _, _ := strings.Cut(c.Name, "-")
		if seen[c.Name] || !(c.OI > 0) || !(c.Gamma >= 0) || math.IsInf(c.OI+c.Gamma, 0) || (!strings.HasSuffix(c.Name, "-C") && !strings.HasSuffix(c.Name, "-P")) {
			return fmt.Errorf("invalid tier contract %s", c.Name)
		}
		seen[c.Name] = true
		var group string
		switch product {
		case base:
			group = "inverse"
		case base + "_USDC":
			group = "usdc"
		default:
			return fmt.Errorf("unexpected tier product %s", product)
		}
		pools[group] = append(pools[group], c)
	}
	if len(pools["inverse"]) == 0 || len(pools["usdc"]) == 0 {
		return fmt.Errorf("missing tier product for %s", p.Symbol)
	}
	pools["combined"] = append([]TierOption(nil), p.Contracts...)
	groups := make(map[string][]GammaTier, 3)
	for key, rows := range pools {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].OI == rows[j].OI {
				return rows[i].Name < rows[j].Name
			}
			return rows[i].OI > rows[j].OI
		})
		for _, limit := range []int{80, 100, 120, 200, -15, -20, -25, -50, -100} {
			t := GammaTier{Label: fmt.Sprintf("Top %d", limit), Count: min(limit, len(rows))}
			if limit < 0 {
				t.Label = fmt.Sprintf("%d%%", -limit)
				t.Count = (-limit*len(rows) + 99) / 100
			}
			for _, c := range rows[:t.Count] {
				t.OI += c.OI
				if strings.HasSuffix(c.Name, "-C") {
					t.Calls++
					t.CallGamma += c.Gamma
				} else {
					t.PutGamma += c.Gamma
				}
			}
			if total := t.CallGamma + t.PutGamma; total > 0 {
				v := (t.CallGamma - t.PutGamma) / total
				t.Value = &v
			}
			groups[key] = append(groups[key], t)
		}
	}
	p.Groups = groups
	return nil
}
