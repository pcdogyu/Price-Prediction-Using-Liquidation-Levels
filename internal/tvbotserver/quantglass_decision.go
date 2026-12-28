package server

import (
	"context"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

type QuantGlassProfileProvider func(context.Context, string) (domain.QuantGlassProfile, error)
type QuantGlassTotalsProvider func(context.Context, string, time.Time) (domain.QuantGlassLiquidations, error)

// Record only decision inputs. Never serialize the tenant, exchange client,
// credentials, order request or the enclosing trading configuration.
type QuantGlassDecision struct {
	Version                int                            `json:"version"`
	Revision               string                         `json:"revision"`
	Slot                   time.Time                      `json:"slot"`
	EvaluatedAt            time.Time                      `json:"evaluated_at"`
	Symbol                 string                         `json:"symbol"`
	Environment            string                         `json:"environment"`
	Settings               config.QuantGlassConfig        `json:"settings"`
	MarkPrice              *float64                       `json:"mark_price"`
	MarkReadAt             time.Time                      `json:"mark_read_at,omitzero"`
	ReferencePrice         *float64                       `json:"reference_price"`
	Signal                 float64                        `json:"signal"`
	Gamma                  GammaSnapshot                  `json:"gamma"`
	GammaReadAt            time.Time                      `json:"gamma_read_at,omitzero"`
	GammaChecked           bool                           `json:"gamma_checked"`
	CloseProfile           *domain.QuantGlassProfile      `json:"close_profile,omitempty"`
	CloseProfileReadAt     time.Time                      `json:"close_profile_read_at,omitzero"`
	ProfileReadAt          time.Time                      `json:"profile_read_at,omitzero"`
	ValueAreaChecked       bool                           `json:"value_area_checked"`
	POCChecked             bool                           `json:"poc_checked"`
	GammaSign              int                            `json:"gamma_sign"`
	Profile                domain.QuantGlassProfile       `json:"profile"`
	Liquidations           *domain.QuantGlassLiquidations `json:"liquidations"`
	Positions              []QuantGlassPosition           `json:"positions"`
	Hedge                  bool                           `json:"hedge"`
	RequiredEntry          int                            `json:"required_entry_signals"`
	EntryCount             int                            `json:"entry_signals"`
	CloseCount             int                            `json:"close_signals"`
	CheckedLiquidationSide string                         `json:"checked_liquidation_side,omitempty"`
	LiquidationMatched     *bool                          `json:"liquidation_matched,omitempty"`
	Plan                   string                         `json:"plan,omitempty"`
	Side                   string                         `json:"position_side,omitempty"`
	Quantity               string                         `json:"quantity,omitempty"`
	Submitted              bool                           `json:"submitted"`
	Status                 string                         `json:"status"`
	Reason                 string                         `json:"reason"`
}

type QuantGlassPosition struct {
	Side       string `json:"side"`
	Amount     string `json:"amount"`
	EntryPrice string `json:"entry_price"`
	UpdatedMS  int64  `json:"updated_ms"`
}

func effectiveQuantGlassSettings(q config.QuantGlassConfig) config.QuantGlassConfig {
	cooldown := q.EffectiveCloseCooldownMinutes()
	q.CloseCooldownMinutes = &cooldown
	q.EntryConfirmationCount = q.EffectiveEntryConfirmationCount()
	q.ConfirmationCount = q.EffectiveConfirmationCount()
	q.ConfirmationMode = q.EffectiveConfirmationMode()
	q.MinCloseImbalancePercent = q.EffectiveCloseImbalancePercent()
	q.MaxEntries = q.EffectiveMaxEntries()
	q.LongAddDeviationPct = q.EffectiveLongAddDeviationPct()
	q.ShortAddDeviationPct = q.EffectiveShortAddDeviationPct()
	return q
}

// ExecuteQuantGlassWithSnapshot evaluates exactly once. All provider overrides
// are local to this run, so concurrent tenants cannot share cached inputs.
func (s *Server) ExecuteQuantGlassWithSnapshot(ctx context.Context, settings config.QuantGlassConfig, imbalance, referencePrice float64, slot time.Time) QuantGlassDecision {
	run := *s
	d := QuantGlassDecision{Version: 1, Revision: s.BuildInfo.CommitHash, Slot: slot.UTC(), Symbol: settings.Symbol, Settings: effectiveQuantGlassSettings(settings)}
	if referencePrice > 0 && referencePrice <= math.MaxFloat64 {
		d.ReferencePrice = &referencePrice
	}
	if math.Abs(imbalance) <= 1 {
		d.Signal = imbalance
	}
	run.observeQuantGlassGates(&d)
	d.Status, d.Reason = run.executeQuantGlass(ctx, settings, imbalance, referencePrice, slot, &d)
	if d.EvaluatedAt.IsZero() {
		// For instance, a pending order can stop the evaluation before the
		// strategy reads market inputs. Unknown price and positions stay null.
		d.EvaluatedAt = s.now()
	}
	// Only supplement unused inputs after the order lock is released. Never
	// retry a failed gate or replace a value that the strategy actually saw.
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !d.GammaChecked {
		s.readQuantGlassGamma(readCtx, &d)
	}
	if !d.ValueAreaChecked && !d.POCChecked {
		_, _ = s.readQuantGlassProfile(readCtx, &d)
	}
	if s.QuantGlassTotalsProvider != nil && d.CheckedLiquidationSide == "" {
		if totals, err := s.QuantGlassTotalsProvider(readCtx, d.Symbol, d.EvaluatedAt); err == nil {
			d.Liquidations = &totals
		}
	}
	return d
}

func (s *Server) readQuantGlassGamma(ctx context.Context, d *QuantGlassDecision) {
	d.GammaReadAt = s.now()
	d.Gamma.State = "unavailable"
	if s.GammaProvider != nil {
		d.Gamma = s.GammaProvider(ctx, d.Symbol)
		if v := d.Gamma.Value; v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
			d.Gamma.State = "unavailable"
			d.Gamma.Value = nil
		}
	}
	d.GammaSign = d.Gamma.sign()
}

