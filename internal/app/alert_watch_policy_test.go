package app

import (
	"context"
	"errors"
	"reflect"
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
