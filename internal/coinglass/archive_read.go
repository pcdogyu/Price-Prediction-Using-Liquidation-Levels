package coinglass

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func readArchive(dir string) (*sql.DB, error) {
	path := filepath.Join(dir, archiveName)
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro&_pragma=busy_timeout(8000)")
}

func captureFilename(at time.Time) string {
	return capturePrefix + at.UTC().Format("20060102T150405.000000000Z") + ".json"
}

func (c *Capturer) latestArchivedCapture() (Result, error) {
	db, err := readArchive(c.dir)
	if err != nil {
		return Result{}, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	var name string
	var stamp int64
	var count int
	if err := tx.QueryRow(`
		SELECT filename, captured_at_ns,
		       (SELECT COUNT(*) FROM snapshot WHERE snapshot.filename = capture_file.filename)
		FROM capture_file WHERE captured_at_ns >= ? ORDER BY captured_at_ns DESC, filename DESC LIMIT 1`,
		time.Now().Add(-domain.CoinGlassCaptureRetention).UnixNano()).Scan(&name, &stamp, &count); err != nil {
		return Result{}, err
	}
	if name == c.latestArchiveName && count == c.latestArchiveCount {
		return c.latestArchiveResult, nil
	}
	result := Result{
		CapturedAt: time.Unix(0, stamp).UTC(),
		PageURL:    mapURL,
		File:       filepath.Join(c.dir, archiveName),
	}
	var responses string
	var metadataTable bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'capture_metadata')").Scan(&metadataTable); err != nil {
		return Result{}, err
	}
	if metadataTable {
		err = tx.QueryRow("SELECT page_url, responses_json FROM capture_metadata WHERE filename = ?", name).Scan(&result.PageURL, &responses)
		if err == nil {
			if err := json.Unmarshal([]byte(responses), &result.Responses); err != nil {
				return Result{}, err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return Result{}, err
		}
	}
	rows, err := tx.Query(`
		SELECT s.symbol, s.scope, s.code, s.success, s.captured_at_ns, p.json_gzip
		FROM snapshot s JOIN payload p ON p.id = s.payload_id WHERE s.filename = ? ORDER BY s.ordinal`, name)
	if err != nil {
		return Result{}, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := readArchivedResponse(rows)
		if err != nil {
			return Result{}, err
		}
		result.Parsed = append(result.Parsed, item)
	}
	if err := rows.Err(); err != nil {
		return Result{}, err
	}
	c.latestArchiveName, c.latestArchiveCount, c.latestArchiveResult = name, count, result
	return result, nil
}

func (c *Capturer) latestHistoricalMap(symbol string) (ParsedResponse, bool, error) {
	db, err := readArchive(c.dir)
	if errors.Is(err, os.ErrNotExist) {
		return ParsedResponse{}, false, nil
	}
	if err != nil {
		return ParsedResponse{}, false, err
	}
	defer db.Close()
	rows, err := db.Query(`
		SELECT s.symbol, s.scope, s.code, s.success, s.captured_at_ns, p.json_gzip
		FROM snapshot s JOIN payload p ON p.id = s.payload_id
		WHERE s.symbol IN (?, ?) AND s.scope = 'binance' AND s.code = '0' AND s.success = 1
		  AND s.reference_price > 0 AND s.captured_at_ns >= ?
		  AND EXISTS (SELECT 1 FROM bin WHERE bin.payload_id = p.id)
		ORDER BY s.captured_at_ns DESC, s.filename DESC`,
		symbol, symbol+"USDT", time.Now().Add(-domain.CoinGlassCaptureRetention).UnixNano())
	if err != nil {
		return ParsedResponse{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := readArchivedResponse(rows)
		if err != nil {
			return ParsedResponse{}, false, err
		}
		if parsedMapSucceeded(item) {
			return item, true, nil
		}
	}
	return ParsedResponse{}, false, rows.Err()
}

func readArchivedResponse(row *sql.Rows) (ParsedResponse, error) {
	var item ParsedResponse
	var stamp int64
	var compressed []byte
	if err := row.Scan(&item.Symbol, &item.Scope, &item.Code, &item.Success, &stamp, &compressed); err != nil {
		return ParsedResponse{}, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return ParsedResponse{}, fmt.Errorf("decode CoinGlass archive payload: %w", err)
	}
	defer reader.Close()
	item.CapturedAt = time.Unix(0, stamp).UTC()
	item.Data, err = io.ReadAll(reader)
	return item, err
}
