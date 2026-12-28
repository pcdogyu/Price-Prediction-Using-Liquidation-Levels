package storage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestQuantGlassSnapshotsBySlot(t *testing.T) {
	ctx := context.Background()
	slot := time.Date(2026, 12, 28, 16, 10, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	next := slot.Add(10 * time.Minute)
	for _, backend := range []string{"sqlite", "json", "memory"} {
		t.Run(backend, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "orders")
			open := func(name string) *OrderStore {
				t.Helper()
				var s *OrderStore
				var err error
				switch backend {
				case "sqlite":
					s, err = NewSQLiteOrderStore(name+".db", "")
				case "json":
					s, err = NewOrderStore(name + ".json")
				default:
					s, err = NewOrderStore("")
				}
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := open(path)
			payload := []byte(`{"gamma":0,"val":18,"vah":20,"poc":19}`)
			if err := s.FinishQuantGlassRun(ctx, slot, "ETHUSDT", "failed", "unclaimed", slot, payload); err == nil {
				t.Fatal("unclaimed decision accepted")
			}
			// Record out of time order to check ordering on both backends.
			for _, d := range []struct {
				at             time.Time
				symbol, status string
			}{
				{next, "BTCUSDT", "failed"}, {slot, "ETHUSDT", "skipped"},
			} {
				claimed, err := s.ClaimScheduledRun(ctx, "quantglass", d.at.UTC().Format(time.RFC3339), d.at)
				if err != nil || !claimed {
					t.Fatalf("claimed=%v, err=%v", claimed, err)
				}
				if err := s.FinishQuantGlassRun(ctx, d.at, d.symbol, d.status, "decision", d.at.Add(time.Second), payload); err != nil {
					t.Fatal(err)
				}
			}
			payload[0] = 'X'
			if err := s.FinishQuantGlassRun(ctx, slot, "BTCUSDT", "submitted", "duplicate", next, []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
			if backend != "memory" {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s = open(path)
			}
			defer s.Close()
			if backend == "sqlite" {
				// Strategy decisions must survive routine cleanup even after a year.
				cutoff := slot.AddDate(0, 0, 366)
				if _, _, err := s.PruneRetention(ctx, cutoff, cutoff); err != nil {
					t.Fatal(err)
				}
			}
			if claimed, err := s.ClaimScheduledRun(ctx, "quantglass", slot.UTC().Format(time.RFC3339), slot); err != nil || claimed {
				t.Fatalf("duplicate claim=%v err=%v", claimed, err)
			}
			end := next.Add(time.Minute)
			read := func(symbol string, before time.Time, limit, want int) []QuantGlassSnapshot {
				t.Helper()
				rows, err := s.QuantGlassSnapshots(ctx, symbol, slot, before, limit)
				if err != nil || len(rows) != want {
					t.Fatalf("%s returned %d snapshots, want %d: %v", symbol, len(rows), want, err)
				}
				return rows
			}
			both := read("", end, 10, 2)
			if r := both[0]; !r.Slot.Equal(slot) || !r.FinishedAt.Equal(slot.Add(time.Second)) || r.Symbol != "ETHUSDT" || r.Status != "skipped" || r.Message != "decision" {
				t.Fatal(r)
			}
			if !both[1].Slot.Equal(next) || both[1].Status != "failed" {
				t.Fatal(both[1])
			}
			both[0].Payload[0] = 'X'
			var market map[string]float64
			if err := json.Unmarshal(read("ethusdt", end, 10, 1)[0].Payload, &market); err != nil || len(market) != 4 || market["poc"] != 19 {
				t.Fatal(market, err)
			}
			read("", next, 10, 1)
			read("", end, 1, 1)
			if _, err := s.QuantGlassSnapshots(ctx, "", slot, end, 5001); err == nil {
				t.Fatal("unbounded query accepted")
			}
			other := open(path + "-other")
			defer other.Close()
			if rows, err := other.QuantGlassSnapshots(ctx, "", slot, end, 10); err != nil || len(rows) != 0 {
				t.Fatalf("unexpected data for another tenant: %v, %v", rows, err)
			}
		})
	}
}

func TestQuantGlassSnapshotFailureLeavesClaimIntact(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orders.db")
	slot := time.Now().UTC().Truncate(10 * time.Minute)
	stamp := slot.Format(time.RFC3339)
	s, err := NewSQLiteOrderStore(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimScheduledRun(ctx, "quantglass", stamp, slot); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// A pre-upgrade order database has the regular scheduler table only.
	if _, err := s.db.Exec("DROP TABLE tvbot_quantglass_snapshots"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewSQLiteOrderStore(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec(`CREATE TRIGGER fail_store BEFORE INSERT ON tvbot_quantglass_snapshots
		BEGIN SELECT RAISE(ABORT, 'write failed'); END`); err != nil {
		t.Fatal(err)
	}
	finish := func(data string) error {
		return s.FinishQuantGlassRun(ctx, slot, "ETHUSDT", "submitted", "ordered", slot.Add(time.Second), []byte(data))
	}
	if err := finish(`{"gamma":-0.1}`); err == nil {
		t.Fatal("write failure hidden")
	}
	if ok, err := s.ClaimScheduledRun(ctx, "quantglass", stamp, slot); err != nil || ok {
		t.Fatal("claim lost after failed snapshot", ok, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_store"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "null", "[1]", "{bad"} {
		if err := finish(bad); err == nil {
			t.Errorf("invalid JSON object %q accepted", bad)
		}
	}
	check := func(status, message string) {
		t.Helper()
		var got, detail string
		if err := s.db.QueryRow(`SELECT status,COALESCE(message,'') FROM tvbot_scheduled_runs WHERE run_key='quantglass' AND run_date=?`, stamp).Scan(&got, &detail); err != nil || got != status || detail != message {
			t.Fatalf("outcome=%s %s, err=%v", got, detail, err)
		}
	}
	check("running", "")
	if err := finish(`{"gamma":-0.1}`); err != nil {
		t.Fatal(err)
	}
	check("submitted", "ordered")
	if err := s.FinishQuantGlassRun(ctx, slot, "ETHUSDT", "failed", "duplicate", slot.Add(2*time.Second), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	check("submitted", "ordered")
}
