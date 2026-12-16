// Package valuearea contains the value-area crossing strategy.
// It deliberately has no persistence or exchange dependencies so the crossing
// and re-arm rules can be tested independently of the alert runtime.
package valuearea

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

type state struct {
	sessionStart  time.Time
	val, vah      float64
	previous      float64
	havePrice     bool
	mode          StrategyMode
	negativeGamma bool
	longArmed     bool
	shortArmed    bool
	lastTradeID   int64
	lastTradeAt   time.Time
	observation   boundaryObservation
}

const (
	observationWindow  = 30 * time.Second
	confirmationTime   = 2 * time.Second
	confirmationTrades = 3
)

type boundaryObservation struct {
	id                 string
	started, reentered time.Time
	above              bool
	extreme            float64
	withBreak, against float64
	directionalTrades  int
}

// StrategyMode controls how a value-area boundary is interpreted. Legacy
// mode preserves the original fade-on-breakout behavior; adaptive mode uses
// Gamma to choose between mean reversion and trend continuation.
type StrategyMode string

const (
	StrategyModeLegacy   StrategyMode = "legacy"
	StrategyModeAdaptive StrategyMode = "adaptive"
)

// Engine is one independent state machine. The application creates one per
// alert runtime, so tenant history and restart de-duplication stay isolated.
type Engine struct {
	states map[string]state
}

func New() *Engine { return &Engine{states: make(map[string]state)} }

func (e *Engine) Reset(symbol string) { delete(e.states, normalizeSymbol(symbol)) }

// Process consumes one live price and the latest profile/Gamma snapshots. It
// returns at most one signal. A profile/session/boundary change establishes a
// new baseline and cannot itself create a crossing.
func (e *Engine) Process(tick domain.PriceTick, profile domain.VolumeProfile, gamma domain.AlertGamma) (domain.TradeSignal, bool) {
	return e.process(tick, profile, gamma, StrategyModeLegacy)
}

// ProcessWithMode consumes one price using the requested boundary strategy.
// Adaptive mode intentionally treats missing, stale, unhealthy, or zero Gamma
// as the positive-Gamma mean-reversion mode, while legacy mode keeps its
// original strict Gamma validation.
func (e *Engine) ProcessWithMode(tick domain.PriceTick, profile domain.VolumeProfile, gamma domain.AlertGamma, mode StrategyMode) (domain.TradeSignal, bool) {
	if mode != StrategyModeAdaptive {
		mode = StrategyModeLegacy
	}
	return e.process(tick, profile, gamma, mode)
}

