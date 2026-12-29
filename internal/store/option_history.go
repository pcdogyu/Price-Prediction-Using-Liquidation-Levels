package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const optionHistorySchema = `
CREATE TABLE IF NOT EXISTS option_chain_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS option_chain_retention ON option_chain_history(ts);
CREATE TABLE IF NOT EXISTS option_plan_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,chain_ts INTEGER,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS option_plan_retention ON option_plan_history(ts);
CREATE TABLE IF NOT EXISTS gamma_paper_orders(symbol TEXT NOT NULL,source TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,source,ts));
CREATE INDEX IF NOT EXISTS gamma_paper_retention ON gamma_paper_orders(ts);`

// This is part of the same transaction that publishes gamma_latest. The
// exchange timestamps the chain at request start, before OI is collected.
func saveOptionChain(ctx context.Context, tx *sql.Tx, g domain.GammaView, snapshot domain.GammaFlipSnapshot) error {
	chain := domain.OptionChainSnapshot{GammaFlipSnapshot: snapshot, ObservedAt: time.Now().UTC(),
		GammaWall: g.GammaWall, ATMIV24h: g.ATMIV24h, Expiries: g.Expiries}
	payload, err := json.Marshal(chain)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO option_chain_history(symbol,ts,payload) VALUES(?,?,?) ON CONFLICT(symbol,ts) DO NOTHING`, snapshot.Symbol, snapshot.Time.UnixMilli(), payload)
	return err
}

// First observation wins, including a wait. A process restart or a later
// candle repair must not rewrite what was knowable at decision time.
func (s *Store) SaveOptionDecision(ctx context.Context, d domain.OptionDecision) error {
	if (d.Symbol != "BTCUSDT" && d.Symbol != "ETHUSDT") || d.AsOf.IsZero() || !d.Minute.Equal(d.AsOf.Truncate(time.Minute)) ||
		d.EvaluatedAt.Before(d.AsOf) || d.Insights.Plan.State == "" || d.Action != d.Insights.Plan.Action() {
		return errors.New("invalid option decision")
	}
	var chainTS any
	if !d.Insights.ChainTime.IsZero() {
		chainTS = d.Insights.ChainTime.UnixMilli()
	}
	payload, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = s.options().ExecContext(ctx, `INSERT INTO option_plan_history(symbol,ts,chain_ts,payload) VALUES(?,?,?,?) ON CONFLICT(symbol,ts) DO NOTHING`,
		d.Symbol, d.Minute.UnixMilli(), chainTS, payload)
	return err
}

// OptionHistory reads a bounded, ordered slice of minute slots [from,to).
// A missing chain must not discard the decision or pick a newer snapshot.
func (s *Store) OptionHistory(ctx context.Context, symbol string, from, to time.Time) ([]domain.OptionHistoryEntry, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT p.payload,c.payload FROM option_plan_history p
        LEFT JOIN option_chain_history c ON c.symbol=p.symbol AND c.ts=p.chain_ts
        WHERE p.symbol=? AND p.ts>=? AND p.ts<? ORDER BY p.ts`, symbol, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.OptionHistoryEntry{}
	for rows.Next() {
		var item domain.OptionHistoryEntry
		var plan, chain []byte
		if err = rows.Scan(&plan, &chain); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(plan, &item.OptionDecision); err != nil {
			return nil, err
		}
		if len(chain) > 0 {
			if err = json.Unmarshal(chain, &item.Chain); err != nil {
				return nil, err
			}
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
