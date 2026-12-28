package server

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	tvbotbinance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	tvbotgate "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotgate"
	tvbottrading "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

const gammaNegativeCode = "gamma_negative"

// GammaSnapshot is the Deribit value for the traded pair.
type GammaSnapshot struct {
	State     string     `json:"state"`
	Value     *float64   `json:"value"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type GammaProvider func(context.Context, string) GammaSnapshot

type GammaFlipSnapshotProvider func(context.Context, string) domain.GammaFlipSnapshot

type GammaFlipHistoryProvider func(context.Context, string, time.Time, time.Time) ([]domain.GammaFlipSnapshot, error)

func gammaOrderSymbol(signal tvbottrading.Signal, cfg tvbotconfig.Config) string {
	switch signal.TargetExchange {
	case tvbottrading.ExchangeBinance:
		symbol, _ := tvbotbinance.DeriveUSDMSymbol(signal.Coinpair, signal.Ticker)
		return symbol
	case tvbottrading.ExchangeOKX:
		instID, err := okxPositionCloseInstrumentID(cfg, signal)
		if err == nil {
			return admissionSymbolKey(signal.TargetExchange, instID, "")
		}
	case tvbottrading.ExchangeGate:
		contract, err := tvbotgate.DeriveContract(signal)
		if err == nil {
			return admissionSymbolKey(signal.TargetExchange, contract, "")
		}
	default:
		return admissionSignalSymbol(signal)
	}
	return ""
}

func (s *Server) applyTVOrderGammaFlipGuard(ctx context.Context, signal *tvbottrading.Signal, cfg tvbotconfig.Config, at time.Time) string {
	if signal == nil || signal.PositionEffect != tvbottrading.PositionEffectOpen ||
		!cfg.Trading.GammaFlipGuardEnabled || s == nil || (s.GammaFlipProvider == nil && signal.GammaFlipSnapshot == nil) ||
		manualAlertOrderBypassesGamma(*signal) {
		return ""
	}
	symbol := gammaOrderSymbol(*signal, cfg)
	if signal.GammaFlipSnapshot == nil && s.GammaFlipProvider != nil {
		snapshot := s.GammaFlipProvider(ctx, symbol)
		signal.GammaFlipSnapshot = &snapshot
	}
	from := at.Add(-2 * time.Hour)
	history := []domain.GammaFlipSnapshot{}
	if s.GammaFlipHistoryProvider != nil {
		if rows, err := s.GammaFlipHistoryProvider(ctx, symbol, from, at.Add(time.Millisecond)); err == nil {
			history = rows
		}
	}
	if signal.GammaFlipSnapshot != nil && !signal.GammaFlipSnapshot.Time.IsZero() {
		found := false
		for i := range history {
			if history[i].Time.Equal(signal.GammaFlipSnapshot.Time) {
				history[i] = *signal.GammaFlipSnapshot
				found = true
				break
			}
		}
		if !found {
			history = append(history, *signal.GammaFlipSnapshot)
		}
	}
	decision := domain.EvaluateGammaFlip(history, at, cfg.Trading.GammaFlipNearPct, cfg.Trading.GammaFlipConfirmSamples)
	if !decision.Available {
		return ""
	}
	// Proximity to Gamma Flip and insufficient confirmation are informational
	// states only. They must not prevent an order; the separate negative-Gamma
	// policy remains responsible for its existing opening behavior.
	switch decision.Reason {
	case "gamma_flip_near", "gamma_flip_unconfirmed":
		return ""
	default:
		return decision.Reason
	}
}

func (s *Server) SetGammaProvider(provider GammaProvider) {
	if s == nil {
		return
	}
	s.GammaProvider = provider
}

func (s *Server) SetGammaFlipProviders(snapshot GammaFlipSnapshotProvider, history GammaFlipHistoryProvider) {
	if s == nil {
		return
	}
	s.GammaFlipProvider = snapshot
	s.GammaFlipHistoryProvider = history
}

func (s *Server) applyTVOrderGammaPolicy(ctx context.Context, signal *tvbottrading.Signal, cfg tvbotconfig.Config) bool {
	if signal == nil || signal.PositionEffect != tvbottrading.PositionEffectOpen || s == nil ||
		cfg.Trading.GammaNegativePolicy != tvbotconfig.GammaNegativePolicyIgnore {
		return false
	}
	symbol := gammaOrderSymbol(*signal, cfg)
	if symbol == "" {
		return false
	}
	// Preserve the signal-time decision when the snapshot identifies the
	// traded pair. Legacy queued payloads could carry another pair's Gamma.
	if strings.EqualFold(strings.TrimSpace(signal.GammaSymbol), symbol) && strings.TrimSpace(signal.GammaState) != "" {
		return (GammaSnapshot{State: signal.GammaState, Value: signal.GammaValue}).negative()
	}
	return s.GammaProvider != nil && s.GammaProvider(ctx, symbol).negative()
}

func (s *Server) gammaPositionCloseEnabled(cfg tvbotconfig.Config) bool {
	return s != nil && s.GammaProvider != nil && cfg.Trading.GammaNegativePolicy == tvbotconfig.GammaNegativePolicyIgnore
}

func (s *Server) negativeGammaCloseActive(ctx context.Context, cfg tvbotconfig.Config, symbol string) bool {
	return symbol != "" && s.gammaPositionCloseEnabled(cfg) && s.GammaProvider(ctx, symbol).negative()
}

func (snapshot GammaSnapshot) negative() bool {
	return snapshot.sign() < 0
}

// Zero and unusable snapshots have no directional regime.
func (snapshot GammaSnapshot) sign() int {
	state := strings.ToLower(strings.TrimSpace(snapshot.State))
	if (state != "ok" && state != "partial") || snapshot.Value == nil || math.IsNaN(*snapshot.Value) || math.IsInf(*snapshot.Value, 0) {
		return 0
	}
	if *snapshot.Value < 0 {
		return -1
	}
	if *snapshot.Value > 0 {
		return 1
	}
	return 0
}

// manualAlertOrderBypassesGamma identifies order requests created by the
// authenticated alerts-page "触发下单" action. These signals still pass
// through the rest of the /tvorder validation and risk pipeline, but the
// operator explicitly requested the persisted alert direction, so the
// automatic negative-Gamma opening gate must not ignore or flip it.
func manualAlertOrderBypassesGamma(signal tvbottrading.Signal) bool {
	if signal.PositionEffect != tvbottrading.PositionEffectOpen {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(signal.Condition)) {
	case "manual_liquidation_trigger", "value_area_manual":
		return true
	default:
		return false
	}
}

func tvOrderEntryIntent(action tvbottrading.Side) string {
	if action == tvbottrading.ActionShort {
		return "entry_short"
	}
	return "entry_long"
}
