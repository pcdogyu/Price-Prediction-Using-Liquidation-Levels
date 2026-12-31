package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// migrateOptionGamma initializes only the tables served by a standalone
// options database. The unified database keeps its historical copies during
// the rollback window.
func (s *Store) migrateOptionGamma(ctx context.Context) error {
	_, err := s.options().ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS gamma_latest(symbol TEXT PRIMARY KEY,payload BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS gamma_flip_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS gamma_flip_history_retention_time ON gamma_flip_history(ts);
CREATE TABLE IF NOT EXISTS deribit_gamma_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS deribit_gamma_retention_time ON deribit_gamma_history(ts);`+optionHistorySchema+gexSchema)
	return err
}

func (s *Store) SaveOptionGamma(ctx context.Context, p domain.OptionGammaPoint) error {
	if (p.Symbol != "BTCUSDT" && p.Symbol != "ETHUSDT") || p.Source != "deribit" || p.Time.IsZero() || p.Gamma == nil || math.IsNaN(*p.Gamma) || math.IsInf(*p.Gamma, 0) || math.Abs(*p.Gamma) > 1 || p.Contracts < 1 || (p.State != "ok" && p.State != "partial") {
		return fmt.Errorf("invalid Deribit Gamma point")
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.options().ExecContext(ctx, `INSERT INTO deribit_gamma_history(symbol,ts,payload) VALUES(?,?,?) ON CONFLICT(symbol,ts) DO UPDATE SET payload=excluded.payload`, p.Symbol, p.Time.UnixMilli(), data)
	return err
}

func (s *Store) LatestOptionGamma(ctx context.Context, symbol string) (domain.OptionGammaPoint, error) {
	var point domain.OptionGammaPoint
	var data []byte
	err := s.options().QueryRowContext(ctx, `SELECT payload FROM deribit_gamma_history WHERE symbol=? ORDER BY ts DESC LIMIT 1`, symbol).Scan(&data)
	if err == nil {
		err = json.Unmarshal(data, &point)
	}
	return point, err
}

func (s *Store) OptionGammaHistory(ctx context.Context, symbol string, from, to time.Time) ([]domain.OptionGammaPoint, error) {
	rows, err := s.options().QueryContext(ctx, `
SELECT payload FROM deribit_gamma_history
WHERE symbol=? AND ts>=? AND ts<?
ORDER BY ts`, symbol, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := []domain.OptionGammaPoint{}
	for rows.Next() {
		var data []byte
		var point domain.OptionGammaPoint
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &point); err != nil {
			return nil, err
		}
		points = append(points, point)
	}
	return points, rows.Err()
}

func (s *Store) OptionGammaAvailableFrom(ctx context.Context, since time.Time) (*time.Time, error) {
	var ts *int64
	if err := s.options().QueryRowContext(ctx, `SELECT MIN(ts) FROM deribit_gamma_history WHERE ts>=?`, since.UnixMilli()).Scan(&ts); err != nil {
		return nil, err
	}
	if ts == nil {
		return nil, nil
	}
	at := time.UnixMilli(*ts).UTC()
	return &at, nil
}

type OptionGammaCleanupReport struct {
	Expired int64
}

// CleanupOptionGamma preserves all collected samples within the retention window.
func (s *Store) CleanupOptionGamma(ctx context.Context, now time.Time) (OptionGammaCleanupReport, error) {
	cutoff := now.UTC().Add(-time.Duration(domain.OptionGammaMaxHours) * time.Hour)
	var report OptionGammaCleanupReport
	for _, table := range []string{"binance_gex_minute", "deribit_gamma_history", "deribit_gamma_tiers", "option_plan_history", "gamma_paper_orders", "option_chain_history"} {
		before := cutoff
		// A valid decision at the retention boundary can use a prior chain.
		if table == "option_chain_history" {
			before = before.Add(-domain.GammaFlipSnapshotMaxAge)
		}
		removed, err := s.pruneBatches(ctx, table, "ts", before.UnixMilli())
		report.Expired += removed
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

func (s *Store) PruneOptionGamma(ctx context.Context, now time.Time) error {
	_, err := s.CleanupOptionGamma(ctx, now)
	return err
}
