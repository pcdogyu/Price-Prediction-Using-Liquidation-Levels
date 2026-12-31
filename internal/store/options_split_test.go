package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	_ "modernc.org/sqlite"
)

func TestStatsBackfillIsSeparateFromLiveAndPaperHistory(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenWithMarketAndAlertsAndOptionsDatabase(filepath.Join(dir, "main.db"), "", "", filepath.Join(dir, "options.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := time.UnixMilli(1_700_000_000_000).UTC()
	ts := at.UnixMilli()
	if _, err = s.options().ExecContext(ctx, `INSERT INTO gamma_stats_backfill(symbol,ts,available_ts,gamma,origin) VALUES
	('ETHUSDT',?,?,0,'mm_chain80'),('BTCUSDT',?,NULL,-0.2,'mm_deribit')`, ts, ts+4000, ts); err != nil {
		t.Fatal(err)
	}
	if _, err = s.options().ExecContext(ctx, `INSERT INTO gamma_stats_backfill VALUES('BTCUSDT',?,NULL,1.01,'mm_deribit')`, ts+1); err == nil {
		t.Fatal("invalid Gamma accepted")
	}
	end := at.Add(time.Minute)
	for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
		obs, err := s.GammaStatsObservations(ctx, sym, at, end)
		if err != nil || len(obs) != 1 || obs[0].Estimated != (sym == "BTCUSDT") || !obs[0].Time.Equal(at) {
			t.Fatal(obs, err)
		}
		if sym == "ETHUSDT" && (obs[0].Backfill != "mm_chain80" || obs[0].Value != 0 || obs[0].Available.UnixMilli() != ts+4000) {
			t.Fatal(obs)
		}
		if paper, err := s.GammaObservations(ctx, sym, domain.DeribitGammaSource, at, end); err != nil || len(paper) != 0 {
			t.Fatal(paper, err)
		}
		if native, err := s.OptionGammaHistory(ctx, sym, at, end); err != nil || len(native) != 0 {
			t.Fatal(native, err)
		}
	}
	if report, err := s.CleanupOptionGamma(ctx, at.Add(366*24*time.Hour)); err != nil || report.Expired != 2 {
		t.Fatal(report, err)
	}
}

func TestGammaSnapshotBeforeLegacyAvailability(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	const insert = `INSERT INTO gamma_flip_history(symbol,ts,payload) VALUES
		('BTCUSDT',?, '{"time":"2026-12-01T10:00:00Z","state":"ok","gamma_value":42}'),
		('BTCUSDT',?, '{"time":"2026-12-01T10:05:00Z","state":"ok","gamma_value":null}')`
	if _, err := st.options().ExecContext(ctx, insert, at.UnixMilli(), at.Add(5*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// At 10:06 the 10:05 legacy sample was not known yet. Once available,
	// the null value must neither become neutral nor reuse the previous sign.
	g, err := st.GammaSnapshotBefore(ctx, "BTCUSDT", at.Add(6*time.Minute))
	if err != nil || g.State != "ok" || g.GammaValue != 42 {
		t.Fatal(g, err)
	}
	g, err = st.GammaSnapshotBefore(ctx, "BTCUSDT", at.Add(8*time.Minute))
	if err != nil || g.State != "unavailable" {
		t.Fatal(g, err)
	}
}

func TestOpenWithOptionsDatabaseRoutesGammaWrites(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "liquidation.db")
	optionsPath := filepath.Join(dir, "options.db")
	st, err := OpenWithMarketAndAlertsAndOptionsDatabase(mainPath, "", "", optionsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	flip := 65000.0
	if err := st.SaveGamma(ctx, domain.GammaView{Symbol: "BTCUSDT", State: "ok", Time: time.UnixMilli(1_700_000_000_000).UTC(), SpotPrice: 64000, NetGEXUSD: 12.5, GammaFlip: &flip, FlipState: "ok"}); err != nil {
		t.Fatal(err)
	}
	value := 0.25
	if err := st.SaveOptionGamma(ctx, domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", Time: time.UnixMilli(1_700_000_000_000).UTC(), Gamma: &value, Contracts: 80, State: "ok"}); err != nil {
		t.Fatal(err)
	}

	mainDB, err := sql.Open("sqlite", mainPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer mainDB.Close()
	optionsDB, err := sql.Open("sqlite", optionsPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer optionsDB.Close()
	for _, table := range []string{"gamma_latest", "gamma_flip_history", "deribit_gamma_history"} {
		var mainCount, optionsCount int
		if err := mainDB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&mainCount); err != nil {
			t.Fatal(err)
		}
		if err := optionsDB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&optionsCount); err != nil {
			t.Fatal(err)
		}
		if mainCount != 0 || optionsCount != 1 {
			t.Fatalf("table %s main=%d options=%d", table, mainCount, optionsCount)
		}
	}
	var authTables int
	if err := mainDB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='auth_users'").Scan(&authTables); err != nil {
		t.Fatal(err)
	}
	if authTables != 1 {
		t.Fatal("unified database schema must remain available")
	}
}
