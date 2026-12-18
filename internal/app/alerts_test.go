package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/alert"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/volumeprofile"
)

func alertTestService(t *testing.T, name string) (*Service, config.Config, *store.Store) {
	t.Helper()
	dataDir := t.TempDir()
	databasePath := filepath.Join(dataDir, name)
	st, err := store.Open(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Config{
		Symbols:                  []string{"BTCUSDT"},
		DatabasePath:             databasePath,
		AlertTenantDataPath:      filepath.Join(dataDir, "alert-tenants"),
		ModelPath:                filepath.Join(dataDir, "model.json"),
		AlertWindow:              3 * time.Minute,
		AlertQuiet:               time.Minute,
		AlertConfirm:             30 * time.Minute,
		AlertThresholdBTCUSD:     100000,
		AlertDeepQuotaMultiplier: 1,
	}
	svc := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// Keep legacy webhook tests independent from the wall clock. Dedicated
	// time-window tests opt into the production defaults explicitly.
	svc.alerts.blockOpen0800To0900 = false
	svc.alerts.blockOpen1600To1700 = false
	svc.alerts.blockOpen2130To2230 = false
	return svc, cfg, st
}

func TestAdaptiveValueAreaPersistsShadowReplayWithoutOrders(t *testing.T) {
	ctx := t.Context()
	svc, _, st := alertTestService(t, "value-area-shadow.db")
	svc.SetGammaPolicyResolver(func(string) string { return "adaptive" })
	window := svc.alerts.valueAreaWindowSnapshot()
	window.StartMinute, window.EndMinute = 0, 24*60
	svc.alerts.setValueAreaWindow(window)
	now := time.Now().UTC()
	session, err := volumeprofile.SessionAt(now)
	if err != nil {
		t.Fatal(err)
	}
	gamma, val, vah := -0.5, 100.0, 110.0
	if err := st.SaveOptionGamma(ctx, domain.OptionGammaPoint{
		Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", Time: now, Gamma: &gamma, State: "ok", Contracts: 80,
	}); err != nil {
		t.Fatal(err)
	}
	svc.volumeProfileCache = map[string]valueAreaProfileCache{
		"BTCUSDT": {
			profile: domain.VolumeProfile{Symbol: "BTCUSDT", State: "ok", VAL: &val, VAH: &vah, SessionStart: session.Start, SessionEnd: session.End},
			next:    time.Now().Add(time.Minute),
		},
	}
	batches, cancel := svc.subscribeValueAreaTrades()
	defer cancel()
	for i, price := range []float64{105, 99, 100, 101, 102} {
		svc.RecordAggregateTrade(domain.AggregateTrade{
			ID: int64(i + 1), Symbol: "BTCUSDT", Price: price, Quantity: 1, Time: now.Add(time.Duration(i) * time.Second),
		})
	}
	svc.broadcastLatestPrices()
	select {
	case batch := <-batches:
		svc.alerts.processValueAreaTrades(ctx, "BTCUSDT", batch["BTCUSDT"], svc.alerts.valueAreaStrategyMode())
	default:
		t.Fatal("no aggregate-trade batch was delivered")
	}

	page, err := st.TradeSignals(ctx, "BTCUSDT", domain.SignalValueArea, 10, "")
	if err != nil || len(page.Rows) != 2 {
		t.Fatalf("wanted observation and confirmation in history: %+v, %v", page.Rows, err)
	}
	outcome, watch := page.Rows[0], page.Rows[1]
	if outcome.ValueAreaShadow != "reentry" || outcome.NotifyStatus != "shadow" ||
		watch.ValueAreaShadow != "watch" || outcome.ValueAreaObservationID != watch.ID {
		t.Fatalf("unexpected shadow records: %+v", page.Rows)
	}
	if _, err = svc.TriggerAlert(ctx, domain.SignalValueArea, outcome.ID); err == nil || !strings.Contains(err.Error(), "影子信号") {
		t.Fatalf("shadow confirmation must fail before webhook submission: %v", err)
	}
}

func TestAlertOpenBlockNameUsesBeijingBoundariesAndIndependentSwitches(t *testing.T) {
	settings := domain.AlertStrategySettings{
		BlockOpen0800To0900: true,
		BlockOpen1600To1700: true,
		BlockOpen2130To2230: true,
	}
	beijing := time.FixedZone("test-beijing", 8*60*60)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{name: "first start inclusive", at: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC), want: "08:00–09:00"},
		{name: "first end exclusive", at: time.Date(2026, 11, 4, 1, 0, 0, 0, time.UTC)},
		{name: "second start inclusive", at: time.Date(2026, 11, 4, 16, 0, 0, 0, beijing), want: "16:00–17:00"},
		{name: "summer third start inclusive", at: time.Date(2026, 7, 1, 21, 30, 0, 0, beijing), want: "21:30–22:30"},
		{name: "summer third end exclusive", at: time.Date(2026, 7, 1, 22, 30, 0, 0, beijing)},
		{name: "winter third start inclusive", at: time.Date(2026, 1, 7, 22, 30, 0, 0, beijing), want: "22:30–23:30"},
		{name: "winter third end exclusive", at: time.Date(2026, 1, 7, 23, 30, 0, 0, beijing)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := alertOpenBlockName(test.at, settings); got != test.want {
				t.Fatalf("alertOpenBlockName(%s) = %q, want %q", test.at, got, test.want)
			}
		})
	}

	settings.BlockOpen1600To1700 = false
	if got := alertOpenBlockName(time.Date(2026, 11, 4, 16, 30, 0, 0, beijing), settings); got != "" {
		t.Fatalf("disabled 16:00–17:00 block still matched: %q", got)
	}
	if got := alertOpenBlockName(time.Date(2026, 7, 1, 21, 45, 0, 0, beijing), settings); got != "21:30–22:30" {
		t.Fatalf("independent summer market-open block = %q", got)
	}
}

