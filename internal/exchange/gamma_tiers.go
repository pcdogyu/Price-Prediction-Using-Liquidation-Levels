package exchange

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// TierMinute uses its own client and deadline, independent of the Top 80 feed.
func (c *DeribitClient) TierMinute(ctx context.Context, asset string, slot time.Time) (domain.GammaTierMinute, error) {
	p := domain.GammaTierMinute{Symbol: asset + "USDT", Slot: slot}
	if asset != "BTC" && asset != "ETH" {
		return p, fmt.Errorf("unsupported asset")
	}
	oi := map[string]float64{}
	for _, currency := range []string{asset, "USDC"} {
		product := asset
		if currency == "USDC" {
			product += "_USDC"
		}
		var summaries []struct {
			Name string  `json:"instrument_name"`
			OI   float64 `json:"open_interest"`
		}
		if err := c.get(ctx, "get_book_summary_by_currency", url.Values{"currency": {currency}, "kind": {"option"}}, &summaries); err != nil {
			return p, err
		}
		n := len(oi)
		for _, s := range summaries {
			if _, ok := deribitOption(s.Name, product, slot); ok && s.OI > 0 {
				oi[s.Name] = s.OI
			}
		}
		if len(oi) == n {
			return p, fmt.Errorf("empty %s chain", product)
		}
	}
	names := make([]string, 0, len(oi))
	for name := range oi {
		names = append(names, name)
	}
	sort.Strings(names)
	var newest int64
	for batch := range slices.Chunk(names, 350) {
		cc, cancel := context.WithTimeout(ctx, 8*time.Second)
		ticks, err := c.tickerSnapshots(cc, batch)
		cancel()
		if err != nil {
			return p, err
		}
		for _, name := range batch {
			t := ticks[name]
			if t.Name != name || t.Greeks.Gamma == nil || t.Timestamp < slot.Add(-5*time.Second).UnixMilli() || t.Timestamp > time.Now().Add(5*time.Second).UnixMilli() {
				return p, fmt.Errorf("missing or stale tier ticker %s", name)
			}
			if t.IndexPrice > 0 && t.Timestamp > newest {
				p.IndexPrice = t.IndexPrice
				newest = t.Timestamp
			}
			p.Contracts = append(p.Contracts, domain.TierOption{Name: name, OI: oi[name], Gamma: *t.Greeks.Gamma, Timestamp: t.Timestamp})
		}
	}
	if p.IndexPrice <= 0 {
		return p, fmt.Errorf("missing index price for %s", asset)
	}
	if err := p.Rank(); err != nil {
		return p, err
	}
	p.ObservedAt = time.Now().UTC()
	return p, ctx.Err()
}
