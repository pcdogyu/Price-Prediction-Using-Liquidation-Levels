package coinglass

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestArchiveImportKeepsAllLevelsAndCaptureTimes(t *testing.T) {
	ctx := context.Background()
	dir, source := t.TempDir(), t.TempDir()
	first := time.Now().UTC().Add(-96 * time.Hour)
	payload := json.RawMessage(`{"lastPrice":100,"liqMapV2":{"90":[[0,100,10,"long"],[0,200,7,"other"]],"110":[[1,450,25]],"120":[[1,400,50]],"130":[[1,100,100]]}}`)
	agg := json.RawMessage(`{"lastPrice":100,"data":[{"liqMapV2":{"90":[[1,2,3,4]]}}]}`)
	for _, at := range []time.Time{first, first.Add(time.Minute)} {
		data, err := json.Marshal(Result{CapturedAt: at, Parsed: []ParsedResponse{
			{Symbol: "BTC", Scope: "binance", Code: "0", Success: true, CapturedAt: first, Data: payload},
			{Symbol: "BTC", Scope: "aggregate", Code: "0", Success: true, CapturedAt: first, Data: agg},
		}})
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(source, capturePrefix+at.Format("20060102T150405.000000000Z")+".json")
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := ImportArchive(ctx, dir, source); err != nil || n != 2 {
		t.Fatalf("first import: added=%d err=%v", n, err)
	}
	if n, err := ImportArchive(ctx, dir, source); err != nil || n != 0 {
		t.Fatalf("repeated import: added=%d err=%v", n, err)
	}
	db, err := openArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, want := range map[string]int{
		"SELECT count(*) FROM snapshot":                           4,
		"SELECT count(*) FROM payload":                            2,
		"SELECT count(*) FROM bin":                                4,
		"SELECT count(*) FROM bin_rows WHERE leverage=7":          1,
		"SELECT count(DISTINCT captured_at_ns) FROM snapshot":     1,
		"SELECT count(DISTINCT captured_at_ns) FROM capture_file": 2,
	} {
		var got int
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d, want %d, err=%v", query, got, want, err)
		}
	}
	var compressed []byte
	if err := db.QueryRow("SELECT json_gzip FROM payload JOIN snapshot ON payload.id = snapshot.payload_id WHERE snapshot.scope = 'aggregate' LIMIT 1").Scan(&compressed); err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if raw, err := io.ReadAll(reader); err != nil || !bytes.Equal(raw, agg) {
		t.Fatalf("aggregate payload did not round-trip: %s, %v", raw, err)
	}
}

func TestArchiveAndPrunePreservesUnreadableHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, capturePrefix+"20260101T000000Z.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := New("", dir).ArchiveAndPrune(context.Background(), time.Now().Add(96*time.Hour), 72*time.Hour); err == nil || n != 0 {
		t.Fatalf("prune: removed=%d err=%v", n, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveRetentionUsesSymbolTimeAndKeepsSharedPayload(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-domain.CoinGlassCaptureRetention - time.Second)
	cutoff := now.Add(-domain.CoinGlassCaptureRetention)
	shared := json.RawMessage(`{"lastPrice":100,"liqMapV2":{"90":[[0,100,10]]}}`)
	expiring := json.RawMessage(`{"lastPrice":100,"liqMapV2":{"91":[[0,200,10]]}}`)
	snapshot := func(symbol string, stamp time.Time, data json.RawMessage) ParsedResponse {
		return ParsedResponse{Symbol: symbol, Scope: "binance", Code: "0", Success: true, CapturedAt: stamp, Data: data}
	}
	db, err := openArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, result := range []Result{
		{CapturedAt: old, Parsed: []ParsedResponse{snapshot("BTC", old, shared), snapshot("ETH", old, expiring)}},
		{CapturedAt: now, Parsed: []ParsedResponse{snapshot("BTC", cutoff, shared), snapshot("ETH", old, expiring)}},
	} {
		if _, err := archiveCapture(ctx, db, captureFilename(result.CapturedAt), result); err != nil {
			t.Fatal(err)
		}
	}
	c := New("", dir)
	if result, err := c.Latest(); err != nil || len(result.Parsed) != 2 {
		t.Fatalf("warm archive cache: %+v, %v", result, err)
	}
	if removed, err := c.ArchiveAndPrune(ctx, now, domain.CoinGlassCaptureRetention); removed != 3 || err != nil {
		t.Fatalf("removed=%d: %v", removed, err)
	}
	result, err := c.Latest()
	if err != nil || len(result.Parsed) != 1 || result.Parsed[0].Symbol != "BTC" || !result.Parsed[0].CapturedAt.Equal(cutoff) {
		t.Fatalf("retained capture: %+v, %v", result, err)
	}
	for _, table := range []string{"payload", "bin", "snapshot", "capture_file"} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s retains %d rows, expected 1: %v", table, count, err)
		}
	}
}