func alertTestEvent(id, symbol, side string, at time.Time, usd float64) domain.LiquidationEvent {
	return domain.LiquidationEvent{ID: id, Exchange: "binance", Symbol: symbol,
		PositionSide: side, EventTime: at, ReceivedAt: at, Price: 100,
		Quantity: usd / 100, NotionalUSD: usd, Coverage: "sampled"}
}

func seedAlertRadarCandles(t *testing.T, st *store.Store, symbol string, base time.Time) {
	t.Helper()
	rows := make([]domain.Candle, 0, 300)
	for index := 0; index < 300; index++ {
		at := base.Add(time.Duration(index-299) * time.Minute)
		close := 108 + float64(index%5)
		rows = append(rows, domain.Candle{Exchange: "binance", Symbol: symbol, Time: at,
			Open: close - .5, High: close + 2, Low: close - 2, Close: close, VolumeUSD: 1000})
	}
	rows[len(rows)-1].Low = 90
	if err := st.UpsertCandles(context.Background(), rows); err != nil {
		t.Fatal(err)
	}
}

// TestRecordLiquidationDrivesAlertAndSignals covers the full pipeline the running
// service uses: RecordLiquidation feeds the engine, the tick timer ends the quiet
// period, an opposite liquidation confirms the steady signal, and every produced row
// reaches SQLite with the notification status the alert page shows.
func TestRecordLiquidationDrivesAlertAndSignals(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "alerts.db")
	base := time.Now().UTC().Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", base)
	svc.alerts.engine.SetClock(func() time.Time { return base })
	svc.alerts.applyWatch(
		[]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9}},
		[]domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9, UpdatedAt: base}},
		base, "")

	if err := svc.RecordLiquidation(ctx, alertTestEvent("long-1", "BTCUSDT", "long", base, 120000)); err != nil {
		t.Fatal(err)
	}
	alerts, err := svc.AlertHistory(ctx, "BTCUSDT", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if alerts.AlertCount != 1 || alerts.Rows[0].Status != domain.AlertStateAggressive {
		t.Fatalf("alert after breach = %+v", alerts.Rows)
	}

	// The context-aware threshold breach emits the aggressive signal immediately;
	// a later tick must not duplicate the already persisted signal.
	svc.alerts.persist(ctx, svc.alerts.engine.Tick(base.Add(2*time.Minute)), true)
	// An opposite liquidation inside the confirmation window raises the steady one.
	if err = svc.RecordLiquidation(ctx, alertTestEvent("short-1", "BTCUSDT", "short", base.Add(3*time.Minute), 5000)); err != nil {
		t.Fatal(err)
	}

	signals, err := svc.AlertSignals(ctx, "BTCUSDT", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if signals.SignalCount != 2 || signals.AggressiveCount != 1 || signals.SteadyCount != 1 {
		t.Fatalf("signal counters = %+v rows=%+v", signals, signals.Rows)
	}
	for _, row := range signals.Rows {
		if !row.FilterApplied || row.Phase != domain.AlertPhaseFired || row.PeakDecayRatio != 0 || !row.AbsorptionConfirmed {
			t.Fatalf("signal was not produced by the radar without the removed gates: %+v", row)
		}
		if row.Side != row.LiquidationSide {
			t.Fatalf("signal direction must follow the liquidated side: %+v", row)
		}
		// Missing VAL/VAH is bypassed for this signal; the value-area tag is not
		// treated as a block, while other configured radar filters remain active.
		if row.NotifyStatus == "filtered" || !strings.Contains(row.FilterReason, "value_area_unavailable_bypassed") || strings.Contains(strings.Join(row.FilterTags, ","), "value_area") {
			t.Fatalf("signal %s should continue without the unavailable VAL/VAH gate: %+v", row.ID, row)
		}
	}
	alerts, err = svc.AlertHistory(ctx, "BTCUSDT", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if alerts.Rows[0].Status != domain.AlertStateSteady || alerts.Rows[0].OppositeUSD != 5000 {
		t.Fatalf("alert after confirmation = %+v", alerts.Rows[0])
	}
	if alerts.Rows[0].TradeSide != alerts.Rows[0].Side {
		t.Fatalf("alert trade direction must follow the liquidated side: %+v", alerts.Rows[0])
	}

	view, err := svc.Alerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.AlertTotal != 1 || view.SignalTotal != 2 || len(view.Watch) != 1 {
		t.Fatalf("alert view = %+v", view)
	}
	// Telegram is not configured, so the page shows the worker as off.
	if view.Notifications.Configured || view.Notifications.Enabled {
		t.Fatalf("notification status = %+v", view.Notifications)
	}
}

func TestUnfilteredAlertPagesHaveNoSharedGamma(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := alertTestService(t, "alert-gamma-view.db")
	now := time.Now().UTC()
	svc.dashboard.Lock()
	value := -0.12345
	svc.dashboard.deribit["ETHUSDT"] = domain.OptionGammaPoint{Symbol: "ETHUSDT", Underlying: "ETH", Source: "deribit", State: "ok", Time: now, Gamma: &value, Contracts: 80}
	svc.dashboard.Unlock()

	view, err := svc.Alerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.Gamma.Ignored || view.Gamma.Gamma != nil || view.Gamma.State != "per_symbol" {
		t.Fatalf("alert overview gamma = %+v", view.Gamma)
	}
	page, err := svc.AlertTimeline(ctx, "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.Gamma.Ignored || page.Gamma.AnchorSymbol != "" || page.Gamma.State != "per_symbol" {
		t.Fatalf("timeline gamma = %+v", page.Gamma)
	}
}

func TestAlertPagesUseOnlySelectedPairGamma(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := alertTestService(t, "alert-gamma-anchors.db")
	now := time.Now().UTC()
	svc.dashboard.Lock()
	btcValue, ethValue := -0.1, 0.1
	svc.dashboard.deribit["BTCUSDT"] = domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", State: "ok", Time: now, Gamma: &btcValue, Contracts: 80}
	svc.dashboard.deribit["ETHUSDT"] = domain.OptionGammaPoint{Symbol: "ETHUSDT", Underlying: "ETH", Source: "deribit", State: "ok", Time: now, Gamma: &ethValue, Contracts: 80}
	svc.dashboard.Unlock()

	btc, err := svc.AlertTimeline(ctx, "BTCUSDT", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if btc.Gamma.AnchorSymbol != "BTCUSDT" || !btc.Gamma.Ignored {
		t.Fatalf("BTC timeline must use BTC Gamma: %+v", btc.Gamma)
	}
	for _, symbol := range []string{"ETHUSDT", "SOLUSDT"} {
		page, err := svc.AlertTimelineStoredForContext(ctx, symbol, "", "", 20, "")
		if err != nil {
			t.Fatal(err)
		}
		if page.Gamma.AnchorSymbol != symbol || page.Gamma.Ignored {
			t.Fatalf("%s timeline has wrong Gamma: %+v", symbol, page.Gamma)
		}
		if symbol == "ETHUSDT" && (page.Gamma.Gamma == nil || *page.Gamma.Gamma != ethValue) {
			t.Fatalf("ETH timeline must use ETH Gamma: %+v", page.Gamma)
		}
		if symbol == "SOLUSDT" && (page.Gamma.Gamma != nil || page.Gamma.State != "unavailable") {
			t.Fatalf("SOL timeline should report missing data: %+v", page.Gamma)
		}
	}
}

func TestGammaFlipSnapshotsAndBacktestUseOwnPair(t *testing.T) {
	ctx := t.Context()
	svc, _, st := alertTestService(t, "gamma-flip-pairs.db")
	at := time.Now().UTC().Truncate(time.Second)
	flip := 110.0
	wantGamma := map[string]float64{"BTCUSDT": 2, "ETHUSDT": -3, "SOLUSDT": 4}
	for symbol, gamma := range wantGamma {
		err := st.SaveGamma(ctx, domain.GammaView{
			Symbol: symbol, State: "ok", FlipState: "ok", Time: at, SpotPrice: 100, NetGEXUSD: gamma, GammaFlip: &flip,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	history := make(map[string][]domain.GammaFlipSnapshot)
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT"} {
		snapshot := svc.CurrentGammaFlipSnapshot(ctx, symbol)
		points, err := svc.GammaFlipHistory(ctx, symbol, at.Add(-time.Minute), at.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		history[symbol] = points
		if value, ok := wantGamma[symbol]; ok {
			if snapshot.Symbol != symbol || snapshot.GammaValue != value || len(points) != 1 || points[0].Symbol != symbol {
				t.Fatalf("%s Gamma Flip snapshot=%+v history=%+v", symbol, snapshot, points)
			}
		} else if snapshot.Symbol != symbol || snapshot.State != "unavailable" || len(points) != 0 {
			t.Fatalf("%s Gamma Flip must report missing data: snapshot=%+v history=%+v", symbol, snapshot, points)
		}
	}
	for symbol, wantRegime := range map[string]string{
		"BTCUSDT": "positive", "ETHUSDT": "negative", "SOLUSDT": "positive", "DOGEUSDT": "unknown",
	} {
		entry := alertBacktestEntry{at: at}
		enrichAlertBacktestEntryGamma(&entry, symbol, history, DefaultAlertBacktestParameters())
		if entry.gammaRegime != wantRegime {
			t.Errorf("%s backtest regime=%q, want %q", symbol, entry.gammaRegime, wantRegime)
		}
	}
}

func TestValueAreaGammaPolicyFollowsTVBotOpeningSetting(t *testing.T) {
	svc, _, _ := alertTestService(t, "value-area-gamma-policy.db")
	negative := -0.25
	signal := domain.TradeSignal{
		Kind: domain.SignalValueArea, Side: "long", PositionEffect: "close",
		GammaValue: &negative, OpenAllowed: false, CloseAllowed: true,
	}

	svc.SetGammaPolicyResolver(func(string) string { return "ignore" })
	ignored := svc.alerts.applyValueAreaGammaPolicy(signal)
	if ignored.PositionEffect != "close" || ignored.OpenAllowed {
		t.Fatalf("ignore policy must keep a negative-Gamma value-area signal close-only: %+v", ignored)
	}

	svc.SetGammaPolicyResolver(func(string) string { return "passthrough" })
	passed := svc.alerts.applyValueAreaGammaPolicy(signal)
	if passed.PositionEffect != "open" || !passed.OpenAllowed || passed.GammaIgnored {
		t.Fatalf("passthrough policy must restore the opening signal: %+v", passed)
	}

	svc.SetGammaPolicyResolver(func(string) string { return "adaptive" })
	adaptive := svc.alerts.applyValueAreaGammaPolicy(signal)
	preclose := svc.alerts.valueAreaPrecloseSignal(adaptive)
	if adaptive.PositionEffect != "close" || preclose.Side != "long" {
		t.Fatalf("adaptive policy must not apply the legacy flip to a close-only signal: signal=%+v preclose=%+v", adaptive, preclose)
	}
}

func TestAlertHistoryKeepsGammaDecisionFromSignalTime(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "alert-gamma-history.db")
	base := time.Now().UTC().Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", base)
	svc.alerts.engine.SetClock(func() time.Time { return base })
	svc.alerts.applyWatch(
		[]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9}},
		[]domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9, UpdatedAt: base}},
		base, "")

	// The alert and aggressive signal are created while BTC Gamma is positive.
	svc.dashboard.Lock()
	positive := 0.245033
	svc.dashboard.deribit["BTCUSDT"] = domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", State: "ok", Time: time.Now().UTC(), Gamma: &positive, Contracts: 80}
	svc.dashboard.Unlock()
	if err := svc.RecordLiquidation(ctx, alertTestEvent("gamma-long", "BTCUSDT", "long", base, 120000)); err != nil {
		t.Fatal(err)
	}
	svc.alerts.persist(ctx, svc.alerts.engine.Tick(base.Add(2*time.Minute)), true)

	// A later negative BTC Gamma marks only the newly created steady signal.
	later := base.Add(3 * time.Minute)
	svc.dashboard.Lock()
	negative := -0.245033
	svc.dashboard.deribit["BTCUSDT"] = domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", State: "ok", Time: time.Now().UTC(), Gamma: &negative, Contracts: 80}
	svc.dashboard.Unlock()
	if err := svc.RecordLiquidation(ctx, alertTestEvent("gamma-short", "BTCUSDT", "short", later, 5000)); err != nil {
		t.Fatal(err)
	}

	page, err := svc.AlertTimeline(ctx, "BTCUSDT", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	var alertIgnored, aggressiveIgnored, steadyIgnored *bool
	for _, row := range page.Rows {
		if row.Alert != nil {
			value := row.Alert.GammaIgnored
			alertIgnored = &value
		}
		if row.Signal == nil {
			continue
		}
		value := row.Signal.GammaIgnored
		switch row.Signal.Kind {
		case domain.SignalAggressive:
			aggressiveIgnored = &value
		case domain.SignalSteady:
			steadyIgnored = &value
		}
	}
	if alertIgnored == nil || *alertIgnored || aggressiveIgnored == nil || *aggressiveIgnored {
		t.Fatalf("positive-Gamma history was rewritten: alert=%v aggressive=%v", alertIgnored, aggressiveIgnored)
	}
	if steadyIgnored == nil || !*steadyIgnored {
		t.Fatalf("new negative-Gamma signal was not marked ignored: %v", steadyIgnored)
	}
	if !page.Gamma.Ignored {
		t.Fatalf("current Gamma should remain the live gate: %+v", page.Gamma)
	}
}

func TestAlertChartSignalsReplayCurrentStrategySettings(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "chart-current-settings.db")
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", base)
	if err := st.InsertLiquidation(ctx, alertTestEvent("chart-long", "BTCUSDT", "long", base, 120000)); err != nil {
		t.Fatal(err)
	}

	view, err := svc.AlertChartSignals(ctx, "BTCUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Alerts) != 1 || len(view.Signals) != 1 || view.Thresholds.BTCUSD != 100000 {
		t.Fatalf("default chart replay = %+v", view)
	}
	if view.Signals[0].Phase != domain.AlertPhaseFired || !view.Signals[0].FilterApplied || view.Signals[0].PeakDecayRatio != 0 || !view.Signals[0].AbsorptionConfirmed {
		t.Fatalf("chart replay did not use the remaining radar filters: %+v", view.Signals[0])
	}

	if _, err = svc.SaveAlertStrategySettings(ctx, domain.AlertStrategySettings{WindowMinutes: 3, BTCUSD: 200000, ETHUSD: 200000, OtherUSD: 100000}); err != nil {
		t.Fatal(err)
	}
	view, err = svc.AlertChartSignals(ctx, "BTCUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Alerts) != 0 || len(view.Signals) != 0 || view.Thresholds.BTCUSD != 200000 {
		t.Fatalf("chart replay did not follow saved threshold = %+v", view)
	}
}

func TestAlertChartSignalsExposeVWAPZone(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "chart-zone.db")
	now := time.Now().UTC().Truncate(time.Minute)
	candles := make([]domain.Candle, 0, 1440)
	for index := 0; index < 1440; index++ {
		price := 100 + float64(index%24)
		candles = append(candles, domain.Candle{Exchange: "binance", Symbol: "BTCUSDT", Time: now.Add(time.Duration(index-1439) * time.Minute), Open: price, High: price + 1, Low: price - 1, Close: price, VolumeUSD: 1000})
	}
	if err := st.UpsertCandles(ctx, candles); err != nil {
		t.Fatal(err)
	}
	view, err := svc.AlertChartSignals(ctx, "BTCUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if !view.Zone.Ready || view.Zone.PeriodMinutes != 240 || view.Zone.RangeHours != 24 || view.Zone.ZScoreThreshold != .8 || view.Zone.GreenZoneUpper >= view.Zone.RedZoneLower || view.Zone.UpperOpenPrice != view.Zone.RedZoneLower || view.Zone.LowerOpenPrice != view.Zone.GreenZoneUpper {
		t.Fatalf("chart VWAP zone = %+v", view.Zone)
	}
}

