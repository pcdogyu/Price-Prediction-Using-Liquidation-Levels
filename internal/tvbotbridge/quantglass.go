package tvbotbridge

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/coinglass"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/engine"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	tvbotserver "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotserver"
	tvbottrading "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

func (b *Bridge) QuantGlassActive(ctx context.Context) bool {
	if b.Tenants == nil {
		return false
	}
	accounts, err := b.Tenants.readOnlyTenantConfigs(ctx)
	if err != nil {
		return false
	}
	for _, account := range accounts {
		settings := account.Config.Trading.QuantGlass
		if settings.OpenEnabled || settings.CloseEnabled {
			return true
		}
	}
	return false
}

func (b *Bridge) QuantGlassSettings(username string, in *tvbotconfig.QuantGlassConfig) (tvbotconfig.QuantGlassConfig, error) {
	if b.Tenants == nil || username == "" {
		return tvbotconfig.QuantGlassConfig{}, errors.New("登录账号不可用")
	}
	if in == nil {
		cfg, err := b.Tenants.readOnlyConfigForUser(username)
		out := cfg.Trading.QuantGlass
		if out.Symbol == "" {
			out.Symbol = "ETHUSDT"
		}
		return out, err
	}
	input := *in
	input.Symbol = strings.ToUpper(strings.TrimSpace(input.Symbol))
	if !tvbotconfig.ValidQuantGlassSymbol(input.Symbol) {
		return input, errors.New("请选择 BTCUSDT、ETHUSDT 或 SOLUSDT")
	}
	if input.NotionalUSD < 0 || math.IsNaN(input.NotionalUSD) || math.IsInf(input.NotionalUSD, 0) {
		return input, errors.New("单笔名义金额必须是非负数")
	}
	if !input.ValidAddDeviations() {
		return input, errors.New("加仓价格偏离必须为 0.01% 至 99%")
	}
	if input.ConfirmationMode != "" && input.ConfirmationMode != "consecutive" && input.ConfirmationMode != "cumulative" {
		return input, errors.New("请选择连续计数或累计计数")
	}
	if !input.ValidCloseFilters() {
		return input, errors.New("平仓强度差须为 15% 至 99%，等待时间须为 0 至 10080 分钟")
	}
	if input.ConfirmationCount < 0 || input.ConfirmationCount > 144 || input.EntryConfirmationCount < 0 || input.EntryConfirmationCount > 144 || input.EntryIntervalMinutes < 0 || input.EntryIntervalMinutes > 10080 || input.MaxEntries < 0 || input.MaxEntries > 100 || input.Leverage < 0 || input.Leverage > 125 || input.EffectiveCloseCooldownMinutes() < 0 || input.EffectiveCloseCooldownMinutes() > 10080 {
		return input, errors.New("确认次数、下单间隔或下单次数超出范围")
	}
	scope, err := b.Tenants.ForUserScope(username)
	if err != nil {
		return input, err
	}
	if scope.ConfigStore == nil {
		return input, errors.New("交易设置不可用")
	}
	cfg, err := scope.ConfigStore.UpdateSettings(func(cfg *tvbotconfig.Config) error {
		old := cfg.Trading.QuantGlass
		// Older clients and the basic alert form omit both fields. The
		// order settings form sends an explicit 15 even when resetting.
		if input.MinCloseImbalancePercent == 0 && input.CloseDelayMinutes == 0 {
			input.MinCloseImbalancePercent = old.MinCloseImbalancePercent
			input.CloseDelayMinutes = old.CloseDelayMinutes
		}
		if input.LongAddDeviationPct == 0 {
			input.LongAddDeviationPct = old.LongAddDeviationPct
		}
		if input.ShortAddDeviationPct == 0 {
			input.ShortAddDeviationPct = old.ShortAddDeviationPct
		}
		if input.EntryConfirmationCount == 0 {
			input.EntryConfirmationCount = old.EntryConfirmationCount
		}
		if input.ConfirmationMode == "" && input.ConfirmationCount == 0 {
			input.ConfirmationMode = old.ConfirmationMode
			input.ConfirmationCount = old.ConfirmationCount
			input.EntryIntervalMinutes = old.EntryIntervalMinutes
			input.MaxEntries = old.MaxEntries
			input.Leverage = old.Leverage
			input.CloseCooldownMinutes = old.CloseCooldownMinutes
		}
		input.ConfirmationRevision = old.ConfirmationRevision
		input.EntryConfirmationRevision = old.EntryConfirmationRevision
		if (old.EffectiveEntryConfirmationCount() > 1 || input.EffectiveEntryConfirmationCount() > 1) && (old.EffectiveEntryConfirmationCount() != input.EffectiveEntryConfirmationCount() || old.Symbol != input.Symbol || old.OpenEnabled != input.OpenEnabled) {
			input.EntryConfirmationRevision = time.Now().UnixNano()
		}
		closeRulesChanged := old.EffectiveConfirmationMode() != input.EffectiveConfirmationMode() ||
			old.EffectiveConfirmationCount() != input.EffectiveConfirmationCount() ||
			old.EffectiveCloseImbalancePercent() != input.EffectiveCloseImbalancePercent() ||
			old.CloseDelayMinutes != input.CloseDelayMinutes ||
			old.CloseEnabled != input.CloseEnabled || old.Symbol != input.Symbol
		if (old.EffectiveConfirmationCount() > 1 || input.EffectiveConfirmationCount() > 1) && closeRulesChanged {
			input.ConfirmationRevision = time.Now().UnixNano()
		}
		if input.OpenEnabled || input.CloseEnabled {
			env := tvbottrading.NormalizeTradeEnv(cfg.Trading.TargetTradeEnv)
			if tvbottrading.NormalizeExchange(cfg.Trading.TargetExchange) != tvbottrading.ExchangeBinance || strings.TrimSpace(cfg.Trading.TargetAPIID) == "" || (env != tvbottrading.TradeEnvDemo && env != tvbottrading.TradeEnvLive) {
				return errors.New("请先在 API Key 页面选择 Binance USDⓈ-M 交易账号")
			}
			executionCfg := *cfg
			executionCfg.Trading.Env = env
			if !executionCfg.BinanceLiveTradingAllowedByEnvironment() {
				return errors.New("当前下单设置未允许 Binance 实盘交易")
			}
		}
		cfg.Trading.QuantGlass = input
		return nil
	})
	return cfg.Trading.QuantGlass, err
}

