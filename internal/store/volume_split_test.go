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

func TestVolumeSnapshotRetentionIndependentOfMarketHistory(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2028, 3, 1, 3, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	cutoff := now.AddDate(0, 0, -365)
	for _, mode := range []string{"unified", "split"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			volumePath := ""
			if mode == "split" {
				volumePath = filepath.Join(dir, "volume.db")
			}
			st, err := OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase(filepath.Join(dir, "main.db"), "", "", "", volumePath)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			for symbol, interval := range map[string]time.Duration{"ETHUSDT": time.Minute, "BTCUSDT": 5 * time.Minute} {
				poc := 100.25
				for _, at := range []time.Time{cutoff.Add(-time.Millisecond), cutoff, cutoff.Add(interval), now.AddDate(0, 0, -181)} {
					snapshot := domain.VolumeProfileSnapshot{Symbol: symbol, Time: at, SessionStart: at.Truncate(24 * time.Hour), VAL: 99, VAH: 101, POC: &poc, Complete: true}
					if err := st.SaveVolumeProfileSnapshot(ctx, snapshot); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := st.PruneBefore(ctx, now.AddDate(0, 0, -180)); err != nil {
				t.Fatal(err)
			}
			if removed, err := st.PruneVolumeProfileSnapshots(ctx, now); err != nil || removed != 2 {
				t.Fatalf("removed %d expired snapshots, want 2: %v", removed, err)
			}
			for _, symbol := range []string{"ETHUSDT", "BTCUSDT"} {
				rows, err := st.VolumeProfileSnapshots(ctx, symbol, cutoff.Add(-time.Hour), now)
				if err != nil || len(rows) != 3 || !rows[0].Time.Equal(cutoff) || rows[0].VAL != 99 || rows[0].VAH != 101 || rows[0].POC == nil || *rows[0].POC != 100.25 {
					t.Fatalf("%s retained snapshots=%+v err=%v", symbol, rows, err)
				}
			}
		})
	}
}

func TestVolumeSnapshotPOCMigratesWithoutReplacingOldSamples(t *testing.T) {
	for _, mode := range []string{"unified", "split"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			mainPath, volumePath := filepath.Join(dir, "main.db"), ""
			legacyPath := mainPath
			if mode == "split" {
				volumePath = filepath.Join(dir, "volume.db")
				legacyPath = volumePath
			}
			db, err := sql.Open("sqlite", legacyPath)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.Exec(`
CREATE TABLE volume_profile_snapshots(symbol TEXT NOT NULL,ts INTEGER NOT NULL,session_ts INTEGER NOT NULL,val REAL NOT NULL,vah REAL NOT NULL,total_volume_usd REAL NOT NULL,complete INTEGER NOT NULL,PRIMARY KEY(symbol,ts));
INSERT INTO volume_profile_snapshots VALUES('ETHUSDT',60123,1,99,101,200,1);`)
			db.Close()
			if err != nil {
				t.Fatal(err)
			}

			read := func(st *Store, count int) []domain.VolumeProfileSnapshot {
				t.Helper()
				rows, err := st.VolumeProfileSnapshots(t.Context(), "ETHUSDT", time.UnixMilli(0), time.UnixMilli(180000))
				if err != nil || len(rows) != count || rows[0].POC != nil || rows[0].Time.UnixMilli() != 60123 || rows[0].VAL != 99 || rows[0].VAH != 101 {
					t.Fatalf("legacy sample changed: %+v, err=%v", rows, err)
				}
				return rows
			}
			legacy, err := OpenReadOnly(legacyPath)
			if err != nil {
				t.Fatal(err)
			}
			read(legacy, 1)
			legacy.Close()

			open := func() *Store {
				t.Helper()
				st, err := OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase(mainPath, "", "", "", volumePath)
				if err != nil {
					t.Fatal(err)
				}
				return st
			}
			st := open()
			next := read(st, 1)[0]
			next.Time = next.Time.Add(time.Minute)
			poc := 100.25
			next.POC = &poc
			missing := next
			missing.POC = nil
			if err := st.SaveVolumeProfileSnapshots(t.Context(), []domain.VolumeProfileSnapshot{next, missing}); err != nil {
				t.Fatal(err)
			}
			st.Close()
			reopened := open()
			defer reopened.Close()
			saved := read(reopened, 2)[1]
			if !saved.Time.Equal(next.Time) || saved.POC == nil || *saved.POC != poc {
				t.Fatalf("POC lost on retry or reopen: %+v", saved)
			}
		})
	}
}

func TestOpenWithVolumeDatabaseRoutesProfileWrites(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "liquidation.db")
	volumePath := filepath.Join(dir, "volume.db")
	st, err := OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase(mainPath, "", "", "", volumePath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	start := time.UnixMilli(1_700_000_000_000).UTC()
	trades := []domain.AggregateTrade{{ID: 1, Symbol: "BTCUSDT", Time: start.Add(time.Minute), Price: 100, PriceText: "100", Quantity: 2}}
	if err := st.ApplyAggregateTrades(ctx, "BTCUSDT", start, trades, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveVolumeProfileSnapshot(ctx, domain.VolumeProfileSnapshot{Symbol: "BTCUSDT", Time: start.Add(time.Minute), SessionStart: start, VAL: 99, VAH: 101, TotalVolumeUSD: 200, Complete: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkArchiveImport(ctx, "BTCUSDT", start, "complete", ""); err != nil {
		t.Fatal(err)
	}

	mainDB, err := sql.Open("sqlite", mainPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer mainDB.Close()
	volumeDB, err := sql.Open("sqlite", volumePath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer volumeDB.Close()
	for _, table := range []string{"volume_profile_levels", "volume_profile_cursors", "volume_profile_snapshots", "volume_archive_imports"} {
		var mainCount, volumeCount int
		if err := mainDB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&mainCount); err != nil {
			t.Fatal(err)
		}
		if err := volumeDB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&volumeCount); err != nil {
			t.Fatal(err)
		}
		if mainCount != 0 || volumeCount != 1 {
			t.Fatalf("table %s main=%d volume=%d", table, mainCount, volumeCount)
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

func TestVolumeProfileLevelsAndCursorShareOneReadSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "volume.db")
	writer, err := OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase(filepath.Join(dir, "main.db"), "", "", "", path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	const symbol = "ETHUSDT"
	const batches = 100
	apply := func(id int64) error {
		trade := domain.AggregateTrade{ID: id, Symbol: symbol, Time: start.Add(time.Duration(id) * time.Millisecond), Price: 100, Quantity: 1}
		return writer.ApplyAggregateTrades(ctx, symbol, start, []domain.AggregateTrade{trade}, true)
	}
	if err := apply(1); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for id := int64(2); id <= batches; id++ {
			if err := apply(id); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	// Each batch adds exactly $100 to the same level and advances both
	// cursor fields by one. The writer may commit while the reader scans.
	for {
		levels, id, through, complete, err := reader.VolumeProfileLevels(ctx, symbol, start)
		if err != nil || len(levels) != 1 || !complete || levels[0].VolumeUSD != float64(id)*100 || !through.Equal(start.Add(time.Duration(id)*time.Millisecond)) {
			cancel()
			t.Fatalf("inconsistent profile: levels=%v id=%d through=%v complete=%t err=%v writer=%v", levels, id, through, complete, err, <-done)
		}
		if id == batches {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			break
		}
	}
}
