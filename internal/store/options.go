package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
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

// GammaStatsObservations includes independent historical measurements only
// for the statistics page. Live signals and paper orders use their own archive.
func (s *Store) GammaStatsObservations(ctx context.Context, symbol string, from, to time.Time) ([]domain.GammaObservation, error) {
	points, err := s.GammaObservations(ctx, symbol, domain.DeribitGammaSource, from, to)
	if err != nil {
		return nil, err
	}
	rows, err := s.options().QueryContext(ctx, `SELECT ts,available_ts,gamma,origin FROM gamma_stats_backfill
		WHERE symbol=? AND ts>=? AND ts<? ORDER BY ts`, symbol, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	n := len(points)
	for rows.Next() {
		var p domain.GammaObservation
		var ts int64
		var available sql.NullInt64
		if err := rows.Scan(&ts, &available, &p.Value, &p.Backfill); err != nil {
			return nil, err
		}
		p.Time = time.UnixMilli(ts).UTC()
		p.Estimated = !available.Valid
		if available.Valid {
			p.Available = time.UnixMilli(available.Int64).UTC()
		}
		points = append(points, p)
	}
	if len(points) > n && n > 0 {
		slices.SortStableFunc(points, func(a, b domain.GammaObservation) int { return a.Time.Compare(b.Time) })
	}
	return points, rows.Err()
}

// GammaSnapshotBefore returns the last Binance chain known before the
// statistics cutoff. Keep partial samples so an older sign cannot hide a gap.
func (s *Store) GammaSnapshotBefore(ctx context.Context, symbol string, to time.Time) (domain.GammaFlipSnapshot, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT COALESCE(c.payload,g.payload)
		FROM gamma_flip_history g LEFT JOIN option_chain_history c ON c.symbol=g.symbol AND c.ts=g.ts
		WHERE g.symbol=? AND g.ts<? ORDER BY g.ts DESC`, symbol, to.UnixMilli())
	if err != nil {
		return domain.GammaFlipSnapshot{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var chain domain.OptionChainSnapshot
		// Missing/null gamma_value must not decode as a measured zero.
		chain.GammaValue = math.NaN()
		if err := rows.Scan(&raw); err != nil {
			return domain.GammaFlipSnapshot{}, err
		}
		if err := json.Unmarshal(raw, &chain); err != nil {
			return domain.GammaFlipSnapshot{}, err
		}
		if chain.ObservedAt.IsZero() {
			// Same collection budget as GammaObservations for legacy rows.
			chain.ObservedAt = chain.Time.Add(2 * time.Minute)
		}
		if chain.Time.Before(to) && chain.ObservedAt.Before(to) {
			if math.IsNaN(chain.GammaValue) {
				return domain.GammaFlipSnapshot{Time: chain.Time, State: "unavailable"}, nil
			}
			return chain.GammaFlipSnapshot, nil
		}
	}
	return domain.GammaFlipSnapshot{}, rows.Err()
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
	for _, table := range []string{"maker_profile", "maker_minute", "maker_day", "binance_gex_minute", "deribit_gamma_history", "gamma_stats_backfill", "deribit_gamma_tiers", "option_plan_history", "gamma_paper_orders", "option_chain_history"} {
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