func (e *Engine) process(tick domain.PriceTick, profile domain.VolumeProfile, gamma domain.AlertGamma, mode StrategyMode) (domain.TradeSignal, bool) {
	if e == nil || !validTick(tick) || !validProfile(profile) || normalizeSymbol(profile.Symbol) != normalizeSymbol(tick.Symbol) || (mode == StrategyModeLegacy && !validGamma(tick.Time, gamma)) {
		if e != nil && tick.Symbol != "" {
			delete(e.states, normalizeSymbol(tick.Symbol))
		}
		return domain.TradeSignal{}, false
	}

	symbol := normalizeSymbol(tick.Symbol)
	current := e.states[symbol]
	negativeGamma := mode == StrategyModeAdaptive && adaptiveNegativeGamma(tick.Time, gamma)
	// An observation keeps its original boundaries until confirmation or expiry.
	// A new session or Gamma regime always discards the observation.
	pinned := current.observation.id != "" && current.sessionStart.Equal(profile.SessionStart) &&
		tick.Time.Sub(current.observation.started) <= observationWindow
	if !current.havePrice || (!pinned && !sameProfile(current, profile)) || current.mode != mode || current.negativeGamma != negativeGamma {
		current = state{
			sessionStart: profile.SessionStart.UTC(), val: *profile.VAL, vah: *profile.VAH,
			previous: tick.Price, havePrice: true,
			mode: mode, negativeGamma: negativeGamma,
			lastTradeID: tick.TradeID, lastTradeAt: tick.Time,
		}
		if mode == StrategyModeAdaptive {
			current.longArmed = tick.Price < *profile.VAL
			current.shortArmed = tick.Price > *profile.VAH
		} else {
			current.longArmed = tick.Price >= *profile.VAL
			current.shortArmed = tick.Price <= *profile.VAH
		}
		e.states[symbol] = current
		return domain.TradeSignal{}, false
	}
	if negativeGamma {
		signal, ok := current.observeBreakout(symbol, tick, gamma)
		e.states[symbol] = current
		return signal, ok
	}

	previous := current.previous
	wasInside := previous >= current.val && previous <= current.vah
	longCross, shortCross := false, false
	if mode == StrategyModeAdaptive {
		// Positive or unusable Gamma waits for price to re-enter the value area.
		longCross = current.longArmed && previous < current.val && tick.Price >= current.val && tick.Price <= current.vah
		shortCross = current.shortArmed && previous > current.vah && tick.Price <= current.vah && tick.Price >= current.val
	} else {
		longCross = current.longArmed && wasInside && tick.Price < current.val
		shortCross = current.shortArmed && wasInside && tick.Price > current.vah
	}
	current.previous = tick.Price
	if mode == StrategyModeAdaptive {
		if tick.Price < current.val {
			current.longArmed = true
		}
		if tick.Price > current.vah {
			current.shortArmed = true
		}
	} else {
		if tick.Price >= current.val {
			current.longArmed = true
		}
		if tick.Price <= current.vah {
			current.shortArmed = true
		}
	}
	if longCross {
		current.longArmed = false
	}
	if shortCross {
		current.shortArmed = false
	}
	e.states[symbol] = current
	if !longCross && !shortCross {
		return domain.TradeSignal{}, false
	}

	boundary, boundaryPrice, side := "val", current.val, "long"
	if shortCross {
		boundary, boundaryPrice, side = "vah", current.vah, "short"
	}
	effect := "close"
	if mode == StrategyModeAdaptive || (gamma.Gamma != nil && *gamma.Gamma > 0) {
		effect = "open"
	}
	var gammaValue *float64
	if validGamma(tick.Time, gamma) {
		value := *gamma.Gamma
		gammaValue = &value
	}
	id := signalID(symbol, profile.SessionStart, boundary, tick)
	return domain.TradeSignal{
		ID: id, AlertID: "value-area:" + id, Symbol: symbol, Kind: domain.SignalValueArea,
		Side: side, LiquidationSide: side, CreatedAt: tick.Time.UTC(), ReferencePrice: tick.Price,
		GammaIgnored: effect == "close", OpenAllowed: effect == "open", CloseAllowed: true,
		PositionEffect: effect, Boundary: boundary, BoundaryPrice: boundaryPrice,
		VAL: current.val, VAH: current.vah, GammaValue: gammaValue, GammaState: gamma.State,
	}, true
}

func (s *state) observeBreakout(symbol string, tick domain.PriceTick, gamma domain.AlertGamma) (domain.TradeSignal, bool) {
	empty := domain.TradeSignal{}
	if tick.TradeID <= s.lastTradeID || tick.Time.Before(s.lastTradeAt) {
		return empty, false
	}
	wasInside := s.previous >= s.val && s.previous <= s.vah
	contiguous := s.lastTradeID+1 == tick.TradeID
	s.previous, s.lastTradeID, s.lastTradeAt = tick.Price, tick.TradeID, tick.Time
	notional := tick.Price * tick.Quantity
	if !contiguous || notional <= 0 || math.IsNaN(notional) || math.IsInf(notional, 0) {
		s.observation = boundaryObservation{}
		return empty, false
	}
	inside := tick.Price >= s.val && tick.Price <= s.vah
	obs := &s.observation
	if obs.id != "" && (tick.Time.Sub(obs.started) > observationWindow ||
		(!inside && ((tick.Price > s.vah) != obs.above || !obs.reentered.IsZero()))) {
		*obs = boundaryObservation{}
	}
	if obs.id == "" {
		if inside || !wasInside {
			return empty, false
		}
		above := tick.Price > s.vah
		boundary := "val"
		if above {
			boundary = "vah"
		}
		*obs = boundaryObservation{
			id: signalID(symbol, s.sessionStart, boundary, tick), started: tick.Time,
			above: above, extreme: tick.Price,
		}
		return s.shadowSignal(symbol, tick, gamma, "watch"), true
	}

	if inside && obs.reentered.IsZero() {
		obs.reentered = tick.Time
		obs.directionalTrades, obs.withBreak, obs.against = 0, 0, 0
	}
	buys := !tick.BuyerIsMaker
	if buys == obs.above {
		obs.withBreak += notional
	} else {
		obs.against += notional
	}

	outcome := ""
	if inside {
		if buys != obs.above {
			obs.directionalTrades++
		}
		if tick.Time.Sub(obs.reentered) >= confirmationTime &&
			obs.directionalTrades >= confirmationTrades && obs.against > obs.withBreak {
			outcome = "reentry"
		}
	} else {
		extends := (obs.above && tick.Price > obs.extreme) || (!obs.above && tick.Price < obs.extreme)
		if extends {
			obs.extreme = tick.Price
		}
		if buys == obs.above {
			obs.directionalTrades++
		}
		if extends && buys == obs.above && tick.Time.Sub(obs.started) >= confirmationTime &&
			obs.directionalTrades >= confirmationTrades && obs.withBreak > obs.against {
			outcome = "continuation"
		}
	}
	if outcome == "" {
		return empty, false
	}
	signal := s.shadowSignal(symbol, tick, gamma, outcome)
	*obs = boundaryObservation{}
	return signal, true
}

