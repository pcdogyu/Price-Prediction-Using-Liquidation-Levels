package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	storage "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
	trading "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

const quantGlassStrategy = "quantglass"

// ExecuteQuantGlass receives a claimed ten-minute slot from the in-process
// scheduler. It submits at most one market order and never reverses in-place.
func (s *Server) ExecuteQuantGlass(ctx context.Context, settings config.QuantGlassConfig, imbalance, referencePrice float64, slot time.Time) (string, string) {
	decision := s.ExecuteQuantGlassWithSnapshot(ctx, settings, imbalance, referencePrice, slot)
	return decision.Status, decision.Reason
}

func (s *Server) executeQuantGlass(ctx context.Context, settings config.QuantGlassConfig, imbalance, referencePrice float64, slot time.Time, decision *QuantGlassDecision) (string, string) {
	if s.ConfigStore == nil || s.Orders == nil {
		return "failed", "strategy storage unavailable"
	}
	cfg := s.ConfigStore.Get()
	initialTarget := cfg.Trading
	if !initialTarget.QuantGlass.Equal(settings) || (!settings.OpenEnabled && !settings.CloseEnabled) {
		return "skipped", "strategy configuration changed"
	}
	if !config.ValidQuantGlassSymbol(settings.Symbol) || !settings.ValidAddDeviations() {
		return "skipped", "invalid QuantGlass symbol or add deviation"
	}
	env := trading.NormalizeTradeEnv(initialTarget.TargetTradeEnv)
	decision.Environment = env
	if env != trading.TradeEnvDemo && env != trading.TradeEnvLive || trading.NormalizeExchange(initialTarget.TargetExchange) != trading.ExchangeBinance || strings.TrimSpace(initialTarget.TargetAPIID) == "" {
		return "skipped", "Binance trading account is not selected"
	}
	cfg = configForTradeEnv(cfg, env)
	if !cfg.BinanceLiveTradingAllowedByEnvironment() {
		return "skipped", "Binance live trading is disabled"
	}
	client, apiID, err := s.binanceClientForCredentials(cfg, initialTarget.TargetAPIID)
	if err != nil {
		return "failed", "Binance trading account is unavailable"
	}
	releaseAdmission := acquireOrderAdmissionLock(strings.Join([]string{s.TenantID, trading.ExchangeBinance, env, apiID}, "|"))
	defer releaseAdmission()
	if ctx.Err() != nil {
		return "skipped", "QuantGlass slot expired before evaluation"
	}
	symbol := settings.Symbol
	info, price, hedge, err := client.QuantGlassMarketState(ctx, symbol)
	if err != nil {
		return "failed", "could not read exchange filters, mark price or position mode"
	}
	decision.MarkPrice, decision.MarkReadAt, decision.Hedge = &price, s.now(), hedge

	pending, err := client.OpenOrders(ctx, symbol)
	if err != nil {
		return "failed", "could not read open Binance orders"
	}
	for _, order := range pending {
		if !order.ReduceOnly && (order.Type == "MARKET" || order.Type == "LIMIT") {
			return "skipped", "same-symbol order pending"
		}
	}
	positions, err := client.Positions(ctx, symbol)
	if err != nil {
		return "failed", "could not read current Binance position"
	}
	decision.Positions = []QuantGlassPosition{}
	for _, position := range positions {
		if position.Symbol == symbol {
			decision.Positions = append(decision.Positions, QuantGlassPosition{Side: position.PositionSide,
				Amount: position.PositionAmt, EntryPrice: position.EntryPrice, UpdatedMS: position.UpdateTime})
		}
	}
	// Prefer an eligible add to the sole existing position. Never open a
	// second hedge leg. The original signal is retained for fallback closes.
	heldSide, entryPrice, dual, err := quantGlassHeldSide(symbol, hedge, positions)
	if err != nil {
		return "failed", err.Error()
	}
	decision.EvaluatedAt = s.now()
	if settings.OpenEnabled {
		decision.GammaChecked = true
		s.readQuantGlassGamma(ctx, decision)
	}
	gamma := decision.Gamma
	gammaSign := decision.GammaSign
	// Only range entries accumulate consecutive signals. A valid trend
	// breakout with the required liquidation qualifies in its own slot.
	requiredEntrySignals := 0
	switch gammaSign {
	case 1:
		requiredEntrySignals = settings.EffectiveEntryConfirmationCount()
	case -1:
		requiredEntrySignals = 1
	}
	decision.RequiredEntry = requiredEntrySignals
	if settings.OpenEnabled && s.Logger != nil {
		s.Logger.Info("QuantGlass entry regime", "symbol", symbol, "slot", slot.UTC(), "gamma_sign", gammaSign, "gamma_state", gamma.State, "mark_price", price, "required_entry_signals", requiredEntrySignals)
	}
	strength := math.Abs(imbalance)
	var entryStatus, entryReason string
	var submissionStarted, positionChanged, recheckBeforeSubmission bool
	recheckPosition := func() bool {
		current, readErr := client.Positions(ctx, symbol)
		return readErr == nil && quantGlassSamePositionSnapshot(symbol, positions, current)
	}
	execute := func(plan binance.QuantGlassOrder, direction string) (string, string) {
		decision.Plan, decision.Side, decision.Quantity = "open", plan.PositionSide, plan.Request.Quantity
		if plan.Closing {
			decision.Plan = "close"
		} else if plan.Adding {
			decision.Plan = "add"
		} else if requiredEntrySignals == 1 {
			decision.EntryCount = 1
		}
		// A range signal can count toward a subsequent first entry even
		// when it first closes an opposing position.
		trackEntryConfirmation := !plan.Adding && settings.OpenEnabled && requiredEntrySignals > 1
		var entryConfirmation storage.PyramidState
		if trackEntryConfirmation {
			entrySide := "long"
			if direction == "down" {
				entrySide = "short"
			}
			stateKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: fmt.Sprintf("quantglass-entry-confirm-%s-%d", entrySide, settings.EntryConfirmationRevision)}
			state, found, readErr := s.Orders.GetPyramidState(stateKey)
			if readErr != nil {
				return "failed", "could not read QuantGlass entry confirmation"
			}
			previous := quantGlassConfirmation{}
			if found {
				previous = quantGlassConfirmation{Count: state.Level, LastSlot: state.UpdatedAt}
			}
			next := advanceQuantGlassConfirmation(previous, slot, true, "consecutive")
			decision.EntryCount = next.Count
			entryConfirmation = storage.PyramidState{TargetExchange: stateKey.TargetExchange, TradeEnv: stateKey.TradeEnv, APIID: stateKey.APIID, Coinpair: stateKey.Coinpair, PositionSide: stateKey.PositionSide, Level: next.Count, UpdatedAt: next.LastSlot}
			if err := s.Orders.UpsertPyramidState(entryConfirmation); err != nil {
				return "failed", "could not save QuantGlass entry confirmation"
			}
		}
		action, effect := trading.ActionLong, trading.PositionEffectOpen
		if direction == "down" {
			action = trading.ActionShort
		}
		if plan.Closing {
			if !settings.CloseEnabled {
				return "skipped", "reverse close is disabled"
			}
			// Filter before recording any confirmation. A skipped slot breaks
			// a consecutive run while preserving previous cumulative votes.
			if !settings.ValidCloseFilters() || strength < float64(settings.EffectiveCloseImbalancePercent())/100 {
				return "skipped", fmt.Sprintf("QuantGlass reverse imbalance %.2f%% below %d%%", strength*100, settings.EffectiveCloseImbalancePercent())
			}
			var positionVersion int64
			if settings.EffectiveConfirmationCount() > 1 || settings.CloseDelayMinutes > 0 {
				for _, position := range positions {
					amount, parseErr := strconv.ParseFloat(position.PositionAmt, 64)
					if parseErr != nil {
						return "failed", "invalid position amount"
					}
					side := strings.ToLower(position.PositionSide)
					if side == "both" {
						if amount > 0 {
							side = "long"
						} else if amount < 0 {
							side = "short"
						}
					}
					if position.Symbol == symbol && side == plan.PositionSide && amount != 0 {
						positionVersion = position.UpdateTime
						break
					}
				}
				if positionVersion <= 0 {
					return "skipped", "QuantGlass position identity unavailable"
				}
				// Use the signal slot, not request completion time. A slow exchange
				// response must not make a signal from the waiting period eligible.
				if settings.CloseDelayMinutes > 0 {
					eligibleAt := time.UnixMilli(positionVersion).Add(time.Duration(settings.CloseDelayMinutes) * time.Minute)
					if slot.Before(eligibleAt) {
						return "skipped", "QuantGlass reverse confirmation deferred until " + eligibleAt.UTC().Format(time.RFC3339)
					}
				}
			}
			if settings.EffectiveConfirmationCount() > 1 {
				stateKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: fmt.Sprintf("quantglass-confirm-%s-%d-%d", plan.PositionSide, settings.ConfirmationRevision, positionVersion)}
				state, found, err := s.Orders.GetPyramidState(stateKey)
				if err != nil {
					return "failed", "could not read QuantGlass confirmation"
				}
				previous := quantGlassConfirmation{}
				if found {
					previous = quantGlassConfirmation{Count: state.Level, LastSlot: state.UpdatedAt}
				}
				next := advanceQuantGlassConfirmation(previous, slot, true, settings.EffectiveConfirmationMode())
				decision.CloseCount = next.Count
				state = storage.PyramidState{TargetExchange: stateKey.TargetExchange, TradeEnv: stateKey.TradeEnv, APIID: stateKey.APIID, Coinpair: stateKey.Coinpair, PositionSide: stateKey.PositionSide, Level: next.Count, UpdatedAt: next.LastSlot}
				if err := s.Orders.UpsertPyramidState(state); err != nil {
					return "failed", "could not save QuantGlass confirmation"
				}
				if next.Count < settings.EffectiveConfirmationCount() {
					return "skipped", fmt.Sprintf("QuantGlass reverse confirmation %d/%d", next.Count, settings.EffectiveConfirmationCount())
				}
			}
			if s.QuantGlassPOCProvider != nil {
				poc, available, pocErr := s.QuantGlassPOCProvider(ctx, symbol)
				if pocErr == nil && available && poc > 0 && !math.IsNaN(poc) && !math.IsInf(poc, 0) {
					if plan.PositionSide == "long" && price <= poc || plan.PositionSide == "short" && price >= poc {
						return "skipped", "QuantGlass close blocked by Binance volume POC"
					}
				} else if s.Logger != nil {
					s.Logger.Warn("QuantGlass POC unavailable; preserving reverse close", "symbol", symbol, "error", pocErr)
				}
			} else if s.Logger != nil {
				s.Logger.Warn("QuantGlass POC provider unavailable; preserving reverse close", "symbol", symbol)
			}
			effect = trading.PositionEffectClose
		} else if !settings.OpenEnabled {
			return "skipped", "opening is disabled"
		}
		signal := trading.Signal{
			Action: action, Coinpair: symbol, Ticker: symbol, Exchange: trading.ExchangeBinance,
			TenantID: s.TenantID, APIID: apiID, TargetExchange: trading.ExchangeBinance, TradeEnv: env,
			Price: trading.NewFlexibleFloat(price), Amount: trading.NewFlexibleFloat(plan.NotionalUSD),
			MarketStrategy: quantGlassStrategy, Condition: "QuantGlass", PositionEffect: effect,
			PositionSide: plan.PositionSide, SentAt: slot.UTC().Format(time.RFC3339),
		}
		if !plan.Closing {
			if minutes := settings.EffectiveCloseCooldownMinutes(); minutes > 0 {
				stateKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: "quantglass-last-flat"}
				state, found, err := s.Orders.GetPyramidState(stateKey)
				if err != nil {
					return "failed", "could not read QuantGlass close cooldown"
				}
				closed, err := quantGlassCheckCloseCooldown(ctx, client, symbol, hedge, positions, s.now(), minutes)
				if err != nil {
					return "skipped", err.Error()
				}
				if !closed.IsZero() && (!found || closed.After(state.UpdatedAt)) {
					state = storage.PyramidState{TargetExchange: stateKey.TargetExchange, TradeEnv: stateKey.TradeEnv, APIID: stateKey.APIID, Coinpair: stateKey.Coinpair, PositionSide: stateKey.PositionSide, UpdatedAt: closed}
					if err := s.Orders.UpsertPyramidState(state); err != nil {
						return "failed", "could not save QuantGlass close cooldown"
					}
					found = true
				}
				if found && s.now().Before(state.UpdatedAt.Add(time.Duration(minutes)*time.Minute)) {
					return "skipped", fmt.Sprintf("QuantGlass post-close cooldown active until %s", state.UpdatedAt.Add(time.Duration(minutes)*time.Minute).Format(time.RFC3339))
				}
			}
			if trackEntryConfirmation && entryConfirmation.Level < requiredEntrySignals {
				return "skipped", fmt.Sprintf("QuantGlass entry confirmation %d/%d", entryConfirmation.Level, requiredEntrySignals)
			}
			if gammaSign > 0 {
				if status, reason := s.checkQuantGlassLiquidation(ctx, symbol, plan.PositionSide); reason != "" {
					return status, reason
				}
			}
			localOpenings, err := s.activeLocalEntrySymbols(signal, apiID, s.now())
			if err != nil {
				return "failed", "could not read locally pending orders"
			}
			if _, pending := localOpenings[symbol]; pending {
				return "skipped", "same-symbol opening order awaiting exchange visibility"
			}
			if _, allowed := coinpairWhitelistMatch(cfg, signal); !allowed {
				return "skipped", "symbol is outside the order allowlist"
			}
			if _, ignored := ignoredEntrySignal(cfg, signal); ignored {
				return "skipped", "symbol is excluded by the order settings"
			}
			if _, blocked, err := s.activeCoinpairCooldown(signal, s.now()); err != nil || blocked {
				return "skipped", "entry cooldown blocks this order"
			}
			if cfg.Trading.MaxOpenCoinpairs > 0 {
				admissionCfg := cfg
				admissionCfg.Trading.PyramidOrder.Enabled = false
				admissionCfg.Trading.OrderAmountMode = trading.OrderAmountModeFixedUSDT
				admission, err := s.prepareEntryAdmission(ctx, signal, admissionCfg, true)
				if err != nil {
					return "failed", "could not verify the maximum open pairs"
				}
				if admission.IgnoredCode != "" {
					return "skipped", admission.IgnoredMessage
				}
			}
		}
		// Use a strategy-specific side key so the general pyramid strategy has
		// independent state. Reserve additions before submission: a timeout can
		// otherwise allow more than five orders when the exchange did accept one.
		var addState storage.PyramidState
		if !plan.Closing {
			stateKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: "quantglass-" + plan.PositionSide}
			state, found, err := s.Orders.GetPyramidState(stateKey)
			if err != nil {
				return "failed", "could not read QuantGlass addition count"
			}
			if plan.Adding && ((found && state.Level >= settings.EffectiveMaxEntries()-1) || (!found && settings.EffectiveMaxEntries() <= 1)) {
				return "skipped", "QuantGlass maximum configured entries reached"
			}
			intervalKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: "quantglass-entry-interval"}
			last, hasLast, err := s.Orders.GetPyramidState(intervalKey)
			if err != nil {
				return "failed", "could not read QuantGlass entry interval"
			}
			if !hasLast && settings.EntryIntervalMinutes > 0 {
				for _, side := range []string{"long", "short"} {
					legacyKey := storage.PyramidStateKey{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: "quantglass-" + side}
					legacy, exists, readErr := s.Orders.GetPyramidState(legacyKey)
					if readErr != nil {
						return "failed", "could not read QuantGlass prior entry"
					}
					if exists && (!hasLast || legacy.UpdatedAt.After(last.UpdatedAt)) {
						last, hasLast = legacy, true
					}
				}
			}
			if hasLast && settings.EntryIntervalMinutes > 0 && s.now().Before(last.UpdatedAt.Add(time.Duration(settings.EntryIntervalMinutes)*time.Minute)) {
				return "skipped", "QuantGlass entry interval has not elapsed"
			}
			addState = storage.PyramidState{TargetExchange: stateKey.TargetExchange, TradeEnv: stateKey.TradeEnv, APIID: stateKey.APIID, Coinpair: stateKey.Coinpair, PositionSide: stateKey.PositionSide, UpdatedAt: s.now()}
			if plan.Adding {
				addState.Level = state.Level + 1
			}
		}
		if recheckBeforeSubmission && !recheckPosition() {
			positionChanged = true
			return "skipped", "QuantGlass position changed or unavailable before submission"
		}
		latest := s.ConfigStore.Get().Trading
		if !latest.QuantGlass.Equal(settings) || latest.TargetExchange != initialTarget.TargetExchange || latest.TargetTradeEnv != initialTarget.TargetTradeEnv || latest.TargetAPIID != initialTarget.TargetAPIID || !configForTradeEnv(s.ConfigStore.Get(), env).BinanceLiveTradingAllowedByEnvironment() || ctx.Err() != nil {
			return "skipped", "strategy or account changed before submission"
		}
		submissionStarted = true
		key := quantGlassStrategy + "|" + slot.UTC().Format(time.RFC3339)
		record, duplicate, err := s.Orders.RecordAccepted(signal, key, s.now())
		if err != nil {
			return "failed", "order audit record could not be saved"
		}
		if duplicate {
			return "skipped", "slot already has an order"
		}
		if !plan.Closing && settings.Leverage > 0 {
			if err := client.SetLeverage(ctx, symbol, settings.Leverage); err != nil {
				_ = s.Orders.MarkFailed(record.SignalID, errors.New("could not set QuantGlass Binance leverage"), s.now())
				return "failed", "could not set QuantGlass Binance leverage"
			}
		}
		if !plan.Closing {
			if trackEntryConfirmation {
				entryConfirmation.Level = 0
				if err := s.Orders.UpsertPyramidState(entryConfirmation); err != nil {
					_ = s.Orders.MarkFailed(record.SignalID, errors.New("could not reset QuantGlass entry confirmation"), s.now())
					return "failed", "could not reset QuantGlass entry confirmation"
				}
			}
			if err := s.Orders.UpsertPyramidState(addState); err != nil {
				_ = s.Orders.MarkFailed(record.SignalID, errors.New("could not persist QuantGlass addition count"), s.now())
				return "failed", "could not persist QuantGlass addition count"
			}
			intervalState := storage.PyramidState{TargetExchange: trading.ExchangeBinance, TradeEnv: env, APIID: apiID, Coinpair: symbol, PositionSide: "quantglass-entry-interval", UpdatedAt: s.now()}
			if err := s.Orders.UpsertPyramidState(intervalState); err != nil {
				_ = s.Orders.MarkFailed(record.SignalID, errors.New("could not persist QuantGlass interval"), s.now())
				return "failed", "could not persist QuantGlass interval"
			}
		}
		orderHash := sha256.Sum256([]byte(s.TenantID + "|" + key))
		plan.Request.NewClientOrderID = fmt.Sprintf("qg-%x", orderHash[:14])
		result := trading.OrderResult{
			SignalID: record.SignalID, APIID: apiID, TargetExchange: trading.ExchangeBinance, InstID: symbol,
			ClOrdID: plan.Request.NewClientOrderID, OrdType: "market", Px: trading.NormalizeFloat(price),
			PositionEffect: effect, PositionSide: plan.PositionSide,
		}
		ack, err := client.PlaceOrder(ctx, plan.Request)
		if err != nil || ack.OrderID <= 0 {
			// A timeout can occur after Binance accepts an order. Keep the client ID
			// for reconciliation and leave the slot consumed without resubmitting.
			message := errors.New("Binance did not confirm QuantGlass submission; check the exchange using the client order ID")
			if updateErr := s.Orders.MarkFailedCodeWithResult(record.SignalID, "quantglass_submission_unconfirmed", result, message, s.now()); updateErr != nil {
				return "failed", "submission unconfirmed and order audit update failed"
			}
			return "failed", message.Error()
		}
		decision.Submitted = true
		result.OrdID = strconv.FormatInt(ack.OrderID, 10)
		if err := s.Orders.MarkSubmitted(record.SignalID, result, s.now()); err != nil {
			return "partial", "Binance accepted the order but the audit update failed"
		}
		return "submitted", fmt.Sprintf("%s %s %s; Binance order %s", effect, plan.PositionSide, plan.Request.Quantity, result.OrdID)
	}
	// Adds and negative-Gamma first entries are independent of CoinGlass.
	// With a position, a blocked add still allows the original close path.
	if settings.OpenEnabled && !dual && (heldSide != "" || gammaSign <= 0) {
		entrySide := heldSide
		switch {
		case gammaSign == 0:
			entryStatus, entryReason = "skipped", "QuantGlass entry paused: Gamma is zero or unavailable"
		case heldSide != "" && !quantGlassAddPriceMatched(settings, heldSide, price, entryPrice):
			entryStatus, entryReason = "skipped", "QuantGlass add price deviation not reached or entry price unavailable"
		case gammaSign < 0:
			// Profile and liquidation lookups may outlive this position
			// snapshot, even when we fall back to a CoinGlass close.
			recheckBeforeSubmission = true
			entrySide, entryStatus, entryReason = s.quantGlassTrendEntry(ctx, symbol, heldSide, price)
		}
		if entryReason == "" {
			plan, planErr := binance.PlanQuantGlassOrder(info, price, settings.NotionalUSD, hedge, entrySide == "long", positions)
			if planErr != nil {
				entryStatus, entryReason = "skipped", planErr.Error()
			} else if plan.Closing || plan.Adding != (heldSide != "") || plan.PositionSide != entrySide {
				return "failed", "QuantGlass position changed during entry planning"
			} else {
				direction := "up"
				if entrySide == "short" {
					direction = "down"
				}
				recheckBeforeSubmission = true
				entryStatus, entryReason = execute(plan, direction)
			}
		}
		// Never fall back to a CoinGlass entry when flat, or place a second
		// order after starting submission, even on rejection or timeout.
		if heldSide == "" || submissionStarted || positionChanged {
			return entryStatus, entryReason
		}
	}
	if !(strength >= 0.15 && strength <= 1) {
		if entryReason != "" {
			return entryStatus, entryReason
		}
		return "skipped", "no supported directional signal"
	}
	if !(referencePrice > 0) || math.IsInf(referencePrice, 0) {
		if entryReason != "" {
			return entryStatus, entryReason
		}
		return "skipped", "CoinGlass reference price is unavailable"
	}
	const maximumMarkPriceDrift = 0.0025
	if math.Abs(price-referencePrice) > referencePrice*maximumMarkPriceDrift {
		if entryReason != "" {
			return entryStatus, entryReason
		}
		return "skipped", "Binance mark price moved more than 0.25% from the CoinGlass snapshot"
	}
	direction := "up"
	if imbalance < 0 {
		direction = "down"
	}
	plan, err := binance.PlanQuantGlassOrder(info, price, settings.NotionalUSD, hedge, imbalance > 0, positions)
	if err != nil {
		return "skipped", err.Error()
	}
	// A CoinGlass same-side signal must not bypass independent add rules.
	if plan.Adding {
		if entryReason != "" {
			return entryStatus, entryReason
		}
		return "skipped", "QuantGlass independent add is not allowed"
	}
	if dual && !plan.Closing {
		return "skipped", "QuantGlass additions prohibited with both sides held"
	}
	return execute(plan, direction)
}

