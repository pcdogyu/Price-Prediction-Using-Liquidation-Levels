package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// QuantGlassSnapshot belongs to one tenant's OrderStore. Slot is the scheduled
// UTC time, distinct from observation times in Payload and the completion time.
type QuantGlassSnapshot struct {
	Slot       time.Time       `json:"slot"`
	Symbol     string          `json:"symbol"`
	Status     string          `json:"status"`
	Message    string          `json:"message"`
	FinishedAt time.Time       `json:"finished_at"`
	Payload    json.RawMessage `json:"payload"`
}

// FinishQuantGlassRun commits the decision and the outcome together. The
// earlier claim is separate and remains consumed even if this write fails.
func (s *OrderStore) FinishQuantGlassRun(ctx context.Context, slot time.Time, symbol, status, message string, finishedAt time.Time, payload []byte) error {
	if s == nil {
		return errors.New("order store is nil")
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	status = strings.TrimSpace(status)
	message = strings.TrimSpace(message)
	payload = bytes.TrimSpace(payload)
	if slot.IsZero() || symbol == "" || status == "" || finishedAt.IsZero() || len(payload) == 0 || payload[0] != '{' || !json.Valid(payload) {
		return errors.New("invalid QuantGlass snapshot")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slot = slot.UTC().Truncate(time.Second)
	stamp := slot.Format(time.RFC3339)
	finishedAt = finishedAt.UTC()
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.state.ScheduledRuns["quantglass|"+stamp] {
			return errors.New("QuantGlass slot was not claimed")
		}
		if _, ok := s.state.QuantGlassSnapshots[stamp]; ok {
			return nil
		}
		if s.state.QuantGlassSnapshots == nil {
			s.state.QuantGlassSnapshots = make(map[string]QuantGlassSnapshot)
		}
		s.state.QuantGlassSnapshots[stamp] = QuantGlassSnapshot{
			Slot: slot, Symbol: symbol, Status: status, Message: message, FinishedAt: finishedAt, Payload: bytes.Clone(payload),
		}
		if err := s.saveLocked(); err != nil {
			delete(s.state.QuantGlassSnapshots, stamp)
			return err
		}
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	finished := finishedAt.Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `
		UPDATE tvbot_scheduled_runs SET status=?, finished_at=?, message=?
		WHERE run_key='quantglass' AND run_date=? AND finished_at IS NULL`, status, finished, message, stamp)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		// An already finished slot is immutable, including after settings change.
		var claimed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tvbot_scheduled_runs WHERE run_key='quantglass' AND run_date=?)`, stamp).Scan(&claimed); err != nil {
			return err
		}
		if !claimed {
			return errors.New("QuantGlass slot was not claimed")
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tvbot_quantglass_snapshots(slot_ts, symbol, status, message, finished_at, payload)
		VALUES(?, ?, ?, ?, ?, ?)`, slot.UnixMilli(), symbol, status, message, finished, string(payload)); err != nil {
		return err
	}
	return tx.Commit()
}

// QuantGlassSnapshots returns up to 5,000 decisions in [from, before), oldest
// first. An empty symbol selects every symbol within this tenant only.
func (s *OrderStore) QuantGlassSnapshots(ctx context.Context, symbol string, from, before time.Time, limit int) ([]QuantGlassSnapshot, error) {
	if s == nil {
		return nil, errors.New("order store is nil")
	}
	if !from.Before(before) || limit < 1 || limit > 5000 {
		return nil, errors.New("invalid QuantGlass snapshot range or limit")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	out := []QuantGlassSnapshot{}
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, r := range s.state.QuantGlassSnapshots {
			if !r.Slot.Before(from) && r.Slot.Before(before) && (symbol == "" || r.Symbol == symbol) {
				out = append(out, r)
			}
		}
		slices.SortFunc(out, func(a, b QuantGlassSnapshot) int { return a.Slot.Compare(b.Slot) })
		out = out[:min(len(out), limit)]
		for i := range out {
			out[i].Payload = bytes.Clone(out[i].Payload)
		}
		return out, nil
	}
	query := `SELECT slot_ts, symbol, status, message, finished_at, payload
		FROM tvbot_quantglass_snapshots WHERE slot_ts >= ? AND slot_ts < ?`
	args := []any{from.UnixMilli(), before.UnixMilli()}
	if symbol != "" {
		query += " AND symbol = ?"
		args = append(args, symbol)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY slot_ts LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r QuantGlassSnapshot
		var slot int64
		var finished string
		var payload []byte
		if err := rows.Scan(&slot, &r.Symbol, &r.Status, &r.Message, &finished, &payload); err != nil {
			return nil, err
		}
		r.Slot = time.UnixMilli(slot).UTC()
		if r.FinishedAt, err = time.Parse(time.RFC3339Nano, finished); err != nil {
			return nil, err
		}
		r.Payload = payload
		out = append(out, r)
	}
	return out, rows.Err()
}
