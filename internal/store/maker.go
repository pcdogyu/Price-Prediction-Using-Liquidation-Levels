package store

import (
	"bytes"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const makerSchema = `
CREATE TABLE IF NOT EXISTS maker_minute(symbol TEXT,ts INTEGER,buy REAL,sell REAL,calls REAL,puts REAL,backfill INTEGER,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS maker_minute_retention ON maker_minute(ts);
CREATE TABLE IF NOT EXISTS maker_profile(symbol TEXT,ts INTEGER,payload BLOB,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS maker_profile_retention ON maker_profile(ts);
CREATE TABLE IF NOT EXISTS maker_day(symbol TEXT,ts INTEGER,buy REAL,sell REAL,calls REAL,puts REAL,contracts INTEGER,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS maker_day_retention ON maker_day(ts);
CREATE TABLE IF NOT EXISTS maker_job(symbol TEXT PRIMARY KEY, payload BLOB);
`

type MakerProfile struct {
	Levels []domain.GammaLevel
	Pain   map[string]float64
}

func saveMakerProfile(ctx context.Context, tx *sql.Tx, g domain.GammaView) error {
	if g.State != "ok" || len(g.Levels) == 0 {
		return nil
	}
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if err := json.NewEncoder(w).Encode(MakerProfile{g.Levels, g.MaxPain}); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO maker_profile VALUES(?,?,?)", g.Symbol, g.Time.UnixMilli(), buf.Bytes())
	return err
}

func (s *Store) MakerSnapshot(ctx context.Context, sym string, at time.Time) (domain.OptionChainSnapshot, MakerProfile, error) {
	var c domain.OptionChainSnapshot
	var p MakerProfile
	var raw, data []byte
	err := s.options().QueryRowContext(ctx, `SELECT c.payload,p.payload FROM option_chain_history c LEFT JOIN maker_profile p USING(symbol,ts) WHERE c.symbol=? AND c.ts=?`, sym, at.UnixMilli()).Scan(&raw, &data)
	if err == sql.ErrNoRows {
		return c, p, nil
	}
	if err != nil {
		return c, p, err
	}
	if err = json.Unmarshal(raw, &c); err != nil {
		return c, p, err
	}
	if len(data) > 0 {
		r, e := zlib.NewReader(bytes.NewReader(data))
		if e != nil {
			return c, p, e
		}
		defer r.Close()
		err = json.NewDecoder(r).Decode(&p)
	}
	return c, p, err
}

type MakerPoint struct {
	At                     int64
	Close, Position, Trade *float64
	Expired                int
	Premium                *domain.Premium
}

func (s *Store) MakerMinutes(ctx context.Context, sym string, from, to int64) ([]MakerPoint, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT g.ts,g.net_close,g.oi_flow,g.trade_call+g.trade_put,g.expired,p.buy,coalesce(p.sell,0),coalesce(p.calls,0),coalesce(p.puts,0)
 FROM binance_gex_minute g LEFT JOIN maker_minute p USING(symbol,ts)
 WHERE g.symbol=? AND g.ts>=? AND g.ts<? ORDER BY g.ts`, sym, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MakerPoint
	for rows.Next() {
		var v MakerPoint
		var b sql.NullFloat64
		var p domain.Premium
		if err = rows.Scan(&v.At, &v.Close, &v.Position, &v.Trade, &v.Expired, &b, &p.Sell, &p.Calls, &p.Puts); err != nil {
			return nil, err
		}
		if b.Valid {
			p.Buy = b.Float64
			v.Premium = &p
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type MakerCurvePoint struct {
	Net, Spot, Flip        *float64
	SpotTime, SnapshotTime int64
}

// Bucket by collection completion, retaining the last pre-window prices
// in bucket -1. An incomplete chain explicitly invalidates the previous Flip.
func (s *Store) MakerCurve(ctx context.Context, sym string, from, to, step int64) (map[int64]MakerCurvePoint, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT g.ts,coalesce(c.payload,g.payload) FROM gamma_flip_history g LEFT JOIN option_chain_history c USING(symbol,ts) WHERE g.symbol=? AND g.ts>=? AND g.ts<? ORDER BY g.ts`, sym, from-domain.GammaFlipSnapshotMaxAge.Milliseconds(), to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]MakerCurvePoint{}
	for rows.Next() {
		var ts int64
		var raw []byte
		if err = rows.Scan(&ts, &raw); err != nil {
			return nil, err
		}
		var v struct {
			State     string
			Observed  time.Time `json:"observed_at"`
			Net       *float64  `json:"gamma_value"`
			Spot      *float64  `json:"spot_price"`
			Flip      *float64  `json:"gamma_flip"`
			FlipState string    `json:"flip_state"`
		}
		if err = json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		t := v.Observed.UnixMilli()
		if v.Observed.IsZero() {
			t = ts + 120000
		}
		if t < ts || t >= to {
			continue
		}
		bucket := int64(-1)
		if t >= from {
			bucket = (t - from) / step
		}
		p := out[bucket]
		p.SnapshotTime, p.Flip = ts, nil
		if v.State == "ok" && v.FlipState == "ok" && v.Flip != nil && *v.Flip > 0 {
			p.Flip = v.Flip
		}
		if bucket >= 0 && v.State == "ok" && v.Net != nil {
			p.Net = v.Net
		}
		if v.Spot != nil && *v.Spot > 0 && (v.State == "ok" || v.State == "partial") {
			p.Spot, p.SpotTime = v.Spot, ts
		}
		out[bucket] = p
	}
	return out, rows.Err()
}

type MakerDay struct {
	At int64
	domain.Premium
	Contracts int
}
type MakerProgress struct {
	Done, Total, Failed int
	Start, End, Updated int64
	Finished            bool
}

func (s *Store) MakerArchive(ctx context.Context, sym string, at int64) ([]MakerDay, MakerProgress, error) {
	var progress MakerProgress
	var raw []byte
	err := s.options().QueryRowContext(ctx, "SELECT payload FROM maker_job WHERE symbol=?", sym).Scan(&raw)
	if err == nil {
		if err = json.Unmarshal(raw, &progress); err != nil {
			return nil, progress, err
		}
	} else if err != sql.ErrNoRows {
		return nil, progress, err
	}
	rows, err := s.options().QueryContext(ctx, "SELECT ts,buy,sell,calls,puts,contracts FROM maker_day WHERE symbol=? AND ts+86400000<=? AND ts>=? ORDER BY ts DESC", sym, at, at-365*86400000)
	if err != nil {
		return nil, progress, err
	}
	defer rows.Close()
	var out []MakerDay
	for rows.Next() {
		var d MakerDay
		if err = rows.Scan(&d.At, &d.Buy, &d.Sell, &d.Calls, &d.Puts, &d.Contracts); err != nil {
			return nil, progress, err
		}
		out = append(out, d)
	}
	return out, progress, rows.Err()
}
