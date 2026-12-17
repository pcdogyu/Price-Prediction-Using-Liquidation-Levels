package app

import (
	"context"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const (
	alertGammaBTCAnchor = "BTCUSDT"
	alertGammaETHAnchor = "ETHUSDT"
)

// CurrentGammaFlipSnapshot exposes the freshness-checked Binance options GEX
// snapshot for the pair handled by the TVBot entry guard.
func (s *Service) CurrentGammaFlipSnapshot(ctx context.Context, symbol string) domain.GammaFlipSnapshot {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	out := domain.GammaFlipSnapshot{Symbol: symbol, State: "unavailable", FlipState: "unavailable"}
	if s == nil || s.store == nil || symbol == "" {
		return out
	}
	view, err := s.store.LatestGamma(ctx, symbol)
	if err != nil {
		return out
	}
	out = domain.GammaFlipSnapshotFromView(view)
	if out.Time.IsZero() || out.Time.After(time.Now().UTC().Add(2*time.Minute)) || time.Since(out.Time) > domain.GammaFlipSnapshotMaxAge {
		out.State = "stale"
	}
	return out
}

// GammaFlipHistory returns the compact snapshots used for auditable trades
// and regime confirmation in live execution and historical analysis.
func (s *Service) GammaFlipHistory(ctx context.Context, symbol string, from, to time.Time) ([]domain.GammaFlipSnapshot, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if s == nil || s.store == nil || symbol == "" {
		return nil, nil
	}
	return s.store.GammaFlipHistory(ctx, symbol, from, to)
}

// CurrentGamma reads the pair's in-memory Deribit snapshot first and
// falls back to the persisted latest value during startup or after a collector
// restart. An unfiltered view has no single Gamma value.
func (s *Service) CurrentGamma(ctx context.Context, symbol string) domain.AlertGamma {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	out := domain.AlertGamma{AnchorSymbol: symbol, State: "unavailable"}
	if symbol == "" {
		out.State = "per_symbol"
		return out
	}
	if s == nil {
		return out
	}

	var snapshot domain.OptionGammaPoint
	var found bool
	if s.dashboard != nil {
		s.dashboard.RLock()
		snapshot, found = s.dashboard.deribit[symbol]
		s.dashboard.RUnlock()
	}
	if !found && s.store != nil {
		if stored, err := s.store.LatestOptionGamma(ctx, symbol); err == nil {
			snapshot = stored
			found = true
		}
	}
	if !found || snapshot.Time.IsZero() || snapshot.Gamma == nil {
		return out
	}

	state := strings.ToLower(strings.TrimSpace(snapshot.State))
	if state == "" {
		state = "ok"
	}
	out.State = state
	value := *snapshot.Gamma
	out.Gamma = &value
	updated := snapshot.Time.UTC()
	out.UpdatedAt = &updated

	now := time.Now().UTC()
	if updated.After(now.Add(2*time.Minute)) || now.Sub(updated) > domain.OptionGammaStaleAfter {
		out.State = "stale"
		return out
	}
	if state == "ok" || state == "partial" {
		out.Ignored = value < 0
	}
	return out
}

func (rtm *alertRuntime) gammaIgnored(ctx context.Context, symbol string) bool {
	if rtm == nil || rtm.service == nil {
		return false
	}
	return rtm.service.gammaPolicyForTenant(rtm.tenantID) == "ignore" && rtm.service.CurrentGamma(ctx, symbol).Ignored
}
