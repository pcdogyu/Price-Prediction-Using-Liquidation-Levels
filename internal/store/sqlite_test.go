package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/volumeprofile"
)

func TestUpsertCandlesAcrossBatchesPreservesMarketMetrics(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "candles.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	const symbol = "BTCUSDT"
	rows := make([]domain.Candle, candleUpsertBatchSize, candleUpsertBatchSize+2)
	for i := range rows {
		rows[i] = domain.Candle{Exchange: "binance", Symbol: symbol, Time: base.Add(time.Duration(i) * time.Minute), Close: 100}
	}
	rows[0].OpenInterestUSD = 1000
	rows[0].FundingRate = 0.001
	rows[0].LongShortRatio = 1.25
	rows = append(rows,
		domain.Candle{Exchange: "binance", Symbol: symbol, Time: base, Close: 101},
		domain.Candle{Exchange: "binance", Symbol: symbol, Time: base, Close: 102},
	)
	if err := s.UpsertCandles(ctx, rows); err != nil {
		t.Fatal(err)
	}
	got, err := s.Candles(ctx, symbol, base)
	if err != nil || len(got) != candleUpsertBatchSize {
		t.Fatalf("stored %d candles, err=%v", len(got), err)
	}
	if c := got[0]; c.Close != 102 || c.OpenInterestUSD != 1000 || c.FundingRate != 0.001 || c.LongShortRatio != 1.25 {
		t.Fatalf("unexpected candle after repeated updates: %+v", c)
	}
}