func (b *Bridge) RunQuantGlassSlot(ctx context.Context, slot time.Time, result coinglass.Result) {
	if b.Tenants == nil || b.Handler == nil {
		return
	}
	maps := result.FreshBinanceMaps()
	if result.CapturedAt.Before(slot) || !result.CapturedAt.Before(slot.Add(2*time.Minute)) {
		maps = nil
	}
	accounts, err := b.Tenants.readOnlyTenantConfigs(ctx)
	if err != nil {
		b.logDailyPositionClose("QuantGlass could not read tenant settings", "error", err)
		return
	}
	for _, account := range accounts {
		settings := account.Config.Trading.QuantGlass
		m := maps[settings.Symbol]
		if !settings.OpenEnabled && (m.QuantGlass == nil || !settings.CloseEnabled) {
			continue
		}
		scope, err := b.Tenants.ForUserScope(account.Username)
		if err != nil || scope.Orders == nil || scope.ConfigStore == nil {
			b.logDailyPositionClose("QuantGlass tenant unavailable", "error", err)
			continue
		}
		if !scope.ConfigStore.Get().Trading.QuantGlass.Equal(settings) {
			continue
		}
		now := b.schedulerNow()
		if !now.Before(slot.Add(2 * time.Minute)) {
			return
		}
		const key = "quantglass"
		stamp := slot.UTC().Format(time.RFC3339)
		// Claim by tenant and slot, independent of subsequent account or pair changes.
		claimed, err := scope.Orders.ClaimScheduledRun(ctx, key, stamp, now)
		if err != nil {
			b.logDailyPositionClose("QuantGlass slot claim failed", "slot", stamp, "error", err)
		}
		if !claimed || err != nil {
			continue
		}
		direction := ""
		imbalance := 0.0
		if m.QuantGlass != nil {
			direction, imbalance = m.QuantGlass.Direction, m.QuantGlass.Imbalance
		}
		scoped := b.Handler.WithUserScope(scope)
		runCtx, cancel := context.WithDeadline(ctx, slot.Add(2*time.Minute))
		signal := imbalance
		if direction != "up" && direction != "down" {
			signal = 0
		}
		decision := scoped.ExecuteQuantGlassWithSnapshot(runCtx, settings, signal, m.MarkPrice, slot)
		cancel()
		status, message := decision.Status, decision.Reason
		finished := b.schedulerNow()
		record := quantGlassSlotSnapshot{QuantGlassDecision: decision, StartedAt: now, FinishedAt: finished,
			CoinGlass: m.QuantGlass, CapturedAt: result.CapturedAt}
		payload, saveErr := json.Marshal(record)
		writeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if saveErr == nil {
			saveErr = scope.Orders.FinishQuantGlassRun(writeCtx, slot, settings.Symbol, status, message, finished, payload)
		}
		stop()
		if saveErr != nil {
			// Preserve the original run diagnostic without ever re-evaluating
			// or resubmitting a claimed trade when snapshot storage fails.
			b.logDailyPositionClose("QuantGlass decision snapshot could not be saved", "slot", stamp, "symbol", settings.Symbol, "error", saveErr)
			fallbackCtx, cancelFallback := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := scope.Orders.FinishScheduledRun(fallbackCtx, key, stamp, status, message, finished)
			cancelFallback()
			if err != nil {
				b.logDailyPositionClose("QuantGlass slot outcome could not be saved", "slot", stamp, "error", err)
			}
		}
		b.logDailyPositionClose("QuantGlass slot processed", "slot", stamp, "symbol", settings.Symbol, "status", status, "result", message,
			"reference_price", m.MarkPrice, "coinglass_direction", direction, "imbalance", imbalance)
	}
}

type quantGlassSlotSnapshot struct {
	tvbotserver.QuantGlassDecision
	StartedAt  time.Time             `json:"started_at"`
	FinishedAt time.Time             `json:"finished_at"`
	CapturedAt time.Time             `json:"coinglass_captured_at,omitzero"`
	CoinGlass  *engine.CoinGlassBias `json:"coinglass"`
}
