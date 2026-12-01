package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func openAlertStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, context.Background()
}

func alertRow(id, symbol, side string, at time.Time, status string) domain.LiquidationAlert {
	return domain.LiquidationAlert{ID: id, Symbol: symbol, Side: side, TradeSide: side, WindowMinutes: 3, NotionalUSD: 400000, PeakUSD: 420000, ThresholdUSD: 300000, EventCount: 4, WindowStart: at.Add(-2 * time.Minute), TriggeredAt: at, QuietSeconds: 600, QuietUntil: at.Add(10 * time.Minute), Status: status, UpdatedAt: at}
}

func signalRow(id, symbol, kind, side string, at time.Time) domain.TradeSignal {
	return domain.TradeSignal{ID: id, AlertID: "alert-" + symbol, Symbol: symbol, Kind: kind, Side: side, LiquidationSide: side, CreatedAt: at, AlertNotionalUSD: 400000, ThresholdUSD: 300000, WindowMinutes: 3}
}

// TestLiquidationAlertRoundTripAndPagination covers the alert history page, including
// the novelty flag that gates the first notification.
func TestLiquidationAlertRoundTripAndPagination(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 5; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		side := "long"
		if i%2 == 1 {
			side = "short"
		}
		created, err := store.SaveLiquidationAlert(ctx, alertRow("a"+string(rune('a'+i)), "BTCUSDT", side, at, domain.AlertStateWatching))
		if err != nil {
			t.Fatal(err)
		}
		if !created {
			t.Fatalf("row %d must be new", i)
		}
	}
	// Re-saving the same ID refreshes the row and reports it as not new, which is how
	// quiet-period updates avoid re-notifying.
	updated, err := store.SaveLiquidationAlert(ctx, alertRow("aa", "BTCUSDT", "long", base, domain.AlertStateAggressive))
	if err != nil {
		t.Fatal(err)
	}
	if updated {
		t.Fatal("an existing alert must not report as new")
	}
	page, err := store.LiquidationAlerts(ctx, "", "", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 3 || page.AlertCount != 5 || page.NextCursor == "" {
		t.Fatalf("unexpected first page: %d rows total %d cursor %q", len(page.Rows), page.AlertCount, page.NextCursor)
	}
	if !page.Rows[0].TriggeredAt.After(page.Rows[2].TriggeredAt) {
		t.Fatalf("rows must be newest first: %+v", page.Rows)
	}
	if page.Rows[0].Status != domain.AlertStateWatching || page.Rows[0].Symbol != "BTCUSDT" || page.Rows[0].QuietSeconds != 600 {
		t.Fatalf("the payload must round trip: %+v", page.Rows[0])
	}
	recent, err := store.LiquidationAlerts(ctx, "ALL", "long", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	var refreshed bool
	for _, row := range recent.Rows {
		if row.ID == "aa" {
			refreshed = row.Status == domain.AlertStateAggressive
		}
	}
	if !refreshed {
		t.Fatalf("the updated status must round trip: %+v", recent.Rows)
	}
	next, err := store.LiquidationAlerts(ctx, "", "", 3, page.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Rows) != 2 || next.NextCursor != "" {
		t.Fatalf("unexpected second page: %d rows cursor %q", len(next.Rows), next.NextCursor)
	}
	// The cycle payload is refreshed later, but the Gamma decision belongs to
	// the original alert and must survive that refresh.
	historical := alertRow("gamma-fixed", "BTCUSDT", "long", base, domain.AlertStateWatching)
	historical.GammaIgnored = true
	if _, err = store.SaveLiquidationAlert(ctx, historical); err != nil {
		t.Fatal(err)
	}
	historical.Status = domain.AlertStateAggressive
	historical.GammaIgnored = false
	if _, err = store.SaveLiquidationAlert(ctx, historical); err != nil {
		t.Fatal(err)
	}
	history, err := store.LiquidationAlertByID(ctx, historical.ID)
	if err != nil || !history.GammaIgnored {
		t.Fatalf("alert Gamma decision was rewritten: %+v err=%v", history, err)
	}
	short, err := store.LiquidationAlerts(ctx, "BTCUSDT", "short", 10, "")
	if err != nil || len(short.Rows) != 2 || short.AlertCount != 2 {
		t.Fatalf("the side filter failed: %d rows count %d err %v", len(short.Rows), short.AlertCount, err)
	}
	none, err := store.LiquidationAlerts(ctx, "ETHUSDT", "", 10, "")
	if err != nil || len(none.Rows) != 0 || none.AlertCount != 0 {
		t.Fatalf("the symbol filter failed: %+v err %v", none, err)
	}
	if _, err = store.LiquidationAlerts(ctx, "", "", 0, ""); err == nil {
		t.Fatal("an invalid limit must be rejected")
	}
	if _, err = store.LiquidationAlerts(ctx, "", "", 10, "not-a-cursor"); err == nil {
		t.Fatal("an invalid cursor must be rejected")
	}
	if _, err = store.SaveLiquidationAlert(ctx, domain.LiquidationAlert{Symbol: "BTCUSDT"}); err == nil {
		t.Fatal("an alert without an id must be rejected")
	}
	oldest, err := store.AlertOldestTime(ctx)
	if err != nil || !oldest.Equal(base) {
		t.Fatalf("oldest alert: %v err %v", oldest, err)
	}
}

func TestImportAlertHistoryIsIdempotent(t *testing.T) {
	source, ctx := openAlertStore(t)
	target, err := Open(filepath.Join(t.TempDir(), "tenant-alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = target.Close() })
	at := time.Now().UTC().Truncate(time.Second)
	alert := alertRow("legacy-alert", "BTCUSDT", "long", at, domain.AlertStateWatching)
	alert.GammaIgnored = true
	if _, err = source.SaveLiquidationAlert(ctx, alert); err != nil {
		t.Fatal(err)
	}
	signal := signalRow("legacy-signal", "BTCUSDT", domain.SignalAggressive, "long", at.Add(time.Minute))
	signal.NotifyStatus = "sent"
	if _, err = source.SaveTradeSignal(ctx, signal); err != nil {
		t.Fatal(err)
	}
	if err = target.ImportAlertHistory(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err = target.ImportAlertHistory(ctx, source); err != nil {
		t.Fatal(err)
	}
	page, err := target.AlertTimeline(ctx, "", "", 20, "")
	if err != nil || page.TotalCount != 2 || page.AlertCount != 1 || page.AggressiveCount != 1 || len(page.Rows) != 2 {
		t.Fatalf("legacy history import = %+v err=%v", page, err)
	}
	if page.Rows[0].Signal == nil || page.Rows[0].Signal.NotifyStatus != "sent" || page.Rows[1].Alert == nil || !page.Rows[1].Alert.GammaIgnored {
		t.Fatalf("legacy payloads were not preserved: %+v", page.Rows)
	}
}

func TestAlertStrategyMigrationDefaultsNewFiltersAndOpenBlocksOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-alerts.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE alert_strategy_settings(id INTEGER PRIMARY KEY CHECK(id=1),window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,updated_ts INTEGER NOT NULL);
CREATE TABLE alert_tenant_strategy_settings(tenant_id TEXT PRIMARY KEY,window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,updated_ts INTEGER NOT NULL);
INSERT INTO alert_strategy_settings(id,window_minutes,btc_usd,eth_usd,other_usd,updated_ts) VALUES(1,3,300000,200000,100000,1);
INSERT INTO alert_tenant_strategy_settings(tenant_id,window_minutes,btc_usd,eth_usd,other_usd,updated_ts) VALUES('alice',3,300000,200000,100000,1);`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	global, found, err := store.AlertStrategySettings(ctx)
	if err != nil || !found || !global.VWAPFilterEnabled || !global.DonchianFilterEnabled || !global.ValueAreaFilterEnabled || !global.BlockOpen0800To0900 || !global.BlockOpen1600To1700 || !global.BlockOpen2130To2230 {
		t.Fatalf("legacy global strategy filters and open blocks must default on: %+v found=%v err=%v", global, found, err)
	}
	tenant, found, err := store.AlertStrategySettingsForTenant(ctx, "alice")
	if err != nil || !found || !tenant.VWAPFilterEnabled || !tenant.DonchianFilterEnabled || !tenant.ValueAreaFilterEnabled || !tenant.BlockOpen0800To0900 || !tenant.BlockOpen1600To1700 || !tenant.BlockOpen2130To2230 {
		t.Fatalf("legacy tenant strategy filters and open blocks must default on: %+v found=%v err=%v", tenant, found, err)
	}
}

// TestTradeSignalNoveltyAndNotification covers the dedupe path that keeps a restart
// replay from notifying twice, plus the kind counters the page shows.
func TestTradeSignalNoveltyAndNotification(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	created, err := store.SaveTradeSignal(ctx, signalRow("s1", "BTCUSDT", domain.SignalAggressive, "long", base))
	if err != nil || !created {
		t.Fatalf("the first insert must be new: %v %v", created, err)
	}
	created, err = store.SaveTradeSignal(ctx, signalRow("s1", "BTCUSDT", domain.SignalAggressive, "long", base))
	if err != nil || created {
		t.Fatalf("a replayed signal must not report as new: %v %v", created, err)
	}
	if _, err = store.SaveTradeSignal(ctx, signalRow("s2", "BTCUSDT", domain.SignalSteady, "long", base.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SaveTradeSignal(ctx, signalRow("s3", "ETHUSDT", domain.SignalAggressive, "short", base.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	valueSignal := signalRow("s4", "BTCUSDT", domain.SignalValueArea, "long", base.Add(3*time.Minute))
	valueSignal.PositionEffect, valueSignal.Boundary, valueSignal.BoundaryPrice = "close", "val", 100
	valueSignal.VAL, valueSignal.VAH, valueSignal.GammaState = 100, 110, "ok"
	if _, err = store.SaveTradeSignal(ctx, valueSignal); err != nil {
		t.Fatal(err)
	}
	total, aggressive, steady, err := store.SignalTotals(ctx)
	if err != nil || total != 4 || aggressive != 2 || steady != 1 {
		t.Fatalf("legacy totals wrong: %d/%d/%d err %v", total, aggressive, steady, err)
	}
	total, aggressive, steady, valueArea, err := store.SignalTotalsWithValueArea(ctx)
	if err != nil || total != 4 || aggressive != 2 || steady != 1 || valueArea != 1 {
		t.Fatalf("value-area totals wrong: %d/%d/%d/%d err %v", total, aggressive, steady, valueArea, err)
	}
	valuePage, err := store.TradeSignals(ctx, "BTCUSDT", domain.SignalValueArea, 10, "")
	if err != nil || len(valuePage.Rows) != 1 || valuePage.ValueAreaCount != 1 || valuePage.Rows[0].PositionEffect != "close" || valuePage.Rows[0].Boundary != "val" {
		t.Fatalf("value-area signal history failed: %+v err %v", valuePage, err)
	}
	page, err := store.TradeSignals(ctx, "", domain.SignalAggressive, 10, "")
	if err != nil || len(page.Rows) != 2 || page.SignalCount != 2 || page.AggressiveCount != 2 || page.SteadyCount != 0 {
		t.Fatalf("the kind filter failed: %+v err %v", page, err)
	}
	if err = store.MarkTradeSignalNotified(ctx, "s1", "queued", ""); err != nil {
		t.Fatal(err)
	}
	marked, err := store.TradeSignals(ctx, "BTCUSDT", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, row := range marked.Rows {
		if row.ID != "s1" {
			continue
		}
		found = true
		if row.NotifyStatus != "queued" || row.NotifiedAt.IsZero() {
			t.Fatalf("the notification state must persist: %+v", row)
		}
	}
	if !found {
		t.Fatal("the marked signal is missing")
	}
	if err = store.MarkTradeSignalNotified(ctx, "missing", "queued", ""); err == nil {
		t.Fatal("marking an unknown signal must fail")
	}
	if _, err = store.TradeSignals(ctx, "", "", 500, ""); err == nil {
		t.Fatal("an oversized page must be rejected")
	}
	if _, err = store.SaveTradeSignal(ctx, domain.TradeSignal{Kind: domain.SignalAggressive}); err == nil {
		t.Fatal("a signal without an id must be rejected")
	}
}

func TestDirectionRepairOnlyUpdatesRowsAfterD46f114(t *testing.T) {
	store, ctx := openAlertStore(t)
	cutover := time.UnixMilli(liquidationDirectionRepairCutoverUnixMilli)
	oldAt := cutover.Add(-time.Minute)
	newAt := cutover.Add(time.Minute)

	oldAlert := alertRow("direction-old-alert", "BTCUSDT", "long", oldAt, domain.AlertStateAggressive)
	oldAlert.TradeSide = "short"
	oldAlert.FilterReason = "low_zscore_long_liquidation_open_short"
	newAlert := alertRow("direction-new-alert", "BTCUSDT", "long", newAt, domain.AlertStateAggressive)
	newAlert.TradeSide = "short"
	newAlert.FilterReason = "low_zscore_long_liquidation_open_short"
	reasonOnlyAlert := alertRow("direction-reason-only-alert", "BTCUSDT", "long", newAt, domain.AlertStateAggressive)
	reasonOnlyAlert.FilterReason = "low_zscore_long_liquidation_open_short"
	for _, row := range []domain.LiquidationAlert{oldAlert, newAlert, reasonOnlyAlert} {
		if _, err := store.SaveLiquidationAlert(ctx, row); err != nil {
			t.Fatal(err)
		}
	}

	oldSignal := signalRow("direction-old-signal", "BTCUSDT", domain.SignalAggressive, "short", oldAt)
	oldSignal.LiquidationSide = "long"
	oldSignal.FilterReason = "low_zscore_long_liquidation_open_short"
	newSignal := signalRow("direction-new-signal", "BTCUSDT", domain.SignalAggressive, "short", newAt)
	newSignal.LiquidationSide = "long"
	newSignal.FilterReason = "low_zscore_long_liquidation_open_short"
	valueSignal := signalRow("direction-value-signal", "BTCUSDT", domain.SignalValueArea, "short", newAt)
	valueSignal.LiquidationSide = ""
	valueSignal.FilterReason = "low_zscore_long_liquidation_open_short"
	for _, row := range []domain.TradeSignal{oldSignal, newSignal, valueSignal} {
		if _, err := store.SaveTradeSignal(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	reasonOnlySignal := signalRow("direction-reason-only-signal", "BTCUSDT", domain.SignalAggressive, "long", newAt)
	reasonOnlySignal.FilterReason = "low_zscore_long_liquidation_open_short"
	if _, err := store.SaveTradeSignal(ctx, reasonOnlySignal); err != nil {
		t.Fatal(err)
	}
	lastBatchSignalID := ""
	for index := 0; index < 520; index++ {
		batchSignal := signalRow(fmt.Sprintf("direction-batch-%03d", index), "BTCUSDT", domain.SignalAggressive, "short", newAt)
		batchSignal.LiquidationSide = "long"
		batchSignal.FilterReason = "low_zscore_long_liquidation_open_short"
		if _, err := store.SaveTradeSignal(ctx, batchSignal); err != nil {
			t.Fatal(err)
		}
		lastBatchSignalID = batchSignal.ID
	}

	if _, err := store.db.ExecContext(ctx, `DELETE FROM store_migrations WHERE name=?`, liquidationDirectionRepairMigration); err != nil {
		t.Fatal(err)
	}
	if err := store.migrate(ctx); err != nil {
		t.Fatal(err)
	}

	gotOldAlert, err := store.LiquidationAlertByID(ctx, oldAlert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotOldAlert.TradeSide != "short" || gotOldAlert.FilterReason != oldAlert.FilterReason {
		t.Fatalf("pre-cutover alert changed: %+v", gotOldAlert)
	}
	gotNewAlert, err := store.LiquidationAlertByID(ctx, newAlert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotNewAlert.TradeSide != "long" || gotNewAlert.FilterReason != "low_zscore_long_liquidation_open_long" {
		t.Fatalf("post-cutover alert was not repaired: %+v", gotNewAlert)
	}
	gotReasonOnlyAlert, err := store.LiquidationAlertByID(ctx, reasonOnlyAlert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotReasonOnlyAlert.TradeSide != "long" || gotReasonOnlyAlert.FilterReason != "low_zscore_long_liquidation_open_long" {
		t.Fatalf("post-cutover alert with only a stale reason was not repaired: %+v", gotReasonOnlyAlert)
	}

	gotOldSignal, err := store.TradeSignalByID(ctx, oldSignal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotOldSignal.Side != "short" || gotOldSignal.FilterReason != oldSignal.FilterReason {
		t.Fatalf("pre-cutover signal changed: %+v", gotOldSignal)
	}
	gotNewSignal, err := store.TradeSignalByID(ctx, newSignal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotNewSignal.Side != "long" || gotNewSignal.FilterReason != "low_zscore_long_liquidation_open_long" {
		t.Fatalf("post-cutover signal was not repaired: %+v", gotNewSignal)
	}
	gotReasonOnlySignal, err := store.TradeSignalByID(ctx, reasonOnlySignal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotReasonOnlySignal.Side != "long" || gotReasonOnlySignal.FilterReason != "low_zscore_long_liquidation_open_long" {
		t.Fatalf("post-cutover signal with only a stale reason was not repaired: %+v", gotReasonOnlySignal)
	}
	gotLastBatchSignal, err := store.TradeSignalByID(ctx, lastBatchSignalID)
	if err != nil {
		t.Fatal(err)
	}
	if gotLastBatchSignal.Side != "long" || gotLastBatchSignal.FilterReason != "low_zscore_long_liquidation_open_long" {
		t.Fatalf("direction repair did not continue past a full batch: %+v", gotLastBatchSignal)
	}
	gotValueSignal, err := store.TradeSignalByID(ctx, valueSignal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotValueSignal.Side != "short" || gotValueSignal.FilterReason != valueSignal.FilterReason {
		t.Fatalf("value-area signal was unexpectedly changed: %+v", gotValueSignal)
	}
}

func TestDirectionRepairMigrationRunsOnlyOnce(t *testing.T) {
	store, ctx := openAlertStore(t)
	if _, err := store.db.ExecContext(ctx, `DELETE FROM store_migrations WHERE name=?`, liquidationDirectionRepairMigration); err != nil {
		t.Fatal(err)
	}
	firstAt := time.UnixMilli(liquidationDirectionRepairCutoverUnixMilli + 60_000)
	first := signalRow("direction-migration-first", "BTCUSDT", domain.SignalAggressive, "short", firstAt)
	first.LiquidationSide = "long"
	if _, err := store.SaveTradeSignal(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	gotFirst, err := store.TradeSignalByID(ctx, first.ID)
	if err != nil || gotFirst.Side != "long" {
		t.Fatalf("first migration did not repair the existing row: signal=%+v err=%v", gotFirst, err)
	}

	second := signalRow("direction-migration-second", "BTCUSDT", domain.SignalAggressive, "short", firstAt.Add(time.Minute))
	second.LiquidationSide = "long"
	if _, err = store.SaveTradeSignal(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err = store.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	gotSecond, err := store.TradeSignalByID(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSecond.Side != "short" {
		t.Fatalf("completed migration unexpectedly reran on newly inserted row: %+v", gotSecond)
	}
}

// TestAlertTimelinePaginationAndFilters proves that alerts and both signal kinds
// share one stable chronological stream without dropping rows at page boundaries.
func TestAlertTimelinePaginationAndFilters(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 12; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		symbol := "BTCUSDT"
		if i == 0 {
			symbol = "ETHUSDT"
		}
		if _, err := store.SaveLiquidationAlert(ctx, alertRow("timeline-a"+string(rune('a'+i)), symbol, "long", at, domain.AlertStateWatching)); err != nil {
			t.Fatal(err)
		}
		kind := domain.SignalAggressive
		if i%2 == 1 {
			kind = domain.SignalSteady
		}
		if _, err := store.SaveTradeSignal(ctx, signalRow("timeline-s"+string(rune('a'+i)), symbol, kind, "long", at.Add(30*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	first, err := store.AlertTimeline(ctx, "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Rows) != 20 || first.TotalCount != 24 || first.AlertCount != 12 || first.AggressiveCount != 6 || first.SteadyCount != 6 || first.NextCursor == "" {
		t.Fatalf("unexpected first timeline page: %+v", first)
	}
	for i := 1; i < len(first.Rows); i++ {
		if first.Rows[i-1].EventAt.Before(first.Rows[i].EventAt) {
			t.Fatalf("timeline must be newest first: %+v", first.Rows)
		}
	}
	second, err := store.AlertTimeline(ctx, "", "", 20, first.NextCursor)
	if err != nil || len(second.Rows) != 4 || second.NextCursor != "" {
		t.Fatalf("unexpected second timeline page: %+v err %v", second, err)
	}
	steady, err := store.AlertTimeline(ctx, "BTCUSDT", domain.SignalSteady, 20, "")
	if err != nil || len(steady.Rows) != 6 || steady.TotalCount != 6 || steady.AlertCount != 11 || steady.AggressiveCount != 5 || steady.SteadyCount != 6 {
		t.Fatalf("timeline filters or counters are wrong: %+v err %v", steady, err)
	}
	for _, row := range steady.Rows {
		if row.Type != domain.SignalSteady || row.Signal == nil || row.Alert != nil || row.Signal.Symbol != "BTCUSDT" {
			t.Fatalf("unexpected filtered timeline row: %+v", row)
		}
	}
	if _, err = store.AlertTimeline(ctx, "", "unknown", 20, ""); err == nil {
		t.Fatal("an invalid timeline kind must be rejected")
	}
}

func TestAlertTimelineSinceFiltersRowsAndCounts(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	since := base.Add(-30 * 24 * time.Hour)
	oldAt := since.Add(-time.Minute)
	newAt := since.Add(time.Minute)
	for _, row := range []domain.LiquidationAlert{
		alertRow("timeline-old-alert", "BTCUSDT", "long", oldAt, domain.AlertStateWatching),
		alertRow("timeline-new-alert", "BTCUSDT", "long", newAt, domain.AlertStateWatching),
	} {
		if _, err := store.SaveLiquidationAlert(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []domain.TradeSignal{
		signalRow("timeline-old-signal", "BTCUSDT", domain.SignalAggressive, "long", oldAt),
		signalRow("timeline-new-signal", "BTCUSDT", domain.SignalSteady, "long", newAt),
	} {
		if _, err := store.SaveTradeSignal(ctx, row); err != nil {
			t.Fatal(err)
		}
	}

	page, err := store.AlertTimelineSince(ctx, "", "", 20, "", since)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 2 || page.TotalCount != 2 || page.AlertCount != 1 || page.AggressiveCount != 0 || page.SteadyCount != 1 || page.NextCursor != "" {
		t.Fatalf("the bounded timeline must filter rows and counts together: %+v", page)
	}
	for _, row := range page.Rows {
		if row.EventAt.Before(since) {
			t.Fatalf("bounded timeline returned an old row: %+v", row)
		}
		if (row.Alert != nil && row.Alert.ID == "timeline-old-alert") || (row.Signal != nil && row.Signal.ID == "timeline-old-signal") {
			t.Fatalf("bounded timeline returned an excluded row: %+v", row)
		}
	}
}

func TestAlertTimelineFilterState(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	filteredAlert := alertRow("filtered-alert", "BTCUSDT", "long", base, domain.AlertStateWatching)
	filteredAlert.FilterApplied = true
	if _, err := store.SaveLiquidationAlert(ctx, filteredAlert); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLiquidationAlert(ctx, alertRow("unfiltered-alert", "BTCUSDT", "long", base.Add(-time.Minute), domain.AlertStateWatching)); err != nil {
		t.Fatal(err)
	}
	gammaIgnoredAlert := alertRow("gamma-ignored-alert", "BTCUSDT", "long", base.Add(-4*time.Minute), domain.AlertStateWatching)
	gammaIgnoredAlert.GammaIgnored = true
	if _, err := store.SaveLiquidationAlert(ctx, gammaIgnoredAlert); err != nil {
		t.Fatal(err)
	}
	filteredSignal := signalRow("filtered-signal", "BTCUSDT", domain.SignalAggressive, "long", base.Add(-2*time.Minute))
	filteredSignal.FilterApplied = true
	if _, err := store.SaveTradeSignal(ctx, filteredSignal); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveTradeSignal(ctx, signalRow("unfiltered-signal", "BTCUSDT", domain.SignalSteady, "long", base.Add(-3*time.Minute))); err != nil {
		t.Fatal(err)
	}
	gammaIgnoredSignal := signalRow("gamma-ignored-signal", "BTCUSDT", domain.SignalAggressive, "long", base.Add(-5*time.Minute))
	gammaIgnoredSignal.GammaIgnored = true
	if _, err := store.SaveTradeSignal(ctx, gammaIgnoredSignal); err != nil {
		t.Fatal(err)
	}

	filtered, err := store.AlertTimelineFiltered(ctx, "", "", "filtered", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Rows) != 4 || filtered.TotalCount != 4 || filtered.AlertCount != 2 || filtered.AggressiveCount != 2 || filtered.SteadyCount != 0 {
		t.Fatalf("filtered timeline counts are wrong: %+v", filtered)
	}
	for _, row := range filtered.Rows {
		if (row.Alert != nil && !row.Alert.FilterApplied && !row.Alert.GammaIgnored) || (row.Signal != nil && !row.Signal.FilterApplied && !row.Signal.GammaIgnored) {
			t.Fatalf("filtered timeline returned an unfiltered row: %+v", row)
		}
	}
	unfiltered, err := store.AlertTimelineFiltered(ctx, "", "", "unfiltered", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(unfiltered.Rows) != 2 || unfiltered.TotalCount != 2 || unfiltered.AlertCount != 1 || unfiltered.AggressiveCount != 0 || unfiltered.SteadyCount != 1 {
		t.Fatalf("unfiltered timeline counts are wrong: %+v", unfiltered)
	}
	for _, row := range unfiltered.Rows {
		if (row.Alert != nil && row.Alert.FilterApplied) || (row.Signal != nil && row.Signal.FilterApplied) {
			t.Fatalf("unfiltered timeline returned a filtered row: %+v", row)
		}
		if (row.Alert != nil && row.Alert.GammaIgnored) || (row.Signal != nil && row.Signal.GammaIgnored) {
			t.Fatalf("unfiltered timeline returned a Gamma-ignored row: %+v", row)
		}
	}
	if _, err = store.AlertTimelineFiltered(ctx, "", "", "invalid", 20, ""); err == nil {
		t.Fatal("an invalid timeline filter must be rejected")
	}
}

func TestAlertTimelineNotificationFilter(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	queuedAlert := alertRow("notify-alert-queued", "BTCUSDT", "long", base, domain.AlertStateWatching)
	if _, err := store.SaveLiquidationAlert(ctx, queuedAlert); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkLiquidationAlertNotified(ctx, queuedAlert.ID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	queuedAlert.Status = domain.AlertStateAggressive
	if _, err := store.SaveLiquidationAlert(ctx, queuedAlert); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLiquidationAlert(ctx, alertRow("notify-alert-unknown", "ETHUSDT", "short", base.Add(time.Minute), domain.AlertStateWatching)); err != nil {
		t.Fatal(err)
	}
	sentSignal := signalRow("notify-signal-sent", "BTCUSDT", domain.SignalAggressive, "long", base.Add(2*time.Minute))
	if _, err := store.SaveTradeSignal(ctx, sentSignal); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTradeSignalNotified(ctx, sentSignal.ID, "sent", ""); err != nil {
		t.Fatal(err)
	}
	mutedSignal := signalRow("notify-signal-muted", "ETHUSDT", domain.SignalSteady, "short", base.Add(3*time.Minute))
	if _, err := store.SaveTradeSignal(ctx, mutedSignal); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTradeSignalNotified(ctx, mutedSignal.ID, "muted", "类别已关闭"); err != nil {
		t.Fatal(err)
	}
	assertPage := func(filter string, rows, alerts, aggressive, steady int64) {
		t.Helper()
		page, err := store.AlertTimelineSinceWithNotifications(ctx, "", "", "", filter, 20, "", time.Time{})
		if err != nil || int64(len(page.Rows)) != rows || page.TotalCount != rows || page.AlertCount != alerts || page.AggressiveCount != aggressive || page.SteadyCount != steady {
			t.Fatalf("notification filter %q counts: %+v err=%v", filter, page, err)
		}
	}
	assertPage("notified", 2, 1, 1, 0)
	assertPage("not_notified", 1, 0, 0, 1)
	assertPage("unknown", 1, 1, 0, 0)
	if _, err := store.AlertTimelineSinceWithNotifications(ctx, "", "", "", "invalid", 20, "", time.Time{}); err == nil {
		t.Fatal("an invalid notification filter must be rejected")
	}
	row, err := store.LiquidationAlertByID(ctx, queuedAlert.ID)
	if err != nil || row.NotifyStatus != "queued" || row.NotifiedAt.IsZero() {
		t.Fatalf("updating an alert cycle must preserve its notification state: %+v err=%v", row, err)
	}
}

// TestWatchListAndSettingsPersistence covers the two small stores the alert page
// manages: the top volume watch list and the Telegram settings row.
func TestWatchListAndSettingsPersistence(t *testing.T) {
	store, ctx := openAlertStore(t)
	if _, found, err := store.AlertSettings(ctx); err != nil || found {
		t.Fatalf("a fresh database must report no stored settings: %v %v", found, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.ReplaceWatchSymbols(ctx, []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 9e9, UpdatedAt: now},
		{Symbol: "ETHUSDT", Rank: 2, QuoteVolumeUSD: 4e9, UpdatedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.WatchSymbols(ctx)
	if err != nil || len(rows) != 2 || rows[0].Symbol != "BTCUSDT" || rows[1].Rank != 2 || !rows[0].UpdatedAt.Equal(now) {
		t.Fatalf("the watch list must come back ranked: %+v err %v", rows, err)
	}
	// A refresh replaces the list instead of appending to it.
	if err := store.ReplaceWatchSymbols(ctx, []domain.WatchSymbol{{Symbol: "SOLUSDT", Rank: 1, QuoteVolumeUSD: 1e9, UpdatedAt: now}}); err != nil {
		t.Fatal(err)
	}
	rows, err = store.WatchSymbols(ctx)
	if err != nil || len(rows) != 1 || rows[0].Symbol != "SOLUSDT" {
		t.Fatalf("the watch list must be replaced: %+v err %v", rows, err)
	}
	settings := domain.NotificationSettings{TelegramEnabled: true, TelegramToken: "123:secret", TelegramChatID: "@alerts", NotifyAlerts: false, NotifyAggressive: true, NotifySteady: false, NotifyValueArea: true, OrderAlerts: false, OrderAggressive: true, OrderSteady: false, OrderValueArea: true, OrderAlertsClose: true, OrderAggressiveClose: false, OrderSteadyClose: true, OrderValueAreaClose: true}
	if err := store.SaveAlertSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	stored, found, err := store.AlertSettings(ctx)
	if err != nil || !found {
		t.Fatalf("the settings must be stored: %v %v", found, err)
	}
	if !stored.TelegramEnabled || stored.TelegramToken != "123:secret" || stored.TelegramChatID != "@alerts" || stored.NotifyAlerts || !stored.NotifyAggressive || stored.NotifySteady || !stored.NotifyValueArea || stored.OrderAlerts || !stored.OrderAggressive || stored.OrderSteady || !stored.OrderValueArea || !stored.OrderAlertsClose || stored.OrderAggressiveClose || !stored.OrderSteadyClose || !stored.OrderValueAreaClose {
		t.Fatalf("the settings did not round trip: %+v", stored)
	}
	settings.TelegramEnabled = false
	if err := store.SaveAlertSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	stored, _, err = store.AlertSettings(ctx)
	if err != nil || stored.TelegramEnabled || stored.TelegramToken != "123:secret" {
		t.Fatalf("the settings row must be updated in place: %+v err %v", stored, err)
	}
	strategy := domain.AlertStrategySettings{WindowMinutes: 5, BTCUSD: 300000, ETHUSD: 200000, OtherUSD: 100000, VWAPFilterEnabled: true, DonchianFilterEnabled: true, ValueAreaFilterEnabled: false, BlockOpen0800To0900: true, BlockOpen1600To1700: false, BlockOpen2130To2230: true}
	if err := store.SaveAlertStrategySettings(ctx, strategy); err != nil {
		t.Fatal(err)
	}
	storedStrategy, found, err := store.AlertStrategySettings(ctx)
	if err != nil || !found || storedStrategy.WindowMinutes != 5 || storedStrategy.ETHUSD != 200000 || storedStrategy.OtherUSD != 100000 || !storedStrategy.VWAPFilterEnabled || !storedStrategy.DonchianFilterEnabled || storedStrategy.ValueAreaFilterEnabled || !storedStrategy.BlockOpen0800To0900 || storedStrategy.BlockOpen1600To1700 || !storedStrategy.BlockOpen2130To2230 {
		t.Fatalf("the strategy settings did not round trip: %+v found=%v err=%v", storedStrategy, found, err)
	}
}

// TestRecentLiquidationEventsAndAlertPruning covers the restart warm-up read and the
// retention horizon that keeps alerts and signals for backtesting.
func TestRecentLiquidationEventsAndAlertPruning(t *testing.T) {
	store, ctx := openAlertStore(t)
	base := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 4; i++ {
		event := domain.LiquidationEvent{ID: "e" + string(rune('a'+i)), Exchange: "binance", Symbol: "BTCUSDT", PositionSide: "long", EventTime: base.Add(time.Duration(i) * time.Minute), ReceivedAt: base, Price: 100, Quantity: 1, NotionalUSD: 1000, Coverage: "sampled"}
		if err := store.InsertLiquidation(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.InsertLiquidation(ctx, domain.LiquidationEvent{ID: "x", Exchange: "other", Symbol: "BTCUSDT", PositionSide: "long", EventTime: base.Add(3 * time.Minute), NotionalUSD: 1000}); err != nil {
		t.Fatal(err)
	}
	events, err := store.RecentLiquidationEvents(ctx, base.Add(30*time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 {
		t.Fatalf("only the three newer Binance events belong to the warm-up: %+v", events)
	}
	for i := 1; i < len(events); i++ {
		if events[i-1].EventTime.After(events[i].EventTime) {
			t.Fatalf("warm-up events must be oldest first: %+v", events)
		}
	}
	if _, err = store.RecentLiquidationEvents(ctx, base, 0); err == nil {
		t.Fatal("an invalid limit must be rejected")
	}
	for i := 0; i < 3; i++ {
		at := base.AddDate(0, 0, -(domain.AlertRetentionDays+20)+i)
		if _, err = store.SaveLiquidationAlert(ctx, alertRow("old"+string(rune('a'+i)), "BTCUSDT", "long", at, domain.AlertStateExpired)); err != nil {
			t.Fatal(err)
		}
		if _, err = store.SaveTradeSignal(ctx, signalRow("olds"+string(rune('a'+i)), "BTCUSDT", domain.SignalAggressive, "long", at)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.SaveLiquidationAlert(ctx, alertRow("fresh", "BTCUSDT", "long", base, domain.AlertStateWatching)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SaveTradeSignal(ctx, signalRow("freshs", "BTCUSDT", domain.SignalSteady, "long", base)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SaveLiquidationAlert(ctx, alertRow("within-retention", "BTCUSDT", "long", base.AddDate(0, 0, -(domain.AlertRetentionDays-1)), domain.AlertStateExpired)); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SaveTradeSignal(ctx, signalRow("within-retentions", "BTCUSDT", domain.SignalSteady, "long", base.AddDate(0, 0, -(domain.AlertRetentionDays-1)))); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneAlerts(ctx, base.AddDate(0, 0, -domain.AlertRetentionDays)); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.LiquidationAlerts(ctx, "", "", 50, "")
	if err != nil || remaining.AlertCount != 2 || remaining.Rows[0].ID != "fresh" || remaining.Rows[1].ID != "within-retention" {
		t.Fatalf("expired alerts must be pruned: %+v err %v", remaining, err)
	}
	signals, err := store.TradeSignals(ctx, "", "", 50, "")
	if err != nil || signals.SignalCount != 2 || signals.Rows[0].ID != "freshs" || signals.Rows[1].ID != "within-retentions" {
		t.Fatalf("expired signals must be pruned: %+v err %v", signals, err)
	}
}