func (s *Server) quantGlassTrendEntry(ctx context.Context, symbol, heldSide string, price float64) (side, status, reason string) {
	if s.QuantGlassValueAreaProvider == nil {
		return "", "skipped", "QuantGlass trend entry requires current Binance VAL/VAH"
	}
	val, vah, available, err := s.QuantGlassValueAreaProvider(ctx, symbol)
	if err != nil {
		return "", "failed", "could not read QuantGlass Binance VAL/VAH"
	}
	if !available || !(val > 0 && val < vah && vah <= math.MaxFloat64) {
		return "", "skipped", "QuantGlass trend entry requires current Binance VAL/VAH"
	}
	var liquidatedSide string
	switch {
	case price < val:
		side, liquidatedSide = "short", "long"
	case price > vah:
		side, liquidatedSide = "long", "short"
	default:
		return "", "skipped", "QuantGlass trend entry requires mark price below VAL or above VAH"
	}
	if heldSide != "" && heldSide != side {
		return "", "skipped", "QuantGlass trend direction opposes held position"
	}
	status, reason = s.checkQuantGlassLiquidation(ctx, symbol, liquidatedSide)
	return side, status, reason
}

func (s *Server) checkQuantGlassLiquidation(ctx context.Context, symbol, liquidatedSide string) (status, reason string) {
	if s.QuantGlassLiquidationProvider == nil {
		return "failed", "QuantGlass liquidation data unavailable"
	}
	matched, err := s.QuantGlassLiquidationProvider(ctx, symbol, liquidatedSide, s.now())
	if err != nil {
		return "failed", "could not read QuantGlass liquidation data"
	}
	if !matched {
		return "skipped", fmt.Sprintf("QuantGlass requires %s liquidation: single >=200000 USDT in 10 minutes or total >500000 USDT in 30 minutes", liquidatedSide)
	}
	return "", ""
}

