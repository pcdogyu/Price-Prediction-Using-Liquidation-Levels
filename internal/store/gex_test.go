package store

import (
	"context"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"path/filepath"
	"testing"
	"time"
)

func TestGEXHistoryAndCheckpoint(t *testing.T) {
	for _, split := range []bool{true, false} {
		dir := t.TempDir()
		path := filepath.Join(dir, "all.db")
		options := ""
		if split {
			options = filepath.Join(dir, "opts.db")
		}
		open := func() *Store {
			st, err := OpenWithMarketAndAlertsAndOptionsDatabase(path, "", "", options)
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		st := open()
		ctx := context.Background()
		zero := 0.
		m := domain.GEXMinute{Symbol: "BTCUSDT", Start: 60000, Call: &zero, Put: &zero}
		base := domain.GEXBaseline{At: 120000, Net: 123.4}
		if err := st.SaveGEX(ctx, m, base); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveGEX(ctx, m, base); err != nil {
			t.Fatal(err)
		}
		st.Close()
		st = open()
		prev, err := st.GEXBaseline(ctx, m.Symbol)
		if err != nil || prev.Net != base.Net {
			t.Fatal(prev, err)
		}
		data, err := st.GEXMinutes(ctx, m.Symbol, 60000, 120000)
		if err != nil || len(data) != 1 || data[0].Call == nil || *data[0].Call != 0 || data[0].OI != nil {
			t.Fatal(err, data)
		}
		if err := st.InvalidateGEXTrade(ctx, m.Symbol, m.Start); err != nil {
			t.Fatal(err)
		}
		data, err = st.GEXMinutes(ctx, m.Symbol, 60000, 120000)
		if err != nil || data[0].Call != nil {
			t.Fatal(err, data)
		}
		if _, err = st.CleanupOptionGamma(ctx, time.Now()); err != nil {
			t.Fatal(err)
		}
		if first, _, err := st.GEXBounds(ctx, m.Symbol); err != nil || first != 0 {
			t.Fatal(first, err)
		}
		st.Close()
	}
}
