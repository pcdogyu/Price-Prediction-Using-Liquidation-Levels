package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// A day from still-queryable contracts is a sample, never a complete chain.
// Stage counters and sums together so resuming cannot count a contract twice.
type MakerJob struct {
	MakerProgress
	Names         []string
	MinuteEnd     int64
	OlderEnds     []int64
	Days, Minutes map[int64]*MakerBucket
}
type MakerBucket struct {
	domain.Premium
	Contracts, Trades int
}

func (s *Store) LoadMakerJob(ctx context.Context, sym string) (MakerJob, error) {
	var job MakerJob
	var data []byte
	err := s.options().QueryRowContext(ctx, "SELECT payload FROM maker_job WHERE symbol=?", sym).Scan(&data)
	if err == sql.ErrNoRows {
		return job, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &job)
	}
	return job, err
}

func (s *Store) SaveMakerJob(ctx context.Context, sym string, j MakerJob) error {
	tx, err := s.options().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	j.Updated = time.Now().UnixMilli()
	if j.Finished || j.Done == 10 || j.Done%100 == 0 {
		for t, b := range j.Days {
			if _, err = tx.ExecContext(ctx, `INSERT INTO maker_day VALUES(?,?,?,?,?,?,?) ON CONFLICT(symbol,ts) DO UPDATE SET buy=excluded.buy,sell=excluded.sell,calls=excluded.calls,puts=excluded.puts,contracts=excluded.contracts WHERE excluded.contracts>=maker_day.contracts`, sym, t, b.Buy, b.Sell, b.Calls, b.Puts, b.Contracts); err != nil {
				return err
			}
		}
	}
	if j.Finished || j.MinuteEnd > 0 && j.Done >= 2*len(j.Names) && j.Done%len(j.Names) == 0 {
		// A missing or expired contract can make the REST sum incomplete.
		// Only promote when the independent stream confirms the exact count.
		for t, b := range j.Minutes {
			if b.Trades == 0 {
				continue
			}
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO maker_minute
 SELECT symbol,ts,?,?,?,?,1 FROM binance_gex_minute WHERE symbol=? AND ts=? AND trade_issue='' AND blocks=0 AND trades=? AND trade_call IS NOT NULL AND trade_put IS NOT NULL`, b.Buy, b.Sell, b.Calls, b.Puts, sym, t, b.Trades); err != nil {
				return err
			}
		}
		j.Minutes = map[int64]*MakerBucket{}
		if j.Finished {
			j.Names = nil
			j.Days = nil
			j.OlderEnds = nil
		} else if len(j.OlderEnds) > 0 {
			j.MinuteEnd = j.OlderEnds[0]
			j.OlderEnds = j.OlderEnds[1:]
		}
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO maker_job VALUES(?,?)", sym, raw); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MakerGaps(ctx context.Context, sym string, end int64) ([]int64, error) {
	start := end - 365*86400000
	// Zero trades on an uninterrupted subscription is independently verifiable.
	if _, err := s.options().ExecContext(ctx, `INSERT OR IGNORE INTO maker_minute SELECT symbol,ts,0,0,0,0,1 FROM binance_gex_minute WHERE symbol=? AND ts>=? AND ts<? AND trades=0 AND trade_issue='' AND trade_call IS NOT NULL AND trade_put IS NOT NULL`, sym, start, end); err != nil {
		return nil, err
	}
	// Binance caps minute responses at 1,000 rows. Select non-overlapping
	// pages newest first, skipping all ranges without verifiable trades.
	rows, err := s.options().QueryContext(ctx, `SELECT g.ts FROM binance_gex_minute g LEFT JOIN maker_minute p USING(symbol,ts) WHERE g.symbol=? AND g.ts>=? AND g.ts<? AND p.ts IS NULL AND g.trade_issue='' AND g.blocks=0 AND g.trades>0 ORDER BY g.ts DESC`, sym, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ends []int64
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return nil, err
		}
		if len(ends) == 0 || ts < ends[len(ends)-1]-1000*domain.GEXMinuteMS {
			ends = append(ends, ts+domain.GEXMinuteMS)
		}
	}
	return ends, rows.Err()
}