// Returns the sole held side and its exchange entry price (not break-even).
// Invalid quantities/modes fail closed; invalid entry prices block additions
// without preventing the existing reverse-close logic.
func quantGlassHeldSide(symbol string, hedge bool, positions []binance.Position) (side string, entry float64, dual bool, err error) {
	seen := map[string]bool{}
	for _, position := range positions {
		if position.Symbol != symbol {
			continue
		}
		qty, parseErr := strconv.ParseFloat(position.PositionAmt, 64)
		if parseErr != nil || math.IsNaN(qty) || math.IsInf(qty, 0) {
			return "", 0, false, errors.New("invalid Binance position quantity")
		}
		if qty == 0 {
			continue
		}
		current := strings.ToLower(position.PositionSide)
		if hedge && current != "long" && current != "short" || !hedge && current != "both" {
			return "", 0, false, errors.New("Binance position mode changed during evaluation")
		}
		if current == "both" {
			current = "long"
			if qty < 0 {
				current = "short"
			}
		}
		if current == "long" && qty < 0 || current == "short" && qty > 0 || seen[current] {
			return "", 0, false, errors.New("inconsistent Binance position snapshot")
		}
		seen[current] = true
		if side != "" && side != current {
			dual = true
		}
		side = current
		entry, _ = strconv.ParseFloat(position.EntryPrice, 64)
	}
	return side, entry, dual, nil
}

