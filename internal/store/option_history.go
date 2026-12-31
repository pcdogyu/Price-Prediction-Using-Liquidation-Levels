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
CREATE TABLE IF NOT EXISTS gamma_stats_backfill(
 symbol TEXT NOT NULL CHECK(symbol IN ('ETHUSDT','BTCUSDT')),
 ts INTEGER NOT NULL, available_ts INTEGER CHECK(available_ts>=ts),
 gamma REAL NOT NULL CHECK(gamma BETWEEN -1 AND 1),
 origin TEXT NOT NULL CHECK(origin IN ('mm_deribit','mm_chain80')),
 PRIMARY KEY(symbol,ts)
);
CREATE INDEX IF NOT EXISTS gamma_stats_backfill_retention ON gamma_stats_backfill(ts);
CREATE TABLE IF NOT EXISTS deribit_gamma_tiers(symbol TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS deribit_tiers_retention ON deribit_gamma_tiers(ts);
CREATE TABLE IF NOT EXISTS option_chain_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS option_chain_retention ON option_chain_history(ts);
CREATE TABLE IF NOT EXISTS option_plan_history(symbol TEXT NOT NULL,ts INTEGER NOT NULL,chain_ts INTEGER,payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS option_plan_retention ON option_plan_history(ts);
CREATE TABLE IF NOT EXISTS gamma_paper_orders(symbol TEXT NOT NULL,source TEXT NOT NULL,ts INTEGER NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(symbol,source,ts));
CREATE INDEX IF NOT EXISTS gamma_paper_retention ON gamma_paper_orders(ts);`

// This is part of the same transaction that publishes gamma_latest. The
// exchange timestamps the chain at request start, before OI is collected.
func saveOptionChain(ctx context.Context, tx *sql.Tx, g domain.GammaView, snapshot domain.GammaFlipSnapshot) error {
	if err := saveMakerProfile(ctx, tx, g); err != nil {
		return err
	}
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

// OptionChanges reads only the decision archive. Include the preceding slot
// so a change right at the window boundary has a known prior direction.
func (s *Store) OptionChanges(ctx context.Context, symbol string, from, to time.Time) (domain.OptionChanges, error) {
	out := domain.OptionChanges{Events: []domain.OptionChange{}}
	start := from.Truncate(time.Minute).Add(-time.Minute)
	rows, err := s.options().QueryContext(ctx, `SELECT ts, payload FROM option_plan_history
		WHERE symbol=? AND ts>=? AND ts<? ORDER BY ts`, symbol, start.UnixMilli(), to.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var prev string
	var lastSlot int64
	for rows.Next() {
		var slot int64
		var raw []byte
		if err := rows.Scan(&slot, &raw); err != nil {
			return out, err
		}
		var d struct {
			EvaluatedAt time.Time `json:"evaluated_at"`
			Action      string    `json:"action"`
			Insights    struct {
				Plan struct{ State, Deribit string } `json:"plan"`
			} `json:"insights"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return out, err
		}
		if !d.EvaluatedAt.Before(to) {
			continue
		}
		if !d.EvaluatedAt.Before(from) {
			ev := domain.OptionChange{EvaluatedAt: d.EvaluatedAt, Action: d.Action, State: d.Insights.Plan.State, Deribit: d.Insights.Plan.Deribit}
			if out.FirstAt.IsZero() {
				out.FirstAt = d.EvaluatedAt
			}
			out.LastAt = d.EvaluatedAt
			out.LastAction = d.Action
			// Compare minute slots, not wall-clock times jittered by collection.
			if prev != "" {
				ev.GapMinutes = (slot-lastSlot)/time.Minute.Milliseconds() - 1
				if ev.GapMinutes == 0 {
					ev.Previous = prev
				}
			}
			if ev.Previous != ev.Action {
				out.Events = append(out.Events, ev)
			}
		}
		prev, lastSlot = d.Action, slot
	}
	return out, rows.Err()
}
