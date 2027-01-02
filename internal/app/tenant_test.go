package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/alert"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/notify"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestRestoreTelegramAlertTenantsBeforeFirstRequest(t *testing.T) {
	delivered := make(chan string, 2)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered <- r.FormValue("text")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer api.Close()
	svc, _, st := alertTestService(t, "telegram-startup.db")
	defer svc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc.cfg.AuthUsername = "owner"
	svc.cfg.TelegramAPIBase = api.URL
	svc.alertContext = ctx
	svc.SetAlertWatchPolicyResolver(func(user string) (AlertWatchPolicy, error) {
		if user == "owner" {
			return AlertWatchPolicy{MarketTurnoverLimit: 1}, nil
		}
		return AlertWatchPolicy{}, nil
	})
	svc.applyBackgroundCandidateSnapshot(domain.BackgroundSymbolSnapshot{
		Symbols: []domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1}, {Symbol: "ETHUSDT", Rank: 2}},
	}, false)
	for _, user := range []string{"owner", "subscriber", "disabled", "deleted", "off", "muted", "incomplete", "orders"} {
		if user != "deleted" {
			if err := st.CreateAuthUser(ctx, user, "unused", "user"); err != nil {
				t.Fatal(err)
			}
		}
		settings := domain.NotificationSettings{
			TelegramEnabled: user != "off" && user != "orders", TelegramToken: "1:fixture", TelegramChatID: "-1",
			NotifyAlerts: user != "muted", OrderSteadyClose: user == "orders",
		}
		if user == "incomplete" {
			settings.TelegramChatID = ""
		}
		if err := st.SaveAlertSettingsForTenant(ctx, user, settings); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetAuthUserState(ctx, "disabled", "user", true); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertLiquidation(ctx, alertTestEvent("replay", "BTCUSDT", "short", time.Now().UTC().Add(-time.Second), 150000)); err != nil {
		t.Fatal(err)
	}
	svc.restoreTelegramAlertTenants(ctx)
	owner, subscriber := svc.alertTenants["owner"], svc.alertTenants["subscriber"]
	if len(svc.alertTenants) != 2 || owner == nil || subscriber == nil {
		t.Fatal("only active Telegram subscribers should start before login")
	}
	if len(owner.watch) != 1 || len(subscriber.watch) != 2 {
		t.Fatal("startup lost the independent tenant watch lists")
	}
	page, err := owner.store.LiquidationAlerts(ctx, "", "", 10, "")
	if err != nil || len(page.Rows) != 1 || page.Rows[0].NotifyStatus != "restored" {
		t.Fatalf("startup must restore history silently: %v", err)
	}
	if !owner.notifier.Submit(notify.Task{Text: "live"}) {
		t.Fatal("restored notifier rejected a live task")
	}
	select {
	case msg := <-delivered:
		if msg != "live" {
			t.Fatal("unexpected message from replay")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("notification worker did not start")
	}
	if got, err := svc.alertRuntimeForContext(WithTenantID(ctx, "owner")); err != nil || got != owner {
		t.Fatal("first request must reuse the existing runtime")
	}
	settings, found, err := st.AlertSettingsForTenant(ctx, "orders")
	if err != nil || !found || !settings.OrderSteadyClose || settings.TelegramEnabled {
		t.Fatal("startup changed an order-only account")
	}
}

func TestTenantAlertSettingsAreIsolated(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-settings.db")
	defer svc.Close()
	ctx := context.Background()
	alice := WithTenantID(ctx, "alice")
	bob := WithTenantID(ctx, "bob")

	if _, err := svc.SaveAlertSettingsForContext(alice, domain.NotificationSettings{
		TelegramEnabled: false, TelegramToken: "12345:alice-secret", TelegramChatID: "-1001",
		NotifyAlerts: true, NotifyAggressive: false, NotifySteady: true,
		OrderAlerts: false, OrderAggressive: false, OrderSteady: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveAlertStrategySettingsForContext(alice, domain.AlertStrategySettings{WindowMinutes: 7, BTCUSD: 300000, ETHUSD: 200000, OtherUSD: 150000, VWAPFilterEnabled: false, DonchianFilterEnabled: true, ValueAreaFilterEnabled: false, BlockOpen0800To0900: false, BlockOpen1600To1700: true, BlockOpen2130To2230: false}); err != nil {
		t.Fatal(err)
	}

	bobSettings, err := svc.AlertSettingsForContext(bob)
	if err != nil {
		t.Fatal(err)
	}
	if bobSettings.TelegramChatID == "-1001" || bobSettings.OrderAggressive != true {
		t.Fatalf("bob inherited alice settings: %+v", bobSettings)
	}
	bobStrategy, err := svc.AlertStrategySettingsForContext(bob)
	if err != nil {
		t.Fatal(err)
	}
	if bobStrategy.WindowMinutes == 7 || bobStrategy.BTCUSD == 300000 || !bobStrategy.VWAPFilterEnabled || !bobStrategy.DonchianFilterEnabled || !bobStrategy.ValueAreaFilterEnabled || !bobStrategy.BlockOpen0800To0900 || !bobStrategy.BlockOpen1600To1700 || !bobStrategy.BlockOpen2130To2230 {
		t.Fatalf("bob inherited alice strategy: %+v", bobStrategy)
	}

	aliceSettings, err := svc.AlertSettingsForContext(alice)
	if err != nil {
		t.Fatal(err)
	}
	if aliceSettings.TelegramChatID != "-1001" || aliceSettings.NotifyAggressive || !aliceSettings.NotifySteady || aliceSettings.OrderAggressive {
		t.Fatalf("alice settings did not round trip: %+v", aliceSettings)
	}
	aliceStrategy, err := svc.AlertStrategySettingsForContext(alice)
	if err != nil {
		t.Fatal(err)
	}
	if aliceStrategy.WindowMinutes != 7 || aliceStrategy.BTCUSD != 300000 || aliceStrategy.VWAPFilterEnabled || !aliceStrategy.DonchianFilterEnabled || aliceStrategy.ValueAreaFilterEnabled || aliceStrategy.BlockOpen0800To0900 || !aliceStrategy.BlockOpen1600To1700 || aliceStrategy.BlockOpen2130To2230 {
		t.Fatalf("alice strategy did not round trip: %+v", aliceStrategy)
	}
}

func TestTenantAlertHistoryIsIsolated(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-history.db")
	defer svc.Close()
	ctx := context.Background()
	alice := WithTenantID(ctx, "alice")
	bob := WithTenantID(ctx, "bob")
	rtm, err := svc.alertRuntimeForContext(alice)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	rtm.persist(ctx, alert.Result{
		Alerts:  []domain.LiquidationAlert{{ID: "alice-alert", Symbol: "BTCUSDT", Side: "long", TradeSide: "long", TriggeredAt: at, Status: domain.AlertStateWatching}},
		Signals: []domain.TradeSignal{{ID: "alice-signal", AlertID: "alice-alert", Symbol: "BTCUSDT", Kind: domain.SignalAggressive, Side: "long", LiquidationSide: "long", CreatedAt: at}},
	}, false)

	alicePage, err := svc.AlertTimeline(alice, "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	aliceStoredPage, err := svc.AlertTimelineStoredForContext(alice, "", "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	bobPage, err := svc.AlertTimeline(bob, "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	bobStoredPage, err := svc.AlertTimelineStoredForContext(bob, "", "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if alicePage.TotalCount != 2 || aliceStoredPage.TotalCount != 2 || bobPage.TotalCount != 0 || bobStoredPage.TotalCount != 0 {
		t.Fatalf("tenant history was not isolated: alice=%+v alice_stored=%+v bob=%+v bob_stored=%+v", alicePage, aliceStoredPage, bobPage, bobStoredPage)
	}
}

func TestStoredTenantAlertTimelineReadsExistingStoreWithoutStartingRuntime(t *testing.T) {
	svc, _, st := alertTestService(t, "stored-tenant-history.db")
	defer svc.Close()
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveLiquidationAlert(ctx, domain.LiquidationAlert{ID: "shared-alert", Symbol: "BTCUSDT", Side: "long", TradeSide: "long", TriggeredAt: at, Status: domain.AlertStateWatching}); err != nil {
		t.Fatal(err)
	}
	tenantStore, err := store.Open(svc.alertTenantStorePath("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenantStore.SaveLiquidationAlert(ctx, domain.LiquidationAlert{ID: "alice-alert", Symbol: "BTCUSDT", Side: "short", TradeSide: "short", TriggeredAt: at, Status: domain.AlertStateWatching}); err != nil {
		_ = tenantStore.Close()
		t.Fatal(err)
	}
	if err := tenantStore.Close(); err != nil {
		t.Fatal(err)
	}
	page, err := svc.AlertTimelineStoredForContext(WithTenantID(ctx, "alice"), "BTCUSDT", "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalCount != 1 || len(page.Rows) != 1 || page.Rows[0].Alert == nil || page.Rows[0].Alert.ID != "alice-alert" {
		t.Fatalf("stored tenant history was not isolated: %+v", page)
	}
	svc.alertTenantsMu.Lock()
	_, started := svc.alertTenants["alice"]
	svc.alertTenantsMu.Unlock()
	if started {
		t.Fatal("stored history read must not start the tenant alert runtime")
	}
}

func TestStoredLegacyAlertTimelineReadsSharedHistoryWithoutImporting(t *testing.T) {
	svc, _, st := alertTestService(t, "stored-legacy-history.db")
	defer svc.Close()
	svc.cfg.AuthUsername = "admin"
	at := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveLiquidationAlert(context.Background(), domain.LiquidationAlert{ID: "legacy-alert", Symbol: "BTCUSDT", Side: "long", TradeSide: "long", TriggeredAt: at, Status: domain.AlertStateWatching}); err != nil {
		t.Fatal(err)
	}
	page, err := svc.AlertTimelineStoredForContext(WithTenantID(context.Background(), "admin"), "BTCUSDT", "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalCount != 1 || len(page.Rows) != 1 || page.Rows[0].Alert == nil || page.Rows[0].Alert.ID != "legacy-alert" {
		t.Fatalf("legacy stored history was not available: %+v", page)
	}
	svc.alertTenantsMu.Lock()
	_, started := svc.alertTenants["admin"]
	svc.alertTenantsMu.Unlock()
	if started {
		t.Fatal("legacy stored history read must not start or import into the tenant runtime")
	}
}

func TestTenantAlertHistoryIsDerivedFromSharedMarketEvents(t *testing.T) {
	svc, _, st := alertTestService(t, "tenant-derived-history.db")
	defer svc.Close()
	ctx := context.Background()
	at := time.Now().UTC().Add(-30 * time.Second).Truncate(time.Second)
	svc.alerts.applyWatch(
		[]alert.WatchEntry{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9}},
		[]domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1, QuoteVolumeUSD: 1e9, UpdatedAt: at}},
		at, "")
	if err := st.InsertLiquidation(ctx, alertTestEvent("shared-market-event", "BTCUSDT", "short", at, 150000)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAlertStrategySettingsForTenant(ctx, "alice", domain.AlertStrategySettings{
		WindowMinutes: 3, BTCUSD: 100000, ETHUSD: 200000, OtherUSD: 100000,
		VWAPRangeHours: 24, VWAPMinDrawdownPct: 2.2, VWAPDonchianPct: 35,
		BlockOpen0800To0900: true, BlockOpen1600To1700: false, BlockOpen2130To2230: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAlertStrategySettingsForTenant(ctx, "bob", domain.AlertStrategySettings{
		WindowMinutes: 3, BTCUSD: 200000, ETHUSD: 200000, OtherUSD: 100000,
		VWAPRangeHours: 24, VWAPMinDrawdownPct: 2.2, VWAPDonchianPct: 35,
		BlockOpen0800To0900: false, BlockOpen1600To1700: true, BlockOpen2130To2230: false,
	}); err != nil {
		t.Fatal(err)
	}
	aliceStrategy, found, err := st.AlertStrategySettingsForTenant(ctx, "alice")
	if err != nil || !found || !aliceStrategy.BlockOpen0800To0900 || aliceStrategy.BlockOpen1600To1700 || !aliceStrategy.BlockOpen2130To2230 {
		t.Fatalf("alice strategy blocks were not isolated: %+v found=%v err=%v", aliceStrategy, found, err)
	}
	bobStrategy, found, err := st.AlertStrategySettingsForTenant(ctx, "bob")
	if err != nil || !found || bobStrategy.BlockOpen0800To0900 || !bobStrategy.BlockOpen1600To1700 || bobStrategy.BlockOpen2130To2230 {
		t.Fatalf("bob strategy blocks were not isolated: %+v found=%v err=%v", bobStrategy, found, err)
	}

	alice := WithTenantID(ctx, "alice")
	page, err := svc.AlertTimeline(alice, "BTCUSDT", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalCount != 1 || len(page.Rows) != 1 || page.Rows[0].Alert == nil || page.Rows[0].Alert.ThresholdUSD != 100000 {
		t.Fatalf("alice did not derive a private alert from the shared event: %+v", page)
	}

	bob := WithTenantID(ctx, "bob")
	bobPage, err := svc.AlertTimeline(bob, "BTCUSDT", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if bobPage.TotalCount != 0 {
		t.Fatalf("bob incorrectly derived an alert below its threshold: %+v", bobPage)
	}

	publicPage, err := svc.AlertTimeline(ctx, "BTCUSDT", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if publicPage.TotalCount != 0 {
		t.Fatalf("public market store unexpectedly exposed tenant alert history: %+v", publicPage)
	}
}

func TestLegacyTenantImportsSharedAlertHistory(t *testing.T) {
	svc, _, st := alertTestService(t, "legacy-history-import.db")
	defer svc.Close()
	svc.cfg.AuthUsername = "admin"
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	if _, err := st.SaveLiquidationAlert(ctx, domain.LiquidationAlert{
		ID: "legacy-admin-alert", Symbol: "BTCUSDT", Side: "long", TradeSide: "long",
		TriggeredAt: at, Status: domain.AlertStateWatching, GammaIgnored: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTradeSignal(ctx, domain.TradeSignal{
		ID: "legacy-admin-signal", AlertID: "legacy-admin-alert", Symbol: "BTCUSDT",
		Kind: domain.SignalAggressive, Side: "long", LiquidationSide: "long", CreatedAt: at.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	page, err := svc.AlertTimeline(WithTenantID(ctx, "admin"), "", "", 20, "")
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalCount != 2 || page.AlertCount != 1 || page.AggressiveCount != 1 {
		t.Fatalf("legacy admin history was not imported: %+v", page)
	}
}
