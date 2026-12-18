package coinglass

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const archiveName = "coinglass-history.sqlite"

const archiveSchema = `
CREATE TABLE IF NOT EXISTS capture_file (
	filename TEXT PRIMARY KEY,
	captured_at_ns INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS payload (
	id INTEGER PRIMARY KEY,
	digest BLOB NOT NULL UNIQUE,
	json_gzip BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS snapshot (
	filename TEXT NOT NULL REFERENCES capture_file(filename),
	ordinal INTEGER NOT NULL,
	symbol TEXT NOT NULL,
	scope TEXT NOT NULL,
	captured_at_ns INTEGER NOT NULL,
	code TEXT NOT NULL,
	success INTEGER NOT NULL,
	reference_price REAL,
	payload_id INTEGER NOT NULL REFERENCES payload(id),
	PRIMARY KEY(filename, ordinal)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS snapshot_lookup ON snapshot(symbol, scope, captured_at_ns);
CREATE INDEX IF NOT EXISTS snapshot_payload ON snapshot(payload_id);
CREATE INDEX IF NOT EXISTS snapshot_retention ON snapshot(captured_at_ns);
CREATE INDEX IF NOT EXISTS capture_retention ON capture_file(captured_at_ns);
CREATE TABLE IF NOT EXISTS capture_metadata (
	filename TEXT PRIMARY KEY REFERENCES capture_file(filename),
	page_url TEXT NOT NULL,
	responses_json TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS bin (
	payload_id INTEGER NOT NULL REFERENCES payload(id),
	price_key TEXT NOT NULL,
	price REAL,
	rows_json TEXT NOT NULL,
	PRIMARY KEY(payload_id, price_key)
) WITHOUT ROWID;
CREATE VIEW IF NOT EXISTS bin_rows AS
	SELECT b.payload_id, b.price, b.price_key,
		CASE WHEN json_type(j.value, '$[1]') IN ('integer','real') THEN json_extract(j.value, '$[1]') END AS amount,
		CASE WHEN json_type(j.value, '$[2]') IN ('integer','real') THEN json_extract(j.value, '$[2]') END AS leverage,
		j.value AS row_json
	FROM bin AS b, json_each(b.rows_json) AS j
	WHERE j.type = 'array';
`

func openArchive(dir string) (*sql.DB, error) {
	path := filepath.Join(dir, archiveName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.ToSlash(path)+"?_pragma=busy_timeout(8000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(archiveSchema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// ImportArchive copies timestamped captures from each source into the archive
// in the live capture directory. A replay of the same files is idempotent.
func ImportArchive(ctx context.Context, dir string, sources ...string) (int, error) {
	return importArchive(ctx, dir, false, sources...)
}

// MigrateArchive removes only legacy JSON files whose capture is in SQLite.
func MigrateArchive(ctx context.Context, dir string, sources ...string) (int, error) {
	return importArchive(ctx, dir, true, sources...)
}

func importArchive(ctx context.Context, dir string, removeJSON bool, sources ...string) (int, error) {
	if strings.TrimSpace(dir) == "" {
		return 0, errors.New("coinglass archive directory is required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return 0, err
	}
	db, err := openArchive(dir)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return importSources(ctx, db, removeJSON, sources...)
}

func importSources(ctx context.Context, db *sql.DB, removeJSON bool, sources ...string) (int, error) {
	added := 0
	var failures []error
	for _, source := range sources {
		entries, err := os.ReadDir(source)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return added, err
			}
			name := entry.Name()
			if entry.IsDir() || (!isCaptureName(name) && !(removeJSON && name == "latest.json")) {
				continue
			}
			path := filepath.Join(source, name)
			saved, err := archiveFile(ctx, db, path)
			if err == nil && removeJSON {
				err = os.Remove(path)
			}
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", entry.Name(), err))
			} else if saved {
				added++
			}
		}
	}
	return added, errors.Join(failures...)
}

func archiveFile(ctx context.Context, db *sql.DB, path string) (bool, error) {
	name := filepath.Base(path)
	var found bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM capture_file WHERE filename = ?)", name).Scan(&found); err != nil || found {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var capture Result
	if err := json.Unmarshal(raw, &capture); err != nil {
		return false, err
	}
	if name == "latest.json" {
		name = captureFilename(capture.CapturedAt)
	}
	return archiveCapture(ctx, db, name, capture)
}

