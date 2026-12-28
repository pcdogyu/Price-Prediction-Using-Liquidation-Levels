package store

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestMetricStorageFrame(t *testing.T) {
	// Produced by deploy/migrate-market.py using the shared v1 dictionary.
	blob, err := hex.DecodeString("01787d6d066d62abc666107e9b9103cac8d4c458cfd0c8d8c4d4cc1c3da40df40c40c0a2160076f31b8c")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"symbol":"ETHUSDT","time":"2026-10-10T00:00:00Z","mark_price":2543.1234567,"funding_rate":0.000008}`)
	got, err := decodeMetric(blob)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("migration format: %q %v", got, err)
	}
	for i := 0; i < 3; i++ {
		compressed, err := encodeMetric(raw)
		if err != nil || len(compressed) >= len(raw) {
			t.Fatalf("compression: %d %v", len(compressed), err)
		}
		got, err = decodeMetric(compressed)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("round trip", err)
		}
	}
	blob[len(blob)-1] ^= 1
	if _, err = decodeMetric(blob); err == nil {
		t.Fatal("accepted bad checksum")
	}
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	now := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	if _, err = st.db.Exec("INSERT INTO market_metrics VALUES(?,?,?)", "ETHUSDT", now.UnixMilli(), raw); err != nil {
		t.Fatal(err)
	}
	v := 0.123456789
	for _, metric := range []domain.MarketMetric{{Symbol: "ETHUSDT", Time: now, OIUSD: &v}, {Symbol: "ETHUSDT", Time: now, Change24h: &v}} {
		if err = st.SaveMarketMetric(ctx, metric); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.MarketMetrics(ctx, "ETHUSDT", now, now.Add(time.Minute))
	if err != nil || len(rows) != 1 || *rows[0].OIUSD != v || *rows[0].MarkPrice != 2543.1234567 || *rows[0].Change24h != v {
		t.Fatal(rows, err)
	}
}

func TestLiquidationSplitRouting(t *testing.T) {
	dir := t.TempDir()
	base, market, target := filepath.Join(dir, "base.db"), filepath.Join(dir, "market.db"), filepath.Join(dir, "liquidations.db")
	exec := func(path, stmt string) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(market, "CREATE TABLE market_liquidation_split(generation TEXT);INSERT INTO market_liquidation_split VALUES('a')")
	if st, err := OpenWithMarketDatabase(base, market); err == nil {
		st.Close()
		t.Fatal("missing database accepted")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("missing database created")
	}
	exec(target, liquidationSchema+"CREATE TABLE liquidation_generation(generation TEXT);INSERT INTO liquidation_generation VALUES('b')")
	if st, err := OpenWithMarketDatabase(base, market); err == nil {
		st.Close()
		t.Fatal("wrong generation accepted")
	}
	exec(target, "UPDATE liquidation_generation SET generation='a'")
	st, err := OpenWithMarketDatabase(base, market)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, at := range []time.Time{now, now.AddDate(0, 0, -181)} {
		if err := st.InsertLiquidation(ctx, domain.LiquidationEvent{ID: at.String(), Exchange: "binance", Symbol: "ETHUSDT", PositionSide: "long", EventTime: at, ReceivedAt: at, NotionalUSD: 900000}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PruneBefore(ctx, now.AddDate(0, 0, -180)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.market().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='liquidations'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := st.liquidations().QueryRow("SELECT COUNT(*) FROM liquidations").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	ro, err := OpenReadOnly(market)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	for _, s := range []*Store{st, ro} {
		q, err := s.QuantGlassLiquidations(ctx, "ETHUSDT", now)
		if err != nil || q.Long.Total30mUSD != 900000 {
			t.Fatal(q, err)
		}
	}
}
