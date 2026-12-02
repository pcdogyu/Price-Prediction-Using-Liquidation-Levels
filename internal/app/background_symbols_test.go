package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestBackgroundCandidateSnapshotSupportsLargeRanksAndKeepsTenantExceptionsTransient(t *testing.T) {
	svc, _, _ := alertTestService(t, "large-background-symbols.db")
	defer svc.Close()

	at := time.Now().UTC()
	rows := make([]domain.WatchSymbol, 501)
	for i := range rows {
		rows[i] = domain.WatchSymbol{Symbol: fmt.Sprintf("R%03dUSDT", i), Rank: i + 1, UpdatedAt: at}
	}
	snapshot := domain.BackgroundSymbolSnapshot{
		Symbols: rows, BaseCount: len(rows), RefreshedAt: at,
		TenantExceptionSymbols: map[string][]string{"alice": {"ETHUSDT"}},
	}
	if !validBackgroundCandidateSnapshot(snapshot) {
		t.Fatal("a valid 501-pair scope must not be rejected by the legacy 50-pair cap")
	}
	svc.applyBackgroundCandidateSnapshot(snapshot, false)

	snapshot.TenantExceptionSymbols["alice"][0] = "SOLUSDT"
	loaded := svc.backgroundCandidateSnapshot()
	if got := loaded.TenantExceptionSymbols["alice"][0]; got != "ETHUSDT" {
		t.Fatalf("snapshot did not copy tenant exceptions: %q", got)
	}
	payload, err := json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(payload, []byte("alice")) {
		t.Fatalf("tenant identifiers must not be persisted in shared candidate snapshots: %s", payload)
	}
}
