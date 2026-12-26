package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/coinglass"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

// TestDailyMaintenanceBoundsCapturesAndGammaHistory is the disk-hygiene contract:
// browser captures move into SQLite and Deribit Gamma history stays inside
// its rolling window.
func TestDailyMaintenanceBoundsCapturesAndGammaHistory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "maintenance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	captures := filepath.Join(dir, "captures")
	if err = os.MkdirAll(captures, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	stamp := func(at time.Time) string { return at.Format("20060102T150405.000000000Z") }
	expired := filepath.Join(captures, "coinglass-"+stamp(now.Add(-4*24*time.Hour))+".json")
	current := filepath.Join(captures, "coinglass-"+stamp(now.Add(-time.Minute))+".json")
	latest := filepath.Join(captures, "latest.json")
	for path, at := range map[string]time.Time{expired: now.Add(-4 * 24 * time.Hour), current: now.Add(-time.Minute), latest: now.Add(-time.Minute)} {
		data, err := json.Marshal(coinglass.Result{CapturedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := now.Add(-4 * 24 * time.Hour)
	if err = os.Chtimes(expired, past, past); err != nil {
		t.Fatal(err)
	}

	value := 0.4
	expiredPoint := domain.OptionGammaPoint{Symbol: "BTCUSDT", Underlying: "BTC", Source: "deribit", Time: now.Add(-15 * 24 * time.Hour), Gamma: &value, Contracts: 80, SelectedContracts: 80, EligibleContracts: 100, State: "ok"}
	currentPoint := expiredPoint
	currentPoint.Time = now.Add(-time.Minute)
	archivePoint := expiredPoint
	archivePoint.Time = now.Add(-13 * 24 * time.Hour).Truncate(30 * time.Minute)
	redundantArchivePoint := archivePoint
	redundantArchivePoint.Time = archivePoint.Time.Add(5 * time.Minute)
	for _, point := range []domain.OptionGammaPoint{expiredPoint, archivePoint, redundantArchivePoint, currentPoint} {
		if err = st.SaveOptionGamma(ctx, point); err != nil {
			t.Fatal(err)
		}
	}

	s := New(config.Config{CoinGlassCaptureDir: captures, BackfillDays: 180}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.runDailyMaintenance(ctx)

	if _, statErr := os.Stat(expired); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expired capture survived maintenance: %v", statErr)
	}
	for _, path := range []string{current, latest} {
		if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("%s should be removed after archival: %v", path, statErr)
		}
	}
	if currentCapture, err := s.cg.Latest(); err != nil || !currentCapture.CapturedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("latest capture after cleanup: %+v %v", currentCapture, err)
	}
	points, err := st.OptionGammaHistory(ctx, "BTCUSDT", now.Add(-time.Duration(domain.OptionGammaMaxHours)*time.Hour), now)
	if err != nil || len(points) != 2 || !points[0].Time.Equal(archivePoint.Time) || !points[1].Time.Equal(currentPoint.Time) {
		t.Fatalf("gamma window=%d points=%v err=%v", domain.OptionGammaMaxHours, points, err)
	}
}
