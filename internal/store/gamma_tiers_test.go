package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"path/filepath"
	"testing"
	"time"
)

func TestGammaTierRetentionAndIsolation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st, err := OpenWithMarketAndAlertsAndOptionsDatabase(filepath.Join(dir, "main.db"), "", "", filepath.Join(dir, "options.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Minute)
	at := now.Add(-domain.OptionGammaMaxHours * time.Hour)
	p := domain.GammaTierMinute{Symbol: "BTCUSDT", IndexPrice: 42000, Contracts: []domain.TierOption{
		{Name: "BTC-1JAN30-50000-C", OI: 2, Gamma: .01}, {Name: "BTC_USDC-1JAN30-50000-P", OI: 3, Gamma: .03},
	}}
	if err = p.Rank(); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []time.Time{at.Add(-time.Minute), at, at} {
		p.Slot = slot
		p.ObservedAt = slot.Add(time.Second)
		if err = st.SaveGammaTiers(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err = st.PruneOptionGamma(ctx, now); err != nil {
		t.Fatal(err)
	}
	var n int
	var raw []byte
	if err = st.options().QueryRow("select count(*),payload from deribit_gamma_tiers").Scan(&n, &raw); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var got domain.GammaTierMinute
	if err = json.NewDecoder(z).Decode(&got); err != nil || !got.Slot.Equal(at) || len(got.Contracts) != 2 || len(got.Groups["combined"]) != 9 {
		t.Fatal(got, err)
	}
	if err = st.options().QueryRow("select count(*) from deribit_gamma_history").Scan(&n); err != nil || n != 0 {
		t.Fatal("strategy history changed", err)
	}
	p.Groups = nil
	if st.SaveGammaTiers(ctx, p) == nil {
		t.Fatal("incomplete minute saved")
	}
}