func (s *state) shadowSignal(symbol string, tick domain.PriceTick, gamma domain.AlertGamma, outcome string) domain.TradeSignal {
	obs := s.observation
	boundary, boundaryPrice := "val", s.val
	if obs.above {
		boundary, boundaryPrice = "vah", s.vah
	}
	side := "short"
	if obs.above != (outcome == "reentry") {
		side = "long"
	}
	return domain.TradeSignal{
		ID: signalID(symbol, s.sessionStart, boundary, tick), AlertID: "value-area:" + obs.id,
		Symbol: symbol, Kind: domain.SignalValueArea, Side: side,
		CreatedAt: tick.Time.UTC(), ReferencePrice: tick.Price, Boundary: boundary,
		BoundaryPrice: boundaryPrice, VAL: s.val, VAH: s.vah,
		GammaValue: gamma.Gamma, GammaState: gamma.State,
		ValueAreaShadow: outcome, ValueAreaObservationID: obs.id,
	}
}

func adaptiveNegativeGamma(at time.Time, gamma domain.AlertGamma) bool {
	return validGamma(at, gamma) && gamma.Gamma != nil && *gamma.Gamma < 0
}

func validTick(tick domain.PriceTick) bool {
	return strings.TrimSpace(tick.Symbol) != "" && tick.Price > 0 && !math.IsNaN(tick.Price) && !math.IsInf(tick.Price, 0) && !tick.Time.IsZero()
}

func validProfile(profile domain.VolumeProfile) bool {
	return strings.EqualFold(strings.TrimSpace(profile.State), "ok") && profile.VAL != nil && profile.VAH != nil &&
		*profile.VAL > 0 && *profile.VAH >= *profile.VAL && !math.IsNaN(*profile.VAL) && !math.IsNaN(*profile.VAH) &&
		!math.IsInf(*profile.VAL, 0) && !math.IsInf(*profile.VAH, 0) && !profile.SessionStart.IsZero()
}

func validGamma(at time.Time, gamma domain.AlertGamma) bool {
	if gamma.Gamma == nil || math.IsNaN(*gamma.Gamma) || math.IsInf(*gamma.Gamma, 0) {
		return false
	}
	state := strings.ToLower(strings.TrimSpace(gamma.State))
	if state != "ok" && state != "partial" {
		return false
	}
	if gamma.UpdatedAt != nil {
		updated := gamma.UpdatedAt.UTC()
		if updated.After(at.UTC().Add(2*time.Minute)) || at.UTC().Sub(updated) > domain.OptionGammaStaleAfter {
			return false
		}
	}
	return *gamma.Gamma != 0
}

func sameProfile(previous state, profile domain.VolumeProfile) bool {
	return previous.sessionStart.Equal(profile.SessionStart.UTC()) && previous.val == *profile.VAL && previous.vah == *profile.VAH
}

func normalizeSymbol(symbol string) string { return strings.ToUpper(strings.TrimSpace(symbol)) }

func signalID(symbol string, session time.Time, boundary string, tick domain.PriceTick) string {
	key := fmt.Sprintf("value-area|%s|%d|%s|%d", symbol, session.UTC().UnixMilli(), boundary, tick.TradeID)
	if tick.TradeID == 0 {
		key = fmt.Sprintf("value-area|%s|%d|%s|%d", symbol, session.UTC().UnixMilli(), boundary, tick.Time.UTC().UnixNano())
	}
	sum := sha256.Sum256([]byte(key))
	return "va-" + hex.EncodeToString(sum[:])
}
