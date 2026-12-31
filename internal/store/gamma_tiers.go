package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// One atomic, immutable gzip JSON record per symbol/minute, including the
// original contract names, OI, per-contract Gamma and source timestamps.
func (s *Store) SaveGammaTiers(ctx context.Context, p domain.GammaTierMinute) error {
	if p.Slot.IsZero() || !p.Slot.Equal(p.Slot.Truncate(time.Minute)) || p.ObservedAt.Before(p.Slot) || !p.ObservedAt.Before(p.Slot.Add(time.Minute)) || p.IndexPrice <= 0 || len(p.Groups) != 3 || len(p.Contracts) == 0 {
		return fmt.Errorf("invalid tier minute")
	}
	for _, group := range []string{"inverse", "usdc", "combined"} {
		if len(p.Groups[group]) != 9 {
			return fmt.Errorf("missing %s tier rows", group)
		}
	}
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if err := json.NewEncoder(w).Encode(p); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_, err := s.options().ExecContext(ctx, `INSERT INTO deribit_gamma_tiers(symbol,ts,payload) VALUES(?,?,?) ON CONFLICT(symbol,ts) DO NOTHING`, p.Symbol, p.Slot.UnixMilli(), b.Bytes())
	return err
}
