package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestTenantAlertWatchesUseMarketScopeAndWhitelistIndependently(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-watch-policy.db")
	defer svc.Close()

	at := time.Now().UTC()
	rows := []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: at},
		{Symbol: "ETHUSDT", Rank: 20, UpdatedAt: at},
		{Symbol: "SOLUSDT", Rank: 21, UpdatedAt: at},
		{Symbol: "XRPUSDT", Rank: 4, UpdatedAt: at},
	}
	svc.alerts.applyWatch(rowsToEntries(rows), rows, at, "")

	policies := map[string]AlertWatchPolicy{
		"alice": {MarketTurnoverLimit: 20, CoinpairWhitelist: []string{"eth-usdt"}},
		"bob":   {MarketTurnoverLimit: 5, CoinpairWhitelist: []string{"xrp"}},
	}
	svc.SetAlertWatchPolicyResolver(func(tenantID string) (AlertWatchPolicy, error) {
		return policies[tenantID], nil
	})

	alice, err := svc.alertRuntimeForContext(WithTenantID(context.Background(), "alice"))
	if err != nil {
		t.Fatal(err)
	}
	bob, err := svc.alertRuntimeForContext(WithTenantID(context.Background(), "bob"))
	if err != nil {
		t.Fatal(err)
	}
	if got := alertRuntimeWatchSymbols(alice); !reflect.DeepEqual(got, []string{"ETHUSDT"}) {
		t.Fatalf("alice watch symbols=%v, want only whitelisted symbol within top 20", got)
	}
	if got := alertRuntimeWatchSymbols(bob); !reflect.DeepEqual(got, []string{"XRPUSDT"}) {
		t.Fatalf("bob watch symbols=%v, want only bob's whitelisted symbol", got)
	}

	policies["alice"] = AlertWatchPolicy{MarketTurnoverLimit: 20, CoinpairWhitelist: []string{"sol"}}
	svc.RefreshTenantAlertWatches()
	if got := alertRuntimeWatchSymbols(alice); len(got) != 0 {
		t.Fatalf("alice still watches a pair outside top 20: %v", got)
	}
	if got := alertRuntimeWatchSymbols(bob); !reflect.DeepEqual(got, []string{"XRPUSDT"}) {
		t.Fatalf("alice's policy update changed bob's watch: %v", got)
	}
}

func TestProtectedPairsRemainMonitoredOutsideRankAndWhitelist(t *testing.T) {
	rows := []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1},
		{Symbol: "SOLUSDT", Rank: 2},
		{Symbol: "ETHUSDT", Rank: 21},
	}
	policy := AlertWatchPolicy{
		MarketTurnoverLimit: 10,
		CoinpairWhitelist:   []string{"BTC"},
		ProtectedSymbols:    []string{"ETH-USDT"},
	}
	got := filterAlertWatchRows(rows, policy)
	want := []domain.WatchSymbol{rows[0], rows[2]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered rows=%+v, want protected exception plus whitelisted top-rank pair %+v", got, want)
	}
}

func TestAlertOverviewPublishesTenantOrderScopeAndExceptionCount(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-watch-overview.db")
	defer svc.Close()

	at := time.Now().UTC()
	rows := []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: at},
		{Symbol: "SOLUSDT", Rank: 2, UpdatedAt: at},
		{Symbol: "ETHUSDT", Rank: 21, UpdatedAt: at},
	}
	svc.applyBackgroundCandidateSnapshot(domain.BackgroundSymbolSnapshot{
		Symbols: rows, BaseCount: len(rows), RefreshedAt: at,
		TenantExceptionSymbols: map[string][]string{"alice": {"ETHUSDT"}},
	}, false)
	svc.SetAlertWatchPolicyResolver(func(string) (AlertWatchPolicy, error) {
		return AlertWatchPolicy{MarketTurnoverLimit: 10, MarketTurnoverScope: "top10", CoinpairWhitelist: []string{"BTC"}}, nil
	})

	view, err := svc.Alerts(WithTenantID(context.Background(), "alice"))
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Monitor) != 2 || view.WatchScope != "top10" || view.WatchScopeLabel != "前 10" || view.WatchExceptions != 1 {
		t.Fatalf("tenant alert overview did not reflect its order scope: %+v", view)
	}
	if !strings.Contains(view.Method, "排名范围前 10") {
		t.Fatalf("monitor description omitted the tenant order scope: %s", view.Method)
	}
}