func TestAlertSignalRecalculationUsesSevenDayWindow(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "chart-recalculate.db")
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", base)
	if err := st.InsertLiquidation(ctx, alertTestEvent("recalculate-long", "BTCUSDT", "long", base, 120000)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTradeSignal(ctx, domain.TradeSignal{
		ID: "recalculate-value-area", AlertID: "value-area:recalculate-value-area", Symbol: "BTCUSDT",
		Kind: domain.SignalValueArea, Side: "long", LiquidationSide: "long", CreatedAt: base.Add(30 * time.Minute),
		ReferencePrice: 99, PositionEffect: "open", Boundary: "val", BoundaryPrice: 100, VAL: 100, VAH: 110,
	}); err != nil {
		t.Fatal(err)
	}
	svc.alerts.applyWatch([]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1}}, []domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: base}}, base, "")

	result, err := svc.RecalculateAlertSignalsForContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.WindowHours != 7*24 || result.SymbolCount != 1 || result.From.IsZero() || result.To.IsZero() || result.RecalculatedAt.IsZero() {
		t.Fatalf("unexpected recalculation result = %+v", result)
	}
	if result.AlertCount != 1 {
		t.Fatalf("the replay should include the recent alert = %+v", result)
	}
	if result.SignalCount != 1 {
		t.Fatalf("recalculation should produce the ready signal without peak-decay = %+v", result)
	}
	view, err := svc.AlertChartSignalsForContextWindow(ctx, "BTCUSDT", 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if view.ReplayHours != 7*24 || len(view.Alerts) != 1 {
		t.Fatalf("the chart window should be 7d = %+v", view)
	}
	replayed, ready, err := svc.AlertTimelineReplayed(ctx, "BTCUSDT", "", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if !ready || !replayed.Replayed || replayed.AlertCount != int64(result.AlertCount) || replayed.ValueAreaCount != 1 || replayed.TotalCount != int64(result.AlertCount+result.SignalCount+1) || len(replayed.Rows) != 1 {
		t.Fatalf("recalculation must populate replayed history: ready=%v page=%+v result=%+v", ready, replayed, result)
	}
	merged, ready, err := svc.AlertTimelineReplayed(ctx, "BTCUSDT", domain.SignalValueArea, 20, "")
	if err != nil || !ready || len(merged.Rows) != 1 || merged.ValueAreaCount != 1 || merged.Rows[0].Signal == nil || merged.Rows[0].Signal.ID != "recalculate-value-area" {
		t.Fatalf("recalculation must retain persisted value-area history: ready=%v page=%+v err=%v", ready, merged, err)
	}
}

// TestAlertSettingsRoundTripAndRestartReplay checks that a saved form keeps the stored
// bot token when a later submission leaves it blank, and that the restart warm start
// replays stored liquidations without handing an existing signal to Telegram twice.
func TestAlertSettingsRoundTripAndRestartReplay(t *testing.T) {
	ctx := context.Background()
	stored, cfg, st := alertTestService(t, "settings.db")
	base := time.Now().UTC().Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", base)
	stored.alerts.engine.SetClock(func() time.Time { return base })
	stored.alerts.applyWatch([]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1}},
		[]domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: base}}, base, "")
	if err := stored.RecordLiquidation(ctx, alertTestEvent("restore-long", "BTCUSDT", "long", base, 120000)); err != nil {
		t.Fatal(err)
	}
	stored.alerts.persist(ctx, stored.alerts.engine.Tick(base.Add(2*time.Minute)), true)

	saved, err := stored.SaveAlertSettings(ctx, domain.NotificationSettings{
		TelegramEnabled: true, TelegramToken: "123456:secret-token-value", TelegramChatID: "42",
		NotifyAlerts: true, NotifyAggressive: true, NotifySteady: false})
	if err != nil {
		t.Fatal(err)
	}
	if !saved.HasToken || saved.TokenSource != "database" || saved.TokenMask == "" ||
		saved.TokenMask == "123456:secret-token-value" {
		t.Fatalf("saved settings leaked or hid the token: %+v", saved)
	}
	again, err := stored.SaveAlertSettings(ctx, domain.NotificationSettings{
		TelegramEnabled: true, TelegramChatID: "42", NotifyAlerts: true})
	if err != nil {
		t.Fatal(err)
	}
	if again.TokenMask != saved.TokenMask || again.TokenSource != "database" {
		t.Fatalf("blank token submission changed the stored token: %+v", again)
	}
	if _, err = stored.SaveAlertSettings(ctx, domain.NotificationSettings{
		TelegramEnabled: true, TelegramToken: "bad-token", TelegramChatID: "42"}); err == nil {
		t.Fatal("malformed token was accepted")
	}
	if err = st.SaveAlertStrategySettings(ctx, domain.AlertStrategySettings{WindowMinutes: 5, BTCUSD: 300000, ETHUSD: 200000, OtherUSD: 100000}); err != nil {
		t.Fatal(err)
	}

	// A restart builds a second service on the same database. Its warm start replays
	// the stored liquidation, and the deterministic IDs keep the existing rows from
	// being stored or notified a second time.
	restarted := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	restarted.alerts.restoreSettings(ctx)
	restarted.alerts.restoreStrategySettings(ctx)
	restarted.alerts.engine.Watch([]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1}})
	restarted.alerts.seedFromHistory(ctx)
	if got := restarted.AlertSettings(); !got.TelegramEnabled || got.TokenMask != saved.TokenMask {
		t.Fatalf("restarted settings = %+v", got)
	}
	if got := restarted.AlertStrategySettings(); got.WindowMinutes != 5 || got.ETHUSD != 200000 || got.OtherUSD != 100000 {
		t.Fatalf("restarted strategy settings = %+v", got)
	}
	signals, err := restarted.AlertSignals(ctx, "", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if signals.SignalCount != 1 || signals.Rows[0].NotifyStatus == "filtered" || !strings.Contains(signals.Rows[0].FilterReason, "value_area_unavailable_bypassed") {
		t.Fatalf("replayed signals = %+v", signals.Rows)
	}
	alerts, err := restarted.AlertHistory(ctx, "", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if alerts.AlertCount != 1 {
		t.Fatalf("replayed alerts = %+v", alerts.Rows)
	}
}

func TestOrderSignalSettingsRoundTripAndOpeningCategoryFiltering(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := alertTestService(t, "order-signal-settings.db")
	initial := svc.AlertOrderSignalSettings()
	if !initial.Alerts || !initial.Aggressive || !initial.Steady || !initial.AlertsClose || !initial.AggressiveClose || !initial.SteadyClose {
		t.Fatalf("new order signal settings should default to enabled: %+v", initial)
	}
	saved, err := svc.SaveAlertOrderSignalSettings(ctx, domain.OrderSignalSettings{Alerts: false, Aggressive: true, Steady: false, AlertsClose: true, AggressiveClose: false, SteadyClose: true})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Alerts || !saved.Aggressive || saved.Steady || !saved.AlertsClose || saved.AggressiveClose || !saved.SteadyClose {
		t.Fatalf("saved order signal settings = %+v", saved)
	}
	if svc.alerts.orderSignalEnabled("alert") || !svc.alerts.orderSignalEnabled(domain.SignalAggressive) || svc.alerts.orderSignalEnabled(domain.SignalSteady) || !svc.alerts.orderCloseEnabled("alert") || svc.alerts.orderCloseEnabled(domain.SignalAggressive) || !svc.alerts.orderCloseEnabled(domain.SignalSteady) {
		t.Fatal("opening signal category filtering did not follow the saved settings")
	}
	restarted := New(svc.cfg, svc.store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	restarted.alerts.restoreSettings(ctx)
	if got := restarted.AlertOrderSignalSettings(); got.Alerts || !got.Aggressive || got.Steady || !got.AlertsClose || got.AggressiveClose || !got.SteadyClose {
		t.Fatalf("restarted order signal settings = %+v", got)
	}
}

func TestTenantIsolationSkipsProcessWideAlertRuntime(t *testing.T) {
	ctx := context.Background()
	svc, _, st := alertTestService(t, "tenant-alert-runtime.db")
	svc.cfg.AuthUsername = "admin"
	base := time.Now().UTC().Truncate(time.Second)
	svc.alerts.engine.SetClock(func() time.Time { return base })
	svc.alerts.applyWatch(
		[]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9}},
		[]domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9, UpdatedAt: base}},
		base, "")

	if err := svc.RecordLiquidation(ctx, alertTestEvent("tenant-root-disabled", "BTCUSDT", "short", base, 120000)); err != nil {
		t.Fatal(err)
	}
	page, err := st.LiquidationAlerts(ctx, "BTCUSDT", "", 10, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.AlertCount != 0 {
		t.Fatalf("tenant-isolated service must not create process-wide alerts: %+v", page.Rows)
	}
}

func TestOrderSignalCloseSwitchIsIndependentFromOpeningSwitch(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := alertTestService(t, "order-signal-close-switch.db")
	defer svc.Close()

	if _, err := svc.SaveAlertOrderSignalSettings(ctx, domain.OrderSignalSettings{
		Alerts: true, Aggressive: true, Steady: true,
		AlertsClose: false, AggressiveClose: false, SteadyClose: false,
	}); err != nil {
		t.Fatal(err)
	}
	for _, category := range []string{"alert", domain.SignalAggressive, domain.SignalSteady} {
		if !svc.alerts.orderSignalEnabled(category) {
			t.Fatalf("opening switch unexpectedly disabled for %s", category)
		}
		if svc.alerts.orderCloseEnabled(category) {
			t.Fatalf("close switch unexpectedly enabled for %s", category)
		}
	}
	if !svc.alerts.submitPrecloseWebhook(domain.TradeSignal{Kind: domain.SignalAggressive, Symbol: "BTCUSDT"}) {
		t.Fatal("disabled close switch should not block the opening path")
	}
}
