package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

type MakerFlipPoint struct {
	domain.GammaFlipSnapshot
	ObservedAt time.Time `json:"observed_at"`
}

// Keep incomplete snapshots in the timeline so they invalidate an earlier level.
func (s *Store) MakerFlipPoints(ctx context.Context, symbol string, from, to time.Time) ([]MakerFlipPoint, error) {
	rows, err := s.options().QueryContext(ctx, `SELECT COALESCE(c.payload,g.payload) FROM gamma_flip_history g
 LEFT JOIN option_chain_history c USING(symbol,ts)
 WHERE g.symbol=? AND g.ts>=? AND g.ts<? ORDER BY g.ts`, symbol, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MakerFlipPoint
	for rows.Next() {
		var raw []byte
		var p MakerFlipPoint
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ObservedAt.IsZero() {
			p.ObservedAt = p.Time.Add(2 * time.Minute)
		}
		if p.ObservedAt.Before(p.Time) {
			p.ObservedAt = p.Time
		}
		if p.ObservedAt.Before(to) {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}
