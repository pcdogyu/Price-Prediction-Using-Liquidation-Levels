package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// GammaObservations releases the SQLite connection before any simulated fills.
// Only complete signed measurements (including genuine zero) enter the replay.
func (s *Store) GammaObservations(ctx context.Context, symbol, source string, from, to time.Time) ([]domain.GammaObservation, error) {
	var query string
	switch source {
	case domain.DeribitGammaSource:
		query = `SELECT payload,NULL FROM deribit_gamma_history WHERE symbol=? AND ts>=? AND ts<? ORDER BY ts`
	case domain.BinanceGEXSource:
		query = `SELECT g.payload,json_extract(CAST(c.payload AS TEXT),'$.observed_at') FROM gamma_flip_history g
            LEFT JOIN option_chain_history c ON c.symbol=g.symbol AND c.ts=g.ts
            WHERE g.symbol=? AND g.ts>=? AND g.ts<? ORDER BY g.ts`
	default:
		return nil, errors.New("unknown gamma source")
	}
	rows, err := s.options().QueryContext(ctx, query, symbol, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.GammaObservation
	for rows.Next() {
		var payload []byte
		var observed sql.NullString
		if err = rows.Scan(&payload, &observed); err != nil {
			return nil, err
		}
		var sample domain.GammaObservation
		if source == domain.BinanceGEXSource {
			var g domain.GammaFlipSnapshot
			if err = json.Unmarshal(payload, &g); err != nil {
				return nil, err
			}
			if g.State != "ok" {
				continue
			}
			sample.Time, sample.Value = g.Time, g.GammaValue
			if observed.Valid {
				sample.Available, err = time.Parse(time.RFC3339Nano, observed.String)
				if err != nil {
					return nil, err
				}
			} else {
				// The old sampler stored the request start, not completion.
				// Use its entire two-minute budget before allowing execution.
				sample.Available = g.Time.Add(2 * time.Minute)
				sample.Estimated = true
			}
		} else {
			var p domain.OptionGammaPoint
			if err = json.Unmarshal(payload, &p); err != nil {
				return nil, err
			}
			if p.State != "ok" || p.Gamma == nil {
				continue
			}
			sample.Time, sample.Value, sample.Available = p.Time, *p.Gamma, p.ObservedAt
			sample.Estimated = p.ObservedAt.IsZero()
			if p.SourceTo.After(sample.Available) {
				sample.Available = p.SourceTo
			}
			sample.CombinedBTC = p.USDCContracts > 0
		}
		if sample.Time.After(sample.Available) {
			sample.Available = sample.Time
		}
		out = append(out, sample)
	}
	return out, rows.Err()
}

// GammaPaperFill freezes the exact next-minute open. Replays use that same
// execution even after candle correction or expiry of the primary market DB.
func (s *Store) GammaPaperFill(ctx context.Context, order domain.GammaPaperOrder) (domain.GammaPaperOrder, error) {
	key := order.Signal.UnixMilli()
	var payload []byte
	err := s.options().QueryRowContext(ctx, `SELECT payload FROM gamma_paper_orders WHERE symbol=? AND source=? AND ts=?`, order.Symbol, order.Source, key).Scan(&payload)
	if err == nil {
		var saved domain.GammaPaperOrder
		if err = json.Unmarshal(payload, &saved); err != nil {
			return order, err
		}
		return saved, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return order, err
	}
	err = s.market().QueryRowContext(ctx, `SELECT open FROM candles WHERE exchange='binance' AND symbol=? AND ts=?`, order.Symbol, order.Filled.UnixMilli()).Scan(&order.Price)
	if errors.Is(err, sql.ErrNoRows) {
		// An archived decision contains the previous closed minute.
		err = s.options().QueryRowContext(ctx, `SELECT json_extract(CAST(payload AS TEXT),'$.previous_minute.open')
            FROM option_plan_history WHERE symbol=? AND ts=? AND json_extract(CAST(payload AS TEXT),'$.previous_minute.open')>0`,
			order.Symbol, order.Filled.Add(time.Minute).UnixMilli()).Scan(&order.Price)
	}
	if err != nil {
		return order, err
	}
	if order.Price <= 0 || math.IsNaN(order.Price) || math.IsInf(order.Price, 0) {
		return order, sql.ErrNoRows
	}
	payload, err = json.Marshal(order)
	if err != nil {
		return order, err
	}
	_, err = s.options().ExecContext(ctx, `INSERT INTO gamma_paper_orders(symbol,source,ts,payload) VALUES(?,?,?,?) ON CONFLICT(symbol,source,ts) DO NOTHING`, order.Symbol, order.Source, key, payload)
	return order, err
}