func (s *Server) readQuantGlassProfile(ctx context.Context, d *QuantGlassDecision) (domain.QuantGlassProfile, error) {
	profile := domain.QuantGlassProfile{State: "unavailable"}
	var err error
	if s.QuantGlassProfileProvider != nil {
		profile, err = s.QuantGlassProfileProvider(ctx, d.Symbol)
		if err != nil {
			profile = domain.QuantGlassProfile{State: "unavailable"}
		}
	}
	// A failed trend add can fall through to a reverse close. Preserve
	// the original value area as well as the POC actually used to close.
	if d.ValueAreaChecked && d.POCChecked {
		d.CloseProfile, d.CloseProfileReadAt = &profile, s.now()
	} else {
		d.Profile, d.ProfileReadAt = profile, s.now()
	}
	return profile, err
}

func (s *Server) observeQuantGlassGates(d *QuantGlassDecision) {
	if s.QuantGlassProfileProvider != nil {
		s.QuantGlassValueAreaProvider = func(ctx context.Context, _ string) (float64, float64, bool, error) {
			d.ValueAreaChecked = true
			profile, err := s.readQuantGlassProfile(ctx, d)
			if err != nil || profile.VAL == nil || profile.VAH == nil {
				return 0, 0, false, err
			}
			return *profile.VAL, *profile.VAH, true, nil
		}
		s.QuantGlassPOCProvider = func(ctx context.Context, _ string) (float64, bool, error) {
			d.POCChecked = true
			profile, err := s.readQuantGlassProfile(ctx, d)
			if err != nil || profile.POC == nil {
				return 0, false, err
			}
			return *profile.POC, true, nil
		}
	}
	if s.QuantGlassTotalsProvider != nil {
		// Use the original gate's exact clock, even if a cooldown check
		// required a round trip to the exchange after the mark was read.
		s.QuantGlassLiquidationProvider = func(ctx context.Context, symbol, side string, at time.Time) (bool, error) {
			d.CheckedLiquidationSide = side
			totals, err := s.QuantGlassTotalsProvider(ctx, symbol, at)
			if err != nil {
				return false, err
			}
			d.Liquidations = &totals
			matched := totals.Matches(side)
			d.LiquidationMatched = &matched
			return matched, nil
		}
	}
}