func quantGlassAddPriceMatched(settings config.QuantGlassConfig, side string, price, entry float64) bool {
	if !(entry > 0) || math.IsInf(entry, 0) || !(price > 0) || math.IsInf(price, 0) {
		return false
	}
	// A tiny relative tolerance handles exactly-on-threshold floating values.
	tolerance := entry * 1e-12
	switch side {
	case "long":
		return price <= entry*(1-settings.EffectiveLongAddDeviationPct()/100)+tolerance
	case "short":
		return price >= entry*(1+settings.EffectiveShortAddDeviationPct()/100)-tolerance
	}
	return false
}

// Compare the trading-relevant fields only; mark price and unrealized PnL
// naturally change while the position itself remains unchanged.
func quantGlassSamePositionSnapshot(symbol string, before, after []binance.Position) bool {
	key := func(rows []binance.Position) map[string]binance.Position {
		out := map[string]binance.Position{}
		for _, row := range rows {
			if row.Symbol == symbol {
				out[strings.ToUpper(row.PositionSide)] = row
			}
		}
		return out
	}
	a, b := key(before), key(after)
	if len(a) != len(b) {
		return false
	}
	for side, previous := range a {
		current, ok := b[side]
		if !ok || previous.PositionAmt != current.PositionAmt || previous.EntryPrice != current.EntryPrice || previous.UpdateTime != current.UpdateTime {
			return false
		}
	}
	return true
}