func archiveCapture(ctx context.Context, db *sql.DB, name string, capture Result) (bool, error) {
	if capture.CapturedAt.IsZero() {
		return false, errors.New("CoinGlass capture has no timestamp")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "INSERT INTO capture_file VALUES (?, ?) ON CONFLICT(filename) DO NOTHING", name, capture.CapturedAt.UnixNano())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return false, err
	}
	if capture.PageURL != "" || len(capture.Responses) > 0 {
		responses, err := json.Marshal(capture.Responses)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO capture_metadata VALUES (?, ?, ?)", name, capture.PageURL, string(responses)); err != nil {
			return false, err
		}
	}
	for ordinal, item := range capture.Parsed {
		id, mark, err := archivePayload(ctx, tx, item.Data)
		if err != nil {
			return false, err
		}
		stamp := item.CapturedAt
		if stamp.IsZero() {
			stamp = capture.CapturedAt
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO snapshot VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			name, ordinal, item.Symbol, item.Scope, stamp.UnixNano(), item.Code, item.Success, mark, id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func archivePayload(ctx context.Context, tx *sql.Tx, data json.RawMessage) (int64, *float64, error) {
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return 0, nil, err
	}
	var document struct {
		LastPrice *float64
		LiqMapV2  map[string]json.RawMessage
	}
	// Failed or unknown response shapes still belong in the full payload.
	if err := json.Unmarshal(compact.Bytes(), &document); err != nil {
		document.LastPrice = nil
		document.LiqMapV2 = nil
	}
	digest := sha256.Sum256(compact.Bytes())
	var id int64
	err := tx.QueryRowContext(ctx, "SELECT id FROM payload WHERE digest = ?", digest[:]).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, document.LastPrice, err
	}
	var encoded bytes.Buffer
	writer, err := gzip.NewWriterLevel(&encoded, gzip.BestSpeed)
	if err != nil {
		return 0, nil, err
	}
	if _, err := writer.Write(compact.Bytes()); err != nil {
		return 0, nil, err
	}
	if err := writer.Close(); err != nil {
		return 0, nil, err
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO payload(digest, json_gzip) VALUES (?, ?)", digest[:], encoded.Bytes())
	if err != nil {
		return 0, nil, err
	}
	id, err = result.LastInsertId()
	if err != nil {
		return 0, nil, err
	}
	if len(document.LiqMapV2) == 0 {
		return id, document.LastPrice, nil
	}
	insert, err := tx.PrepareContext(ctx, "INSERT INTO bin VALUES (?, ?, ?, ?)")
	if err != nil {
		return 0, nil, err
	}
	defer insert.Close()
	for key, rows := range document.LiqMapV2 {
		var price *float64
		if value, err := strconv.ParseFloat(key, 64); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
			price = &value
		}
		if _, err := insert.ExecContext(ctx, id, key, price, string(rows)); err != nil {
			return 0, nil, err
		}
	}
	return id, document.LastPrice, nil
}

// ArchiveAndPrune drains the legacy JSON directory before expiring old data.
func (c *Capturer) ArchiveAndPrune(ctx context.Context, now time.Time, keep time.Duration) (int, error) {
	if keep <= 0 {
		return 0, errors.New("coinglass archive retention must be positive")
	}
	if strings.TrimSpace(c.dir) == "" {
		return 0, nil
	}
	if _, err := os.Stat(c.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	db, err := openArchive(c.dir)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	_, importErr := importSources(ctx, db, true, c.dir)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	cutoff := now.Add(-keep).UnixNano()
	removed, err := tx.ExecContext(ctx, "DELETE FROM snapshot WHERE captured_at_ns < ?", cutoff)
	if err != nil {
		return 0, err
	}
	count, err := removed.RowsAffected()
	if err != nil {
		return 0, err
	}
	for _, statement := range []string{
		"DELETE FROM capture_metadata WHERE filename IN (SELECT filename FROM capture_file WHERE captured_at_ns < ?)",
		"DELETE FROM capture_file WHERE captured_at_ns < ? AND NOT EXISTS (SELECT 1 FROM snapshot WHERE snapshot.filename = capture_file.filename)",
	} {
		if _, err := tx.ExecContext(ctx, statement, cutoff); err != nil {
			return 0, err
		}
	}
	if count > 0 {
		for _, statement := range []string{
			"DELETE FROM bin WHERE payload_id IN (SELECT id FROM payload WHERE NOT EXISTS (SELECT 1 FROM snapshot WHERE payload_id = payload.id))",
			"DELETE FROM payload WHERE NOT EXISTS (SELECT 1 FROM snapshot WHERE payload_id = payload.id)",
		} {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return 0, err
			}
		}
	}
	return int(count), errors.Join(importErr, tx.Commit())
}