func TestRootAlertScopeDoesNotTruncateOtherTenantCandidatePool(t *testing.T) {
	svc, _, _ := alertTestService(t, "root-scope-tenant-watch.db")
	defer svc.Close()

	at := time.Now().UTC()
	rows := []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: at},
		{Symbol: "ETHUSDT", Rank: 10, UpdatedAt: at},
		{Symbol: "SOLUSDT", Rank: 20, UpdatedAt: at},
	}
	svc.applyBackgroundCandidateSnapshot(domain.BackgroundSymbolSnapshot{Symbols: rows, BaseCount: len(rows), RefreshedAt: at}, false)
	svc.SetAlertWatchPolicyResolver(func(tenantID string) (AlertWatchPolicy, error) {
		if tenantID == "alice" {
			return AlertWatchPolicy{MarketTurnoverLimit: 20, MarketTurnoverScope: "top20"}, nil
		}
		return AlertWatchPolicy{MarketTurnoverLimit: 5, MarketTurnoverScope: "top5"}, nil
	})
	alice, err := svc.alertRuntimeForContext(WithTenantID(context.Background(), "alice"))
	if err != nil {
		t.Fatal(err)
	}

	rootRows := filterAlertWatchRows(rows, AlertWatchPolicy{MarketTurnoverLimit: 5, MarketTurnoverScope: "top5"})
	svc.alerts.applyTenantWatch(rowsToEntries(rootRows), rootRows, at, "", AlertWatchPolicy{MarketTurnoverLimit: 5, MarketTurnoverScope: "top5"})
	if got := alertRuntimeWatchSymbols(alice); !reflect.DeepEqual(got, []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}) {
		t.Fatalf("root's top-5 policy truncated Alice's top-20 watch: %v", got)
	}
}

func TestTenantAlertWatchPolicyFailureClearsTenantWatch(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-watch-policy-failure.db")
	defer svc.Close()

	rows := []domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1}}
	svc.alerts.applyWatch(rowsToEntries(rows), rows, time.Now().UTC(), "")
	svc.SetAlertWatchPolicyResolver(func(string) (AlertWatchPolicy, error) {
		return AlertWatchPolicy{}, errors.New("tenant config unavailable")
	})
	rtm, err := svc.alertRuntimeForContext(WithTenantID(context.Background(), "alice"))
	if err != nil {
		t.Fatal(err)
	}
	if got := rtm.engine.WatchCount(); got != 0 {
		t.Fatalf("tenant watch count after policy error=%d, want 0", got)
	}
}

func TestTenantValueAreaMonitorUsesFilteredWatchList(t *testing.T) {
	svc, _, _ := alertTestService(t, "tenant-value-area-watch.db")
	defer svc.Close()

	at := time.Now().UTC()
	rows := []domain.WatchSymbol{
		{Symbol: "BTCUSDT", Rank: 1, UpdatedAt: at},
		{Symbol: "ETHUSDT", Rank: 2, UpdatedAt: at},
		{Symbol: "SOLUSDT", Rank: 21, UpdatedAt: at},
	}
	svc.applyBackgroundCandidateSnapshot(domain.BackgroundSymbolSnapshot{Symbols: rows, BaseCount: len(rows), RefreshedAt: at}, false)
	filtered := filterAlertWatchRows(rows, AlertWatchPolicy{MarketTurnoverLimit: 20, CoinpairWhitelist: []string{"eth"}})
	rtm := svc.newAlertRuntime()
	rtm.applyWatch(rowsToEntries(filtered), filtered, at, "")

	for symbol, want := range map[string]bool{"BTCUSDT": false, "ETHUSDT": true, "SOLUSDT": false} {
		if got := rtm.shouldMonitorValueAreaSymbol(symbol); got != want {
			t.Errorf("shouldMonitorValueAreaSymbol(%q)=%v, want %v", symbol, got, want)
		}
	}
}

func alertRuntimeWatchSymbols(rtm *alertRuntime) []string {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	symbols := make([]string, 0, len(rtm.watch))
	for _, row := range rtm.watch {
		symbols = append(symbols, row.Symbol)
	}
	return symbols
}
