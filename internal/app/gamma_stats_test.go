package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestGammaStatsMarketMaker(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st}
	// SaveGamma records the actual write time as the collection end. Use
	// a future delivery to test both sides of the cutoff at any hour.
	now := time.Now().UTC().Truncate(time.Minute)
	cut := now.Truncate(24 * time.Hour).Add(32 * time.Hour) // tomorrow at 08:00 UTC
	save := func(symbol, state string, at time.Time, net float64) {
		t.Helper()
		if err := st.SaveGamma(ctx, domain.GammaView{Symbol: symbol, Time: at, State: state, NetGEXUSD: net}); err != nil {
			t.Fatal(err)
		}
	}
	save("BTCUSDT", "ok", now.Add(-time.Minute), 100)
	save("BTCUSDT", "ok", cut.Add(-time.Minute), 20)
	save("BTCUSDT", "ok", cut, -5)
	save("ETHUSDT", "ok", cut, 10)
	save("BTCUSDT", "ok", cut.Add(16*time.Minute), 0)
	save("BTCUSDT", "partial", cut.Add(17*time.Minute), 30)
	for _, tc := range []struct {
		name, src, dst, state string
		to                    time.Time
		net                   float64
	}{
		{"not yet collected", "BTC", "BTC", "unavailable", now, 0},
		{"pre-delivery", "BTC", "BTC", "stale", cut, 0},
		{"negative at age limit", "BTC", "ETH", "ok", cut.Add(15 * time.Minute), -5},
		{"use source not price asset", "ETH", "BTC", "ok", cut.Add(15 * time.Minute), 10},
		{"expired", "BTC", "BTC", "stale", cut.Add(16 * time.Minute), 0},
		{"measured zero", "BTC", "BTC", "ok", cut.Add(17 * time.Minute), 0},
		{"partial supersedes complete", "BTC", "BTC", "partial", cut.Add(18 * time.Minute), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := s.GammaStatistics(ctx, tc.src, tc.dst, tc.to.Add(-time.Hour), tc.to, 60)
			if err != nil {
				t.Fatal(err)
			}
			g := r.MarketMaker
			if g.State != tc.state || (g.NetGEXUSD != nil) != (tc.state == "ok") ||
				(g.NetGEXUSD != nil && *g.NetGEXUSD != tc.net) || r.Current != nil {
				t.Fatalf("market maker %+v, Deribit %v", g, r.Current)
			}
		})
	}
}