func TestRetentionIndexesAndBatchedCleanup(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "retention.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	targets := []struct {
		table, column, index string
	}{
		{"candles", "ts", "candles_retention_time"},
		{"predictions", "ts", "predictions_retention_time"},
		{"liquidations", "event_ts", "liquidations_retention_time"},
		{"volume_profile_snapshots", "ts", "volume_profile_snapshots_retention_time"},
		{"volume_profile_levels", "session_ts", "volume_profile_levels_retention_time"},
		{"volume_profile_cursors", "session_ts", "volume_profile_cursors_retention_time"},
		{"volume_archive_imports", "day", "volume_archive_imports_retention_day"},
		{"auth_sessions", "expires_ts", "auth_sessions_retention_expiry"},
		{"book_snapshots", "ts", "book_snapshots_retention_time"},
		{"wall_events", "ts", "wall_events_retention_time"},
		{"market_metrics", "ts", "market_metrics_retention_time"},
		{"deribit_gamma_history", "ts", "deribit_gamma_retention_time"},
	}
	for _, target := range targets {
		rows, queryErr := s.db.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT rowid FROM `+target.table+` WHERE `+target.column+`<? LIMIT ?`, 0, pruneBatchSize)
		if queryErr != nil {
			t.Fatal(queryErr)
		}
		var plan strings.Builder
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if queryErr = rows.Scan(&id, &parent, &unused, &detail); queryErr != nil {
				rows.Close()
				t.Fatal(queryErr)
			}
			plan.WriteString(detail)
		}
		if queryErr = rows.Close(); queryErr != nil {
			t.Fatal(queryErr)
		}
		if !strings.Contains(plan.String(), target.index) {
			t.Errorf("%s retention plan %q does not use %s", target.table, plan.String(), target.index)
		}
	}

	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(x) AS (SELECT 0 UNION ALL SELECT x+1 FROM n WHERE x<2500)
		INSERT INTO candles(exchange,symbol,ts) SELECT 'binance','BATCH',?+x FROM n`, base)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.PruneBefore(ctx, time.UnixMilli(base+2500)); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM candles WHERE symbol='BATCH'`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("batched cleanup left %d candles, want 1", remaining)
	}
}

func TestSQLiteUsesSingleConnectionAndNormalWalSync(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "connection-policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if stats := s.db.Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("max open connections=%d, want 1", stats.MaxOpenConnections)
	}
	var journalMode string
	if err = s.db.QueryRowContext(context.Background(), `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if strings.ToLower(journalMode) != "wal" {
		t.Fatalf("journal mode=%q, want wal", journalMode)
	}
	var synchronous int
	if err = s.db.QueryRowContext(context.Background(), `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 {
		t.Fatalf("synchronous=%d, want NORMAL (1)", synchronous)
	}
}

func TestLegacySymbolOnlyIndexesAreRemoved(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "index-migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `CREATE INDEX candles_symbol_ts ON candles(symbol,ts); CREATE INDEX liq_symbol_ts ON liquidations(symbol,event_ts)`); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, index := range []string{"candles_symbol_ts", "liq_symbol_ts"} {
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, index).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("legacy index %s still exists", index)
		}
	}
}

// TestCancelledQueryDoesNotPoisonPool protects the production failure where a
// cancelled HTTP request left modernc/sqlite's only pooled connection in
// SQLITE_INTERRUPT state. Every later read and write then failed with
// "interrupted (9)" until the process was restarted.
func TestCancelledQueryDoesNotPoisonPool(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err = s.db.QueryRowContext(ctx, `WITH RECURSIVE n(x) AS (
		SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 100000000
	) SELECT sum(x) FROM n`).Scan(new(int64))
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query error = %v, want a context cancellation", err)
	}

	var got int
	if err = s.db.QueryRowContext(context.Background(), `SELECT 1`).Scan(&got); err != nil {
		t.Fatalf("database connection remained interrupted after cancellation: %v", err)
	}
	if got != 1 {
		t.Fatalf("recovery query = %d, want 1", got)
	}
}

func TestStoreRoundTripAndDedup(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err = s.UpsertAuthUser(ctx, "wyx", "argon2id-test-hash"); err != nil {
		t.Fatal(err)
	}
	users, userErr := s.LoadAuthUsers(ctx)
	if userErr != nil || users["wyx"] != "argon2id-test-hash" {
		t.Fatalf("auth users=%v err=%v", users, userErr)
	}
	c := domain.Candle{Exchange: "binance", Symbol: "BTCUSDT", Time: time.Now().UTC().Truncate(time.Minute), Open: 1, High: 2, Low: .5, Close: 1.5, OpenInterestUSD: 10}
	outlier := c
	outlier.Exchange, outlier.Close = "okx", 999
	if err = s.UpsertCandles(ctx, []domain.Candle{c, outlier}); err != nil {
		t.Fatal(err)
	}
	cs, err := s.Candles(ctx, "BTCUSDT", c.Time.Add(-time.Minute))
	if err != nil || len(cs) != 1 {
		t.Fatalf("candles=%d err=%v", len(cs), err)
	}
	e := domain.LiquidationEvent{ID: "same", Exchange: "binance", Symbol: "BTCUSDT", PositionSide: "long", EventTime: c.Time, ReceivedAt: c.Time, Price: 2, Quantity: 3, NotionalUSD: 6, Coverage: "sampled"}
	if err = s.InsertLiquidation(ctx, e); err != nil {
		t.Fatal(err)
	}
	e.ID, e.Exchange, e.NotionalUSD = "okx-event", "okx", 1000
	if err = s.InsertLiquidation(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err = s.InsertLiquidation(ctx, e); err != nil {
		t.Fatal(err)
	}
	long, short, err := s.LiquidationTotals(ctx, "BTCUSDT", c.Time.Add(-time.Minute))
	if err != nil || long != 6 || short != 0 {
		t.Fatalf("long=%v short=%v err=%v", long, short, err)
	}
	later := domain.LiquidationEvent{ID: "later", Exchange: "binance", Symbol: "BTCUSDT", PositionSide: "short", EventTime: c.Time.Add(30 * time.Second), ReceivedAt: c.Time.Add(31 * time.Second), Price: 3, Quantity: 4, NotionalUSD: 12_000, Coverage: "sampled"}
	if err = s.InsertLiquidation(ctx, later); err != nil {
		t.Fatal(err)
	}
	events, truncated, err := s.Liquidations(ctx, "BTCUSDT", c.Time.Add(-time.Minute), c.Time.Add(time.Minute), 1, 0)
	if err != nil || !truncated || len(events) != 1 || events[0].ID != "later" {
		t.Fatalf("limited events=%+v truncated=%v err=%v", events, truncated, err)
	}
	events, truncated, err = s.Liquidations(ctx, "BTCUSDT", c.Time.Add(-time.Minute), c.Time.Add(time.Minute), 10, 0)
	if err != nil || truncated || len(events) != 2 || events[0].ID != "same" || events[1].ID != "later" {
		t.Fatalf("events=%+v truncated=%v err=%v", events, truncated, err)
	}
	events, truncated, err = s.Liquidations(ctx, "BTCUSDT", c.Time.Add(-time.Minute), c.Time.Add(time.Minute), 10, 10_000)
	if err != nil || truncated || len(events) != 1 || events[0].ID != "later" {
		t.Fatalf("filtered events=%+v truncated=%v err=%v", events, truncated, err)
	}
}

func TestUserThemeRoundTripAndIsolation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "theme.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	if theme, found, err := s.LoadUserTheme(ctx, "alice"); err != nil || found || theme != "" {
		t.Fatalf("missing theme = %q found=%v err=%v", theme, found, err)
	}
	if err := s.SaveUserTheme(ctx, " alice ", "LIGHT"); err != nil {
		t.Fatal(err)
	}
	if theme, found, err := s.LoadUserTheme(ctx, "alice"); err != nil || !found || theme != "light" {
		t.Fatalf("saved theme = %q found=%v err=%v", theme, found, err)
	}
	if theme, found, err := s.LoadUserTheme(ctx, "bob"); err != nil || found || theme != "" {
		t.Fatalf("isolated theme = %q found=%v err=%v", theme, found, err)
	}
	if err := s.SaveUserTheme(ctx, "alice", "blue"); err == nil {
		t.Fatal("invalid theme was accepted")
	}
	if err := s.SaveUserTheme(ctx, "", "dark"); err == nil {
		t.Fatal("empty username was accepted")
	}
}

func TestArchiveCompletionIsVersionedByProfileRows(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	day := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if err = s.MarkArchiveImport(ctx, "BTCUSDT", day, "complete", ""); err != nil {
		t.Fatal(err)
	}
	if imported, loadErr := s.ArchiveImported(ctx, "BTCUSDT", day); loadErr != nil || imported {
		t.Fatalf("legacy archive imported=%v err=%v", imported, loadErr)
	}
	if err = s.MarkArchiveImport(ctx, "BTCUSDT", day, volumeprofile.ArchiveStatus, ""); err != nil {
		t.Fatal(err)
	}
	if imported, loadErr := s.ArchiveImported(ctx, "BTCUSDT", day); loadErr != nil || !imported {
		t.Fatalf("current archive imported=%v err=%v", imported, loadErr)
	}
	if count, countErr := s.CompleteArchiveDays(ctx, "BTCUSDT", day, day.AddDate(0, 0, 1)); countErr != nil || count != 1 {
		t.Fatalf("complete days=%d err=%v", count, countErr)
	}
}

func TestVolumeProfileTradesAreAtomicAndDeduplicated(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	trades := []domain.AggregateTrade{{ID: 10, Symbol: "BTCUSDT", Time: start.Add(time.Second), Price: 100, PriceText: "100.0", Quantity: 2}, {ID: 11, Symbol: "BTCUSDT", Time: start.Add(2 * time.Second), Price: 101, PriceText: "101.0", Quantity: 3}, {ID: 12, Symbol: "BTCUSDT", Time: start.Add(3 * time.Second), Price: 100, PriceText: "100.0", Quantity: .5}}
	if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, trades, true); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, trades, true); err != nil {
		t.Fatal(err)
	}
	levels, lastID, through, complete, err := s.VolumeProfileLevels(ctx, "BTCUSDT", start)
	if err != nil || len(levels) != 2 || lastID != 12 || !through.Equal(start.Add(3*time.Second)) || !complete {
		t.Fatalf("levels=%#v last=%d through=%v complete=%v err=%v", levels, lastID, through, complete, err)
	}
	if levels[0].VolumeUSD != 250 || levels[1].VolumeUSD != 303 {
		t.Fatalf("levels=%#v", levels)
	}
	lastID, through, complete, err = s.VolumeProfileCursor(ctx, "BTCUSDT", start)
	if err != nil || lastID != 12 || !through.Equal(start.Add(3*time.Second)) || !complete {
		t.Fatalf("cursor last=%d through=%v complete=%v err=%v", lastID, through, complete, err)
	}
}

func TestVolumeProfileTradesBatchUniquePriceLevels(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "batched-volume-profile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	trades := make([]domain.AggregateTrade, 0, 300)
	for index := 1; index <= 300; index++ {
		trades = append(trades, domain.AggregateTrade{ID: int64(index), Symbol: "BTCUSDT", Time: start.Add(time.Duration(index) * time.Second),
			Price: float64(index), PriceText: strconv.Itoa(index), Quantity: 1})
	}
	// Three hundred unique prices require three SQL batches at the configured
	// batch size, including a partial final batch.
	if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, trades, true); err != nil {
		t.Fatal(err)
	}
	levels, lastID, through, complete, err := s.VolumeProfileLevels(ctx, "BTCUSDT", start)
	if err != nil || len(levels) != 300 || lastID != 300 || !through.Equal(start.Add(300*time.Second)) || !complete {
		t.Fatalf("levels=%d last=%d through=%v complete=%v err=%v", len(levels), lastID, through, complete, err)
	}
	if levels[0].Price != 1 || levels[0].VolumeUSD != 1 || levels[128].Price != 129 || levels[128].VolumeUSD != 129 {
		t.Fatalf("batch-boundary levels were not persisted: first=%+v price129=%+v", levels[0], levels[128])
	}

	updates := []domain.AggregateTrade{
		{ID: 301, Symbol: "BTCUSDT", Time: start.Add(301 * time.Second), Price: 1, PriceText: "1", Quantity: 2},
		{ID: 302, Symbol: "BTCUSDT", Time: start.Add(302 * time.Second), Price: 129, PriceText: "129", Quantity: 3},
	}
	if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, updates, true); err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, updates, true); err != nil {
		t.Fatal(err)
	}
	levels, lastID, through, complete, err = s.VolumeProfileLevels(ctx, "BTCUSDT", start)
	if err != nil || len(levels) != 300 || lastID != 302 || !through.Equal(start.Add(302*time.Second)) || !complete {
		t.Fatalf("levels=%d last=%d through=%v complete=%v err=%v", len(levels), lastID, through, complete, err)
	}
	if levels[0].VolumeUSD != 3 || levels[128].VolumeUSD != 516 {
		t.Fatalf("conflicting level totals differ: first=%+v price129=%+v", levels[0], levels[128])
	}
}

func TestVolumeProfileFullBatchStatementReused(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "cached-volume-profile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	applyBatch := func(batch int) {
		trades := make([]domain.AggregateTrade, 0, 128)
		for index := 1; index <= 128; index++ {
			id := int64(batch*128 + index)
			price := float64(batch*128 + index)
			trades = append(trades, domain.AggregateTrade{ID: id, Symbol: "BTCUSDT", Time: start.Add(time.Duration(id) * time.Second),
				Price: price, PriceText: strconv.FormatFloat(price, 'f', -1, 64), Quantity: 1})
		}
		if err = s.ApplyAggregateTrades(ctx, "BTCUSDT", start, trades, false); err != nil {
			t.Fatal(err)
		}
	}
	applyBatch(0)
	cachedLevelStatement := s.volumeLevelUpsert
	cachedCursorSelect := s.volumeCursorSelect
	cachedCursorUpsert := s.volumeCursorUpsert
	if cachedLevelStatement == nil || cachedCursorSelect == nil || cachedCursorUpsert == nil {
		t.Fatal("volume profile statements were not cached")
	}
	applyBatch(1)
	if s.volumeLevelUpsert != cachedLevelStatement || s.volumeCursorSelect != cachedCursorSelect || s.volumeCursorUpsert != cachedCursorUpsert {
		t.Fatal("volume profile statements were replaced instead of reused")
	}
}

func TestOpenReadOnlyReadsExistingHistoryWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	writable, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writable.SaveLiquidationAlert(context.Background(), alertRow("stored", "BTCUSDT", "long", time.Now().UTC(), domain.AlertStateWatching)); err != nil {
		_ = writable.Close()
		t.Fatal(err)
	}
	if err := writable.Close(); err != nil {
		t.Fatal(err)
	}

	readOnly, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	page, err := readOnly.AlertTimelineSince(context.Background(), "BTCUSDT", "", 20, "", time.Time{})
	if err != nil || page.AlertCount != 1 || len(page.Rows) != 1 {
		t.Fatalf("read-only history page=%+v err=%v", page, err)
	}
	if _, err := readOnly.db.ExecContext(context.Background(), `DELETE FROM liquidation_alerts`); err == nil {
		t.Fatal("read-only database unexpectedly accepted a write")
	}
}

func TestOpenReadOnlyDoesNotCreateMissingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if db, err := OpenReadOnly(path); err == nil {
		_ = db.Close()
		t.Fatal("opening missing database should fail")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only open created a database: stat error=%v", err)
	}
}

func TestRangesPredictionsAndRetention(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		c := domain.Candle{Exchange: "binance", Symbol: "BTCUSDT", Time: start.Add(time.Duration(i) * time.Minute), Open: 1, High: 2, Low: .5, Close: 1.5}
		if err = s.UpsertCandles(ctx, []domain.Candle{c}); err != nil {
			t.Fatal(err)
		}
	}
	cs, err := s.CandlesRange(ctx, "BTCUSDT", start.Add(time.Minute), start.Add(3*time.Minute))
	if err != nil || len(cs) != 2 || !cs[0].Time.Equal(start.Add(time.Minute)) || !cs[1].Time.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("range=%#v err=%v", cs, err)
	}
	first, last, ok, err := s.CandleBounds(ctx, "binance", "BTCUSDT")
	if err != nil || !ok || !first.Equal(start) || !last.Equal(start.Add(3*time.Minute)) {
		t.Fatalf("bounds=%v %v %v err=%v", first, last, ok, err)
	}
	first, last, ok, err = s.ExchangeSymbolBounds(ctx, "binance", "BTCUSDT")
	if err != nil || !ok || !first.Equal(start) || !last.Equal(start.Add(3*time.Minute)) {
		t.Fatalf("exchange bounds=%v %v %v err=%v", first, last, ok, err)
	}
	for i := 0; i < 3; i++ {
		p := domain.Prediction{Symbol: "BTCUSDT", Time: start.Add(time.Duration(i) * time.Minute), State: "ok"}
		if err = s.SavePrediction(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	legacy, err := json.Marshal(domain.Prediction{Symbol: "BTCUSDT", Time: start.Add(3 * time.Minute), State: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, `INSERT INTO predictions(symbol,ts,source,payload) VALUES(?,?,?,?)`, "BTCUSDT", start.Add(3*time.Minute).UnixMilli(), "", legacy); err != nil {
		t.Fatal(err)
	}
	ps, err := s.Predictions(ctx, "BTCUSDT", start.Add(time.Minute), start.Add(4*time.Minute))
	if err != nil || len(ps) != 2 {
		t.Fatalf("predictions=%#v err=%v", ps, err)
	}
	if err = s.PruneBefore(ctx, start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	cs, _ = s.Candles(ctx, "BTCUSDT", start)
	ps, _ = s.Predictions(ctx, "BTCUSDT", start, start.Add(4*time.Minute))
	if len(cs) != 2 || len(ps) != 1 {
		t.Fatalf("after prune candles=%d predictions=%d", len(cs), len(ps))
	}
}
