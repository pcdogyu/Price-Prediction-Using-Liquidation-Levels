package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const gexSchema = makerSchema + `
CREATE TABLE IF NOT EXISTS binance_gex_minute(
 symbol TEXT NOT NULL, ts INTEGER NOT NULL, net_open REAL, net_close REAL,
 oi_flow REAL, trade_call REAL, trade_put REAL,
 expected INTEGER, observed INTEGER, trades INTEGER, blocks INTEGER, expired INTEGER, listed INTEGER,
 oi_ts INTEGER, mark_ts INTEGER, position_issue TEXT, trade_issue TEXT, updated INTEGER, version INTEGER,
 PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS binance_gex_retention ON binance_gex_minute(ts);
CREATE TABLE IF NOT EXISTS binance_gex_baseline(
 symbol TEXT PRIMARY KEY, ts INTEGER NOT NULL, payload BLOB NOT NULL);`

func (s *Store) GEXBaseline(ctx context.Context, symbol string) (b domain.GEXBaseline, err error) {
	var raw []byte
	err = s.options().QueryRowContext(ctx, "SELECT payload FROM binance_gex_baseline WHERE symbol=?", symbol).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	err = json.Unmarshal(raw, &b)
	return
}

// Checkpoint the chain as one per-underlying snapshot: a new chain atomically
// retires expired strikes, without thousands of row updates every minute.
func (s *Store) SaveGEX(ctx context.Context, m domain.GEXMinute, b domain.GEXBaseline) error {
	if (m.Symbol != "BTCUSDT" && m.Symbol != "ETHUSDT") || m.Start%domain.GEXMinuteMS != 0 || (b.At != 0 && b.At != m.Start+domain.GEXMinuteMS) {
		return fmt.Errorf("invalid GEX minute")
	}
	var raw []byte
	if b.At != 0 {
		var err error
		raw, err = json.Marshal(b)
		if err != nil {
			return err
		}
	}
	tx, err := s.options().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO binance_gex_minute
 (symbol,ts,net_open,net_close,oi_flow,trade_call,trade_put,expected,observed,trades,blocks,expired,listed,oi_ts,mark_ts,position_issue,trade_issue,updated,version)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1) ON CONFLICT(symbol,ts) DO NOTHING`, m.Symbol, m.Start, m.Open, m.Close, m.OI, m.Call, m.Put, m.Expected, m.Observed, m.Trades, m.Blocks, m.Expired, m.Listed, m.OITime, m.MarkTime, m.PositionIssue, m.TradeIssue, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	if p := m.Premium; p != nil {
		if _, err = tx.ExecContext(ctx, "INSERT INTO maker_minute VALUES(?,?,?,?,?,?,0) ON CONFLICT(symbol,ts) DO UPDATE SET buy=excluded.buy,sell=excluded.sell,calls=excluded.calls,puts=excluded.puts,backfill=0 WHERE maker_minute.backfill=1", m.Symbol, m.Start, p.Buy, p.Sell, p.Calls, p.Puts); err != nil {
			return err
		}
	}
	if b.At != 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO binance_gex_baseline VALUES(?,?,?)
 ON CONFLICT(symbol) DO UPDATE SET ts=excluded.ts,payload=excluded.payload WHERE excluded.ts>binance_gex_baseline.ts`, m.Symbol, b.At, raw)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GEXBounds(ctx context.Context, symbol string) (first, last int64, err error) {
	err = s.options().QueryRowContext(ctx, `SELECT
 COALESCE((SELECT MIN(ts) FROM binance_gex_minute WHERE symbol=?),0),
 COALESCE((SELECT MAX(ts) FROM binance_gex_minute WHERE symbol=?),0)`, symbol, symbol).Scan(&first, &last)
	return
}

func (s *Store) GEXMinutes(ctx context.Context, symbol string, from, to int64) ([]domain.GEXMinute, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT ts,net_open,net_close,oi_flow,trade_call,trade_put,expected,observed,trades,blocks,expired,listed,oi_ts,mark_ts,position_issue,trade_issue
 FROM binance_gex_minute WHERE symbol=? AND ts>=? AND ts<? ORDER BY ts`, symbol, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.GEXMinute
	for rows.Next() {
		m := domain.GEXMinute{Symbol: symbol}
		if err = rows.Scan(&m.Start, &m.Open, &m.Close, &m.OI, &m.Call, &m.Put, &m.Expected, &m.Observed, &m.Trades, &m.Blocks, &m.Expired, &m.Listed, &m.OITime, &m.MarkTime, &m.PositionIssue, &m.TradeIssue); err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func (s *Store) InvalidateGEXTrade(ctx context.Context, symbol string, start int64) error {
	tx, err := s.options().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM maker_minute WHERE symbol=? AND ts=?", symbol, start); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE binance_gex_minute SET trade_call=NULL,trade_put=NULL,trade_issue='成交迟到',updated=? WHERE symbol=? AND ts=?`, time.Now().UnixMilli(), symbol, start)
	if err != nil {
		return err
	}
	return tx.Commit()
}
