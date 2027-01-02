package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/alert"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/notify"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/valuearea"
)

// alertRuntime owns the alert engine, the top volume watch list, persisted
// notification settings, and the Telegram and order-signal workers.
type alertRuntime struct {
	service                                     *Service
	engine                                      *alert.Engine
	valueArea                                   *valuearea.Engine
	store                                       *store.Store
	sourceStore                                 *store.Store
	tenantID                                    string
	log                                         *slog.Logger
	cfg                                         alert.Config
	sender                                      *notify.Telegram
	notifier                                    *notify.Dispatcher
	webhook                                     *notify.Dispatcher
	webhookSender                               *notify.Webhook
	webhookURL, webhookTokenNonce, webhookToken string
	webhookConfig                               config.Config
	valueAreaWindow                             valuearea.TradingWindow
	blockOpen0800To0900                         bool
	blockOpen1600To1700                         bool
	blockOpen2130To2230                         bool

	mu                  sync.RWMutex
	settings            domain.NotificationSettings
	telegramBTC         *alert.Engine
	envToken            string
	envChat             string
	watch               []domain.WatchSymbol
	watchAt             time.Time
	watchErr            string
	watchScope          string
	watchExceptionCount int

	// replayTimeline is the last explicit signal-recalculation result. It is
	// deliberately kept separate from the persisted audit history so the page
	// can show rows produced by the current parameters without rewriting rows
	// that were generated under older parameters.
	replayTimeline []replayedTimelineRow
	replayTo       time.Time
	replayReady    bool

	backtestMu  sync.Mutex
	backtestJob *alertBacktestJob
}

// alertNotifyCooldown suppresses repeated messages for the same symbol and signal
// kind so a burst cannot flood the chat.
const alertNotifyCooldown = 5 * time.Minute

func (s *Service) newAlertRuntime() *alertRuntime {
	cfg := alert.Config{
		Window:                 s.cfg.AlertWindow,
		Quiet:                  s.cfg.AlertQuiet,
		Confirm:                s.cfg.AlertConfirm,
		Refresh:                s.cfg.AlertRefresh,
		BTCUSD:                 s.cfg.AlertThresholdBTCUSD,
		ETHUSD:                 s.cfg.AlertThresholdETHUSD,
		OtherUSD:               s.cfg.AlertThresholdOtherUSD,
		FollowUpMinimumUSD:     s.cfg.AlertFollowUpMinimumUSD,
		OppositeMinimumUSD:     s.cfg.AlertOppositeMinimumUSD,
		TopSymbols:             s.cfg.AlertTopSymbols,
		VWAPPeriodMinutes:      s.cfg.AlertVWAPPeriodMinutes,
		VWAPZScore:             s.cfg.AlertVWAPZScore,
		VWAPRangeMinutes:       s.cfg.AlertVWAPRangeHours * 60,
		VWAPMinDrawdown:        s.cfg.AlertVWAPMinDrawdownPct / 100,
		VWAPDonchianFraction:   s.cfg.AlertVWAPDonchianPct / 100,
		VWAPFilterEnabled:      true,
		DonchianFilterEnabled:  true,
		ValueAreaFilterEnabled: true,
		FilterSettingsSet:      true,
		PeakDecayWindow:        s.cfg.AlertPeakDecayWindow,
		PeakDecayRatio:         s.cfg.AlertPeakDecayRatio,
		AbsorptionWickRatio:    s.cfg.AlertAbsorptionWickRatio,
		DeepQuotaUSD:           s.cfg.AlertDeepQuotaUSD,
		DeepQuotaMultiplier:    s.cfg.AlertDeepQuotaMultiplier,
		MinProfitSpread:        s.cfg.AlertMinProfitSpread,
		GridStep0Price:         s.cfg.AlertGridStep0Price,
		GridStep0Pct:           s.cfg.AlertGridStep0Pct,
		GridStepMultiplier:     s.cfg.AlertGridStepMultiplier,
		GridThresholdSlope:     s.cfg.AlertGridThresholdSlope,
	}
	rtm := &alertRuntime{
		service: s,
		engine:  alert.New(cfg), valueArea: valuearea.New(), store: s.store, log: s.log, cfg: cfg,
		valueAreaWindow:     valuearea.DefaultTradingWindow(),
		blockOpen0800To0900: true, blockOpen1600To1700: true, blockOpen2130To2230: true,
		sender:   notify.NewTelegram(s.cfg.TelegramAPIBase),
		envToken: s.cfg.TelegramBotToken, envChat: s.cfg.TelegramChatID,
		webhookURL: s.cfg.SteadyWebhookURL, webhookTokenNonce: s.cfg.SteadyWebhookTokenNonce,
		webhookToken:  s.cfg.SteadyWebhookToken,
		webhookConfig: s.cfg,
	}
	rtm.settings = rtm.defaultSettings()
	rtm.notifier = notify.NewDispatcher(rtm.sender, rtm.notifierSettings, 128, alertNotifyCooldown, s.log)
	rtm.webhookSender = notify.NewWebhook()
	rtm.webhook = notify.NewWebhookDispatcher(rtm.webhookSender, rtm.webhookSettings, 128, alertNotifyCooldown, s.log)
	return rtm
}

func (rtm *alertRuntime) webhookSettings() (string, string, bool) {
	ok := strings.TrimSpace(rtm.webhookURL) != "" && strings.TrimSpace(rtm.webhookTokenNonce) != "" && strings.TrimSpace(rtm.webhookToken) != ""
	return rtm.webhookURL, "", ok
}

// defaultSettings builds the starting settings from the environment. A stored row
// replaces them at startup.
func (r *alertRuntime) defaultSettings() domain.NotificationSettings {
	return domain.NotificationSettings{
		TelegramEnabled:      r.envToken != "" && r.envChat != "",
		TelegramToken:        r.envToken,
		TelegramChatID:       r.envChat,
		NotifyAlerts:         true,
		NotifyAggressive:     true,
		NotifySteady:         true,
		NotifyValueArea:      true,
		OrderAlerts:          true,
		OrderAggressive:      true,
		OrderSteady:          true,
		OrderValueArea:       true,
		OrderAlertsClose:     true,
		OrderAggressiveClose: true,
		OrderSteadyClose:     true,
		OrderValueAreaClose:  true,
	}
}

// restoreSettings loads the stored notification settings over the environment
// defaults, so a restart keeps what the alert page saved. A missing row simply keeps
// the environment defaults.
func (rtm *alertRuntime) restoreSettings(ctx context.Context) {
	stored, found, err := rtm.store.AlertSettings(ctx)
	if err != nil {
		rtm.log.Warn("load alert settings failed", "error", err)
		return
	}
	if !found {
		return
	}
	rtm.mu.Lock()
	stored.TelegramToken = strings.TrimSpace(stored.TelegramToken)
	rtm.settings = stored
	rtm.syncTelegramBTCLocked()
	rtm.mu.Unlock()
}

const (
	minAlertWindowMinutes = 1
	maxAlertWindowMinutes = 60
	minAlertThresholdUSD  = 1
	maxAlertThresholdUSD  = 1_000_000_000
	minVWAPRangeHours     = 12
	maxVWAPRangeHours     = 24
	minVWAPMinDrawdownPct = 0.1
	maxVWAPMinDrawdownPct = 20
	minVWAPDonchianPct    = 1
	maxVWAPDonchianPct    = 49
)

func validateAlertStrategySettings(in domain.AlertStrategySettings) error {
	if in.WindowMinutes < minAlertWindowMinutes || in.WindowMinutes > maxAlertWindowMinutes {
		return fmt.Errorf("周期需在 %d 到 %d 分钟之间", minAlertWindowMinutes, maxAlertWindowMinutes)
	}
	for name, value := range map[string]float64{"BTCUSDT": in.BTCUSD, "ETHUSDT": in.ETHUSD, "其他币对": in.OtherUSD} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < minAlertThresholdUSD || value > maxAlertThresholdUSD {
			return fmt.Errorf("%s 阈值需在 %g 到 %g 美元之间", name, float64(minAlertThresholdUSD), float64(maxAlertThresholdUSD))
		}
	}
	if in.VWAPRangeHours < minVWAPRangeHours || in.VWAPRangeHours > maxVWAPRangeHours {
		return fmt.Errorf("VWAP Donchian 窗口需在 %d 到 %d 小时之间", minVWAPRangeHours, maxVWAPRangeHours)
	}
	if math.IsNaN(in.VWAPMinDrawdownPct) || math.IsInf(in.VWAPMinDrawdownPct, 0) || in.VWAPMinDrawdownPct < minVWAPMinDrawdownPct || in.VWAPMinDrawdownPct > maxVWAPMinDrawdownPct {
		return fmt.Errorf("VWAP 最小回撤需在 %.1f%% 到 %.1f%% 之间", minVWAPMinDrawdownPct, float64(maxVWAPMinDrawdownPct))
	}
	if math.IsNaN(in.VWAPDonchianPct) || math.IsInf(in.VWAPDonchianPct, 0) || in.VWAPDonchianPct < minVWAPDonchianPct || in.VWAPDonchianPct > maxVWAPDonchianPct {
		return fmt.Errorf("VWAP Donchian 分位需在 %d%% 到 %d%% 之间", minVWAPDonchianPct, maxVWAPDonchianPct)
	}
	if !(valuearea.TradingWindow{StartMinute: in.ValueAreaStartMinute, EndMinute: in.ValueAreaEndMinute}).Valid() {
		return errors.New("交易所刷单时间需为有效的北京时间区间，开始不能等于结束，结束可用 24:00")
	}
	return nil
}

func fillStrategyVWAPDefaults(in, current domain.AlertStrategySettings) domain.AlertStrategySettings {
	if in.VWAPRangeHours == 0 {
		in.VWAPRangeHours = current.VWAPRangeHours
	}
	if in.VWAPMinDrawdownPct == 0 {
		in.VWAPMinDrawdownPct = current.VWAPMinDrawdownPct
	}
	if in.VWAPDonchianPct == 0 {
		in.VWAPDonchianPct = current.VWAPDonchianPct
	}
	if in.ValueAreaStartMinute == 0 && in.ValueAreaEndMinute == 0 {
		in.ValueAreaStartMinute = current.ValueAreaStartMinute
		in.ValueAreaEndMinute = current.ValueAreaEndMinute
	}
	return in
}

func strategySettingsFromConfig(cfg alert.Config) domain.AlertStrategySettings {
	return domain.AlertStrategySettings{
		WindowMinutes:          int(cfg.Window / time.Minute),
		BTCUSD:                 cfg.BTCUSD,
		ETHUSD:                 cfg.ETHUSD,
		OtherUSD:               cfg.OtherUSD,
		VWAPRangeHours:         cfg.VWAPRangeMinutes / 60,
		VWAPMinDrawdownPct:     cfg.VWAPMinDrawdown * 100,
		VWAPDonchianPct:        cfg.VWAPDonchianFraction * 100,
		VWAPFilterEnabled:      cfg.VWAPFilterEnabled,
		DonchianFilterEnabled:  cfg.DonchianFilterEnabled,
		ValueAreaFilterEnabled: cfg.ValueAreaFilterEnabled,
	}
}

// restoreStrategySettings applies the page-persisted strategy values before the
// watch list and liquidation history are replayed on startup.
func (rtm *alertRuntime) restoreStrategySettings(ctx context.Context) {
	stored, found, err := rtm.store.AlertStrategySettings(ctx)
	if err != nil {
		rtm.log.Warn("load alert strategy settings failed", "error", err)
		return
	}
	if !found {
		return
	}
	if err := validateAlertStrategySettings(stored); err != nil {
		stored = fillStrategyVWAPDefaults(stored, rtm.snapshotStrategySettings())
		if err = validateAlertStrategySettings(stored); err != nil {
			rtm.log.Warn("ignore invalid alert strategy settings", "error", err)
			return
		}
	}
	rtm.applyStrategySettings(stored)
}

func (rtm *alertRuntime) snapshotStrategySettings() domain.AlertStrategySettings {
	settings := strategySettingsFromConfig(rtm.engine.Config())
	rtm.mu.RLock()
	window := rtm.valueAreaWindow
	settings.BlockOpen0800To0900 = rtm.blockOpen0800To0900
	settings.BlockOpen1600To1700 = rtm.blockOpen1600To1700
	settings.BlockOpen2130To2230 = rtm.blockOpen2130To2230
	rtm.mu.RUnlock()
	settings.ValueAreaStartMinute = window.StartMinute
	settings.ValueAreaEndMinute = window.EndMinute
	return settings
}

func (rtm *alertRuntime) valueAreaWindowSnapshot() valuearea.TradingWindow {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	return rtm.valueAreaWindow
}

func valueAreaWindowClock(minute int) string {
	if minute == 24*60 {
		return "24:00"
	}
	return fmt.Sprintf("%02d:%02d", minute/60, minute%60)
}

func valueAreaWindowNotificationMessage(window valuearea.TradingWindow) string {
	return fmt.Sprintf("交易所刷单仅在北京时间 %s–%s 自动通知", valueAreaWindowClock(window.StartMinute), valueAreaWindowClock(window.EndMinute))
}

func (rtm *alertRuntime) setValueAreaWindow(window valuearea.TradingWindow) {
	rtm.mu.Lock()
	rtm.valueAreaWindow = window
	rtm.mu.Unlock()
}

func (rtm *alertRuntime) applyStrategySettings(in domain.AlertStrategySettings) {
	cfg := rtm.engine.Config()
	cfg.Window = time.Duration(in.WindowMinutes) * time.Minute
	cfg.BTCUSD, cfg.ETHUSD, cfg.OtherUSD = in.BTCUSD, in.ETHUSD, in.OtherUSD
	cfg.VWAPRangeMinutes = in.VWAPRangeHours * 60
	cfg.VWAPMinDrawdown = in.VWAPMinDrawdownPct / 100
	cfg.VWAPDonchianFraction = in.VWAPDonchianPct / 100
	cfg.VWAPFilterEnabled = in.VWAPFilterEnabled
	cfg.DonchianFilterEnabled = in.DonchianFilterEnabled
	cfg.ValueAreaFilterEnabled = in.ValueAreaFilterEnabled
	cfg.FilterSettingsSet = true
	rtm.engine.UpdateConfig(cfg)
	rtm.mu.Lock()
	if rtm.telegramBTC != nil {
		rtm.telegramBTC.UpdateConfig(cfg)
	}
	rtm.blockOpen0800To0900 = in.BlockOpen0800To0900
	rtm.blockOpen1600To1700 = in.BlockOpen1600To1700
	rtm.blockOpen2130To2230 = in.BlockOpen2130To2230
	rtm.mu.Unlock()
	rtm.setValueAreaWindow(valuearea.TradingWindow{StartMinute: in.ValueAreaStartMinute, EndMinute: in.ValueAreaEndMinute})
}

// updateStrategySettings persists validated values and applies them to the live
// engine without dropping the current watch list or open cycles.
func (rtm *alertRuntime) updateStrategySettings(ctx context.Context, in domain.AlertStrategySettings) (domain.AlertStrategySettings, error) {
	in = fillStrategyVWAPDefaults(in, rtm.snapshotStrategySettings())
	if err := validateAlertStrategySettings(in); err != nil {
		return domain.AlertStrategySettings{}, err
	}
	in.UpdatedAt = time.Now().UTC()
	if err := rtm.store.SaveAlertStrategySettings(ctx, in); err != nil {
		return domain.AlertStrategySettings{}, err
	}
	rtm.applyStrategySettings(in)
	return rtm.snapshotStrategySettings(), nil
}

// notifierSettings is the closure the Telegram worker uses, so a settings change
// applies to the next message without restarting the worker.
func (r *alertRuntime) notifierSettings() (string, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.settings.TelegramEnabled {
		return "", "", false
	}
	token, chatID := r.effectiveCredentials()
	return token, chatID, token != "" && chatID != ""
}

// effectiveCredentials resolves the stored values with the environment as fallback.
// Callers must hold r.mu.
func (r *alertRuntime) effectiveCredentials() (token, chatID string) {
	token, chatID = r.envToken, r.envChat
	if stored := strings.TrimSpace(r.settings.TelegramToken); stored != "" {
		token = stored
	}
	if stored := strings.TrimSpace(r.settings.TelegramChatID); stored != "" {
		chatID = stored
	}
	return token, chatID
}

// startAlerts restores persisted state, replays recent liquidations so open cycles
// survive a restart, and starts the refresh, tick and notification loops.
func (s *Service) startAlerts(ctx context.Context) {
	rtm := s.alerts
	rtm.restoreSettings(ctx)
	rtm.restoreStrategySettings(ctx)
	if rows := s.candidateWatchRows(); len(rows) > 0 {
		s.applyDefaultAlertWatch(rows, time.Time{}, "")
	} else if rows, err := rtm.store.WatchSymbols(ctx); err != nil {
		rtm.log.Warn("load alert watch list failed", "error", err)
	} else if len(rows) > 0 {
		s.applyDefaultAlertWatch(rows, time.Time{}, "")
	}
	rtm.seedFromHistory(ctx)
	go rtm.notifier.Start(ctx)
	go rtm.webhook.Start(ctx)
	go rtm.tickLoop(ctx)
	go rtm.valueAreaLoop(ctx)
	s.log.Info("liquidation alert engine started", "watch_symbols", rtm.engine.WatchCount(), "window", rtm.cfg.Window, "quiet", rtm.cfg.Quiet, "confirm", rtm.cfg.Confirm)
}

type valueAreaProfileCache struct {
	profile domain.VolumeProfile
	next    time.Time
}

// valueAreaLoop evaluates the same volume-profile sessions used by the bubble
// page. Adaptive confirmation uses every aggregate trade in each live batch.
func (rtm *alertRuntime) valueAreaLoop(ctx context.Context) {
	if rtm.service == nil {
		return
	}
	batches, cancel := rtm.service.subscribeValueAreaTrades()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case batch, ok := <-batches:
			if !ok {
				return
			}
			mode := rtm.valueAreaStrategyMode()
			for symbol, trades := range batch {
				if len(trades) > 0 && rtm.shouldMonitorValueAreaSymbol(symbol) {
					rtm.processValueAreaTrades(ctx, symbol, trades, mode)
				}
			}
		}
	}
}

func (rtm *alertRuntime) processValueAreaTrades(ctx context.Context, symbol string, trades []domain.AggregateTrade, mode valuearea.StrategyMode) {
	fetchCtx, cancelFetch := context.WithTimeout(ctx, 5*time.Second)
	profile, err := rtm.service.currentVolumeProfile(fetchCtx, symbol)
	cancelFetch()
	if err != nil {
		rtm.log.Warn("value-area volume profile read failed", "symbol", symbol, "error", err)
		profile = domain.VolumeProfile{Symbol: symbol, State: "unavailable"}
	}
	gamma := rtm.service.CurrentGamma(ctx, symbol)
	if mode != valuearea.StrategyModeAdaptive {
		trades = trades[len(trades)-1:]
	}
	window := rtm.valueAreaWindowSnapshot()
	for _, trade := range trades {
		tick := domain.PriceTick{
			TradeID: trade.ID, Symbol: trade.Symbol, Time: trade.Time.UTC(), Price: trade.Price,
			Quantity: trade.Quantity, BuyerIsMaker: trade.BuyerIsMaker,
		}
		if tick.Time.Before(profile.SessionStart) || !tick.Time.Before(profile.SessionEnd) ||
			(mode == valuearea.StrategyModeAdaptive && !window.Contains(tick.Time)) {
			rtm.valueArea.Reset(symbol)
			continue
		}
		signal, ok := rtm.valueArea.ProcessWithMode(tick, profile, gamma, mode)
		if !ok {
			continue
		}
		if mode == valuearea.StrategyModeAdaptive && signal.ValueAreaShadow == "" {
			signal.ValueAreaShadow = "mean_reversion"
			signal.OpenAllowed, signal.CloseAllowed = false, false
		}
		rtm.persistValueAreaSignal(ctx, rtm.applyValueAreaGammaPolicy(signal), true)
	}
}

func (rtm *alertRuntime) valueAreaStrategyMode() valuearea.StrategyMode {
	if rtm != nil && rtm.service != nil && rtm.service.gammaPolicyForTenant(rtm.tenantID) == "adaptive" {
		return valuearea.StrategyModeAdaptive
	}
	return valuearea.StrategyModeLegacy
}

// applyValueAreaGammaPolicy keeps the legacy VAL/VAH Gamma policy compatible.
// Adaptive mode makes its opening direction inside the value-area engine, so
// this function only needs to restore the old passthrough behavior.
func (rtm *alertRuntime) applyValueAreaGammaPolicy(signal domain.TradeSignal) domain.TradeSignal {
	if signal.Kind != domain.SignalValueArea || signal.PositionEffect != "close" || signal.GammaValue == nil || *signal.GammaValue >= 0 {
		return signal
	}
	policy := "ignore"
	if rtm != nil && rtm.service != nil {
		policy = rtm.service.gammaPolicyForTenant(rtm.tenantID)
	}
	if policy == "passthrough" {
		signal.PositionEffect = "open"
		signal.GammaIgnored = false
		signal.OpenAllowed = true
	}
	return signal
}

func (rtm *alertRuntime) valueAreaPrecloseSignal(signal domain.TradeSignal) domain.TradeSignal {
	return signal
}

func (rtm *alertRuntime) valueAreaBacktestSignal(signal domain.TradeSignal) domain.TradeSignal {
	return rtm.applyValueAreaGammaPolicy(signal)
}

func (rtm *alertRuntime) persistValueAreaSignal(ctx context.Context, signal domain.TradeSignal, allowNotify bool) {
	if rtm.tenantID != "" {
		signal.TenantID = rtm.tenantID
	}
	if signal.ValueAreaShadow != "" {
		signal.NotifyStatus = "shadow"
	}
	created, err := rtm.store.SaveTradeSignal(ctx, signal)
	if err != nil {
		rtm.log.Error("store value-area signal failed", "symbol", signal.Symbol, "error", err)
		return
	}
	if !created || signal.ValueAreaShadow != "" {
		return
	}
	status, message := rtm.submitSignal(signal, allowNotify)
	rtm.submitSignalWebhook(signal, allowNotify)
	if err = rtm.store.MarkTradeSignalNotified(ctx, signal.ID, status, message); err != nil && ctx.Err() == nil {
		rtm.log.Warn("record value-area notification status failed", "id", signal.ID, "error", err)
	}
}

// tickLoop advances the quiet and confirmation deadlines. One second granularity
// keeps a signal close to its deadline without depending on new events.
func (rtm *alertRuntime) tickLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UTC()
			storeCtx := context.WithoutCancel(ctx)
			rtm.tickEngine(storeCtx, rtm.engine, now)
			if extra := rtm.extraBTC(); extra != nil {
				rtm.tickEngine(storeCtx, extra, now)
			}
		}
	}
}

func (rtm *alertRuntime) tickEngine(ctx context.Context, eng *alert.Engine, now time.Time) {
	if rtm.service != nil {
		cfg := eng.Config()
		for _, symbol := range eng.RadarSymbols() {
			market := rtm.service.liquidationMarketContext(ctx, domain.LiquidationEvent{Symbol: symbol, EventTime: now}, cfg)
			eng.UpdateMarketContext(symbol, market)
		}
	}
	rtm.persistFrom(ctx, eng, eng.Tick(now), true)
}

// Keep supplemental BTC cycles separate so they can never issue order or
// preclose webhooks, even if a watch-list refresh overlaps a running tick.
// Caller holds rtm.mu.
func (rtm *alertRuntime) syncTelegramBTCLocked() {
	cfg := rtm.settings
	active := cfg.TelegramEnabled && cfg.NotifyExtraBTC && (cfg.NotifyAlerts || cfg.NotifyAggressive || cfg.NotifySteady)
	for _, row := range rtm.watch {
		if strings.EqualFold(row.Symbol, alertGammaBTCAnchor) {
			active = false
			break
		}
	}
	if !active {
		rtm.telegramBTC = nil
		return
	}
	if rtm.telegramBTC == nil {
		rtm.telegramBTC = alert.New(rtm.engine.Config())
		rtm.telegramBTC.Watch([]alert.WatchEntry{{Symbol: alertGammaBTCAnchor}})
	}
}

func (rtm *alertRuntime) extraBTC() *alert.Engine {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	return rtm.telegramBTC
}

// applyWatch installs a watch list in the engine and in the runtime snapshot. An
// error keeps the previous list running, which is what a Binance outage should do.
func (rtm *alertRuntime) applyWatch(entries []alert.WatchEntry, rows []domain.WatchSymbol, at time.Time, failure string) {
	rtm.engine.Watch(entries)
	rtm.mu.Lock()
	rtm.watch = append([]domain.WatchSymbol(nil), rows...)
	rtm.syncTelegramBTCLocked()
	if !at.IsZero() {
		rtm.watchAt = at
	}
	rtm.watchErr = failure
	rtm.mu.Unlock()
	if rtm.service != nil && rtm.service.alerts == rtm {
		rtm.service.syncTenantAlertWatches(rows, at, failure)
	}
}

// seedFromHistory replays stored liquidations so an alert cycle that was still
// waiting for its quiet period keeps working across a restart. Restored rows are
// persisted but never notified again.
func (rtm *alertRuntime) seedFromHistory(ctx context.Context) {
	cfg := rtm.engine.Config()
	since := time.Now().UTC().Add(-(cfg.Window + cfg.Quiet))
	events, err := rtm.store.RecentLiquidationEvents(ctx, since, 60000)
	if err != nil {
		rtm.log.Warn("alert warm-up read failed", "error", err)
		return
	}
	if len(events) == 0 {
		return
	}
	rtm.seedAlerts(context.WithoutCancel(ctx), events)
}

func (rtm *alertRuntime) seedAlerts(ctx context.Context, events []domain.LiquidationEvent) {
	if extra := rtm.extraBTC(); extra != nil {
		rtm.persistFrom(ctx, extra, extra.Seed(events), false)
	}
	res := rtm.engine.Seed(events)
	rtm.persist(ctx, res, false)
	if len(res.Alerts) > 0 || len(res.Signals) > 0 {
		rtm.log.Info("alert engine warm start restored", "events", len(events), "alerts", len(res.Alerts), "signals", len(res.Signals))
	}
}

// rowsToEntries converts a persisted watch list into engine entries.
func rowsToEntries(rows []domain.WatchSymbol) []alert.WatchEntry {
	out := make([]alert.WatchEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, alert.WatchEntry{Symbol: row.Symbol, Rank: row.Rank, QuoteVolumeUSD: row.QuoteVolumeUSD})
	}
	return out
}

// observe feeds one recorded liquidation into the engine and handles the result.
func (rtm *alertRuntime) observe(ctx context.Context, event domain.LiquidationEvent) {
	eng := rtm.engine
	if strings.EqualFold(strings.TrimSpace(event.Symbol), alertGammaBTCAnchor) {
		if extra := rtm.extraBTC(); extra != nil {
			eng = extra
		}
	}
	var market alert.MarketContext
	if rtm.service != nil {
		market = rtm.service.liquidationMarketContext(ctx, event, eng.Config())
	}
	// Keep cycles armed while the tick loop retries missing market data.
	rtm.persistFrom(ctx, eng, eng.ObserveWithContext(event, market), true)
}

// persist stores the rows an engine call produced and hands the enabled categories
// to the Telegram worker. Rows restored during the restart warm-up are stored
// without notifying, because their moment already passed.
func (rtm *alertRuntime) persist(ctx context.Context, res alert.Result, allowNotify bool) {
	rtm.persistFrom(ctx, rtm.engine, res, allowNotify)
}

func (rtm *alertRuntime) persistFrom(ctx context.Context, eng *alert.Engine, res alert.Result, allowNotify bool) {
	if eng != rtm.engine && eng != rtm.extraBTC() {
		return
	}
	for _, item := range res.Alerts {
		if allowNotify {
			// Capture the live decision once when the alert is produced. The store
			// preserves it across later cycle updates and history never consults
			// the current Gamma snapshot again.
			item.GammaIgnored = rtm.gammaIgnored(ctx, item.Symbol)
		}
		created, err := rtm.store.SaveLiquidationAlert(ctx, item)
		if err != nil {
			rtm.log.Error("store liquidation alert failed", "symbol", item.Symbol, "error", err)
			continue
		}
		if created && eng == rtm.engine {
			rtm.submitAlertWebhook(item, allowNotify)
		}
		if created {
			status, message := rtm.submitAlertNotification(item, allowNotify)
			if err = rtm.store.MarkLiquidationAlertNotified(ctx, item.ID, status, message); err != nil && ctx.Err() == nil {
				rtm.log.Warn("record alert notification status failed", "id", item.ID, "error", err)
			}
		}
	}
	for _, item := range res.Signals {
		if rtm.tenantID != "" {
			item.TenantID = rtm.tenantID
		}
		if allowNotify {
			item.GammaIgnored = rtm.gammaIgnored(ctx, item.Symbol)
		}
		created, err := rtm.store.SaveTradeSignal(ctx, item)
		if err != nil {
			rtm.log.Error("store trade signal failed", "symbol", item.Symbol, "error", err)
			continue
		}
		if !created {
			// A replay after a restart reproduced a signal that is already stored.
			continue
		}
		status, message := rtm.submitSignal(item, allowNotify)
		if eng == rtm.engine {
			rtm.submitSignalWebhook(item, allowNotify)
		}
		if err = rtm.store.MarkTradeSignalNotified(ctx, item.ID, status, message); err != nil && ctx.Err() == nil {
			rtm.log.Warn("record signal notification status failed", "id", item.ID, "error", err)
		}
	}
}

func (rtm *alertRuntime) submitAlertNotification(item domain.LiquidationAlert, allowNotify bool) (string, string) {
	if !allowNotify {
		return "restored", "重启回放，不重复通知"
	}
	if !rtm.categoryEnabled("alert") {
		return "muted", "Telegram 通知未启用或预警类别已关闭"
	}
	task := rtm.alertChartTask(item.Symbol, item.Side, item.TriggeredAt, item.ReferencePrice)
	task.Key = "alert|" + item.Symbol + "|" + item.Side
	task.Text = alertMessage(item)
	if !rtm.notifier.Submit(task) {
		return "suppressed", "已抑制：冷却期内、未配置或队列已满"
	}
	return "queued", ""
}

func (rtm *alertRuntime) submitSignalWebhook(signal domain.TradeSignal, allowNotify bool) {
	if !allowNotify || (signal.Kind != domain.SignalAggressive && signal.Kind != domain.SignalSteady && signal.Kind != domain.SignalValueArea) {
		return
	}
	if signal.Kind == domain.SignalValueArea && !rtm.valueAreaWindowSnapshot().Contains(signal.CreatedAt) {
		return
	}
	if signal.Kind == domain.SignalValueArea && (signal.ValueAreaShadow != "" || rtm.valueAreaStrategyMode() == valuearea.StrategyModeAdaptive) {
		return
	}
	if signal.Kind == domain.SignalValueArea && signal.PositionEffect == "close" {
		if !rtm.orderCloseEnabled(signal.Kind) {
			return
		}
		if !rtm.webhook.Submit(rtm.webhookTask(signal, "signal-webhook|value_area|close|"+signal.ID, notify.PriorityClose, buildValueAreaCloseWebhookPayload)) {
			rtm.log.Warn("value-area close webhook delivery suppressed", "symbol", signal.Symbol)
		}
		return
	}
	// A radar decision that is not allowed to open must not emit any automatic
	// order webhook. In particular, do not send the preclose leg for a
	// close-only zone; the alert history remains available for manual action.
	if signal.FilterApplied && !signal.OpenAllowed {
		return
	}
	precloseSignal := rtm.valueAreaPrecloseSignal(signal)
	if rtm.automaticOpenBlockName(signal.CreatedAt) != "" {
		if (!signal.FilterApplied || signal.CloseAllowed) && !rtm.submitPrecloseWebhook(precloseSignal) {
			return
		}
		return
	}
	if (!signal.FilterApplied || signal.CloseAllowed) && !rtm.submitPrecloseWebhook(precloseSignal) {
		return
	}
	if !rtm.orderSignalEnabled(signal.Kind) {
		return
	}
	key := "signal-webhook|" + signal.Kind + "|" + signal.Symbol
	if signal.Kind == domain.SignalValueArea {
		key += "|" + signal.ID
	}
	if !rtm.webhook.Submit(rtm.webhookTask(signal, key, notify.PriorityNormal, buildSignalWebhookPayload)) {
		rtm.log.Warn("signal webhook delivery suppressed", "kind", signal.Kind, "symbol", signal.Symbol)
	}
}

// submitAlertWebhook sends the initial threshold alert as a direction switch:
// first close the opposite position, then queue the opening signal. The two
// requests share the same FIFO webhook worker so the receiver sees the preclose
// before the entry. The TVBot /tvorder entry point applies the tenant's Gamma
// policy consistently for this and every other webhook source.
func (rtm *alertRuntime) submitAlertWebhook(alertRow domain.LiquidationAlert, allowNotify bool) {
	if !allowNotify {
		return
	}
	signal := domain.TradeSignal{
		ID: alertRow.ID, AlertID: alertRow.ID, Symbol: alertRow.Symbol,
		TenantID: rtm.tenantID,
		Kind:     "alert", Side: alertRow.TradeSide, LiquidationSide: alertRow.Side,
		CreatedAt: alertRow.TriggeredAt, ReferencePrice: alertRow.ReferencePrice,
		AlertNotionalUSD: alertRow.NotionalUSD, ThresholdUSD: alertRow.ThresholdUSD,
		WindowMinutes: alertRow.WindowMinutes, FollowUps: alertRow.FollowUps,
	}
	if alertRow.FilterApplied {
		signal.FilterApplied = true
		signal.OpenAllowed = alertRow.OpenAllowed
		signal.CloseAllowed = alertRow.CloseAllowed
		signal.FilterReason = alertRow.FilterReason
		signal.MinProfitSpread = alertRow.MinProfitSpread
		if !alertRow.CloseAllowed && !alertRow.OpenAllowed {
			return
		}
	}
	// A radar decision that is not allowed to open must not emit any automatic
	// order webhook. In particular, do not send the preclose leg for a
	// close-only zone; the alert history remains available for manual action.
	if signal.FilterApplied && !signal.OpenAllowed {
		return
	}
	if rtm.automaticOpenBlockName(signal.CreatedAt) != "" {
		if (!signal.FilterApplied || signal.CloseAllowed) && !rtm.submitPrecloseWebhook(signal) {
			return
		}
		return
	}
	if (!signal.FilterApplied || signal.CloseAllowed) && !rtm.submitPrecloseWebhook(signal) {
		return
	}
	if !rtm.orderSignalEnabled(signal.Kind) {
		return
	}
	if !rtm.webhook.Submit(rtm.webhookTask(signal, "signal-webhook|alert|"+signal.Symbol, notify.PriorityNormal, buildAlertWebhookPayload)) {
		rtm.log.Warn("alert webhook delivery suppressed", "kind", signal.Kind, "symbol", signal.Symbol)
	}
}

// submitPrecloseWebhook sends a close-only request before an allowed opening
// request. A failed or suppressed preclose prevents the subsequent open from
// being queued, so a queue/backpressure issue cannot turn into an unprotected
// direction switch. Filtered close-only decisions return before this helper is
// called by the automatic webhook paths.
func (rtm *alertRuntime) submitPrecloseWebhook(signal domain.TradeSignal) bool {
	if rtm.valueAreaStrategyMode() == valuearea.StrategyModeAdaptive {
		return true
	}
	if !rtm.orderCloseEnabled(signal.Kind) {
		return true
	}
	if _, _, ok := rtm.webhookSettings(); !ok {
		return false
	}
	if !rtm.webhook.Submit(rtm.webhookTask(signal, "position-preclose|"+signal.Kind+"|"+signal.Symbol, notify.PriorityClose, buildPrecloseWebhookPayload)) {
		rtm.log.Warn("preclose webhook delivery suppressed", "kind", signal.Kind, "symbol", signal.Symbol)
		return false
	}
	return true
}

// webhookTask defers payload construction until the worker is ready to send it.
// That keeps sent_at aligned with actual dispatch time even when a burst waits
// behind other symbols, while the serial key keeps a symbol's close/open pair
// ordered by the webhook dispatcher.
func (rtm *alertRuntime) webhookTask(signal domain.TradeSignal, key string, priority int, build func(domain.TradeSignal, config.Config) ([]byte, error)) notify.Task {
	return notify.Task{
		Key:       key,
		Priority:  priority,
		SerialKey: "webhook|" + strings.ToUpper(strings.TrimSpace(rtm.tenantID)) + "|" + strings.ToUpper(strings.TrimSpace(signal.Symbol)),
		Prepare: func(sentAt time.Time) (string, error) {
			queued := signal
			queued.CreatedAt = sentAt
			if queued.Kind == domain.SignalValueArea {
				window := rtm.valueAreaWindowSnapshot()
				start, end := window.StartMinute, window.EndMinute
				queued.WebhookValueAreaStartMinute = &start
				queued.WebhookValueAreaEndMinute = &end
			}
			cfg, err := rtm.serviceConfig()
			if err != nil {
				return "", err
			}
			payload, err := build(queued, cfg)
			if err != nil {
				return "", err
			}
			return string(payload), nil
		},
	}
}

func (rtm *alertRuntime) serviceConfig() (config.Config, error) {
	cfg := rtm.webhookConfig
	if rtm.service != nil {
		target, err := rtm.service.webhookTargetForTenant(rtm.tenantID)
		if err != nil {
			return config.Config{}, err
		}
		if target.Exchange != "" {
			cfg.SteadyWebhookTargetExchange = target.Exchange
			cfg.SteadyWebhookAPIID = target.APIID
			cfg.SteadyWebhookTradeEnv = target.TradeEnv
			if target.Token != "" {
				cfg.SteadyWebhookToken = target.Token
			}
		}
	}
	return cfg, nil
}

type manualTriggerResult struct {
	RecordType     string `json:"record_type"`
	RecordID       string `json:"record_id"`
	Symbol         string `json:"symbol"`
	Side           string `json:"side"`
	Status         string `json:"status"`
	ManualAdd      bool   `json:"manual_add,omitempty"`
	TargetExchange string `json:"target_exchange"`
	TradeEnv       string `json:"trade_env"`
	APIID          string `json:"api_id,omitempty"`
}

type manualNotifyResult struct {
	RecordType string `json:"record_type"`
	RecordID   string `json:"record_id"`
	Symbol     string `json:"symbol"`
	Side       string `json:"side"`
	Status     string `json:"status"`
}

func (rtm *alertRuntime) triggerWebhook(ctx context.Context, recordType, recordID string) (manualTriggerResult, error) {
	var signal domain.TradeSignal
	switch recordType {
	case "alert":
		row, err := rtm.store.LiquidationAlertByID(ctx, recordID)
		if err != nil {
			return manualTriggerResult{}, err
		}
		signal = domain.TradeSignal{
			ID: row.ID, AlertID: row.ID, TenantID: rtm.tenantID, Symbol: row.Symbol, Kind: "alert", Side: row.TradeSide,
			LiquidationSide: row.Side, CreatedAt: time.Now().UTC(), ReferencePrice: row.ReferencePrice,
			AlertNotionalUSD: row.NotionalUSD, ThresholdUSD: row.ThresholdUSD, WindowMinutes: row.WindowMinutes,
			FilterApplied: row.FilterApplied, OpenAllowed: row.OpenAllowed, CloseAllowed: row.CloseAllowed,
			FilterReason: row.FilterReason, MinProfitSpread: row.MinProfitSpread,
		}
	case domain.SignalAggressive, domain.SignalSteady, domain.SignalValueArea:
		row, err := rtm.store.TradeSignalByID(ctx, recordID)
		if err != nil {
			return manualTriggerResult{}, err
		}
		if row.ValueAreaShadow != "" {
			return manualTriggerResult{}, errors.New("影子信号只记录，不能触发下单")
		}
		signal = row
		signal.CreatedAt = time.Now().UTC()
	default:
		return manualTriggerResult{}, errors.New("record type must be alert, aggressive, steady or value_area")
	}
	if _, _, ok := rtm.webhookSettings(); !ok {
		return manualTriggerResult{}, errors.New("steady webhook is not configured")
	}
	// Legacy signal rows imported before tenant isolation do not contain a
	// tenant_id. The manual request must still carry the current authenticated
	// tenant so its tenant-scoped webhook token can be validated by tvbot.
	if rtm.tenantID != "" {
		signal.TenantID = rtm.tenantID
	}
	if signal.Symbol == "" || signal.ReferencePrice <= 0 {
		return manualTriggerResult{}, errors.New("record has no valid symbol or reference price")
	}
	cfg, err := rtm.serviceConfig()
	if err != nil {
		return manualTriggerResult{}, err
	}
	var payloads [][]byte
	manualAdd := false
	if signal.Kind == domain.SignalValueArea && signal.PositionEffect == "close" {
		var payload []byte
		// Manual triggers must retain the manual condition so tvbot can fall
		// back to a same-direction opening order when no opposite position
		// exists. Automatic value-area close signals keep value_area_close and
		// never open.
		payload, err = buildManualWebhookPayload(signal, cfg)
		payloads = append(payloads, payload)
	} else if signal.Kind == domain.SignalValueArea {
		manualAdd = true
		var preclose, payload []byte
		preclose, err = buildPrecloseWebhookPayload(signal, cfg)
		if err == nil {
			payload, err = buildValueAreaWebhookPayload(signal, cfg, true)
		}
		payloads = append(payloads, preclose, payload)
	} else {
		var payload []byte
		payload, err = buildManualWebhookPayload(signal, cfg)
		payloads = append(payloads, payload)
	}
	if err != nil {
		return manualTriggerResult{}, err
	}
	for _, payload := range payloads {
		if len(payload) == 0 {
			continue
		}
		if err = rtm.webhookSender.Send(ctx, rtm.webhookURL, "", string(payload)); err != nil {
			return manualTriggerResult{}, err
		}
	}
	return manualTriggerResult{
		RecordType: recordType, RecordID: recordID, Symbol: signal.Symbol, Side: signal.Side, Status: "accepted",
		ManualAdd:      manualAdd,
		TargetExchange: cfg.SteadyWebhookTargetExchange, TradeEnv: cfg.SteadyWebhookTradeEnv, APIID: cfg.SteadyWebhookAPIID,
	}, nil
}

func (rtm *alertRuntime) notifyTelegram(ctx context.Context, recordType, recordID string) (manualNotifyResult, error) {
	token, chatID, ok := rtm.notifierSettings()
	if !ok {
		return manualNotifyResult{}, errors.New("Telegram 通知未启用，或 Token / Chat ID 未配置")
	}
	return rtm.notifyTelegramUsing(ctx, recordType, recordID, token, chatID)
}

func (rtm *alertRuntime) notifyTelegramWithSettings(ctx context.Context, recordType, recordID, tenantID string) (manualNotifyResult, error) {
	settings, found, err := rtm.tenantConfigStore().AlertSettingsForTenant(ctx, tenantID)
	if err != nil {
		return manualNotifyResult{}, err
	}
	if !found {
		settings = rtm.defaultSettings()
	}
	token, chatID, ok := rtm.credentialsForSettings(settings)
	if !ok {
		return manualNotifyResult{}, errors.New("Telegram 通知未启用，或 Token / Chat ID 未配置")
	}
	return rtm.notifyTelegramUsing(ctx, recordType, recordID, token, chatID)
}

func (rtm *alertRuntime) notifyTelegramUsing(ctx context.Context, recordType, recordID, token, chatID string) (manualNotifyResult, error) {
	var symbol, side, text string
	var markerAt time.Time
	var referencePrice float64
	switch recordType {
	case "alert":
		row, err := rtm.store.LiquidationAlertByID(ctx, recordID)
		if err != nil {
			return manualNotifyResult{}, err
		}
		symbol, side, text = row.Symbol, row.TradeSide, alertMessage(row)
		markerAt, referencePrice = row.TriggeredAt, row.ReferencePrice
	case domain.SignalAggressive, domain.SignalSteady, domain.SignalValueArea:
		row, err := rtm.store.TradeSignalByID(ctx, recordID)
		if err != nil {
			return manualNotifyResult{}, err
		}
		if row.ValueAreaShadow != "" {
			return manualNotifyResult{}, errors.New("影子信号只记录")
		}
		symbol, side, text = row.Symbol, row.Side, signalMessage(row)
		markerAt, referencePrice = row.CreatedAt, row.ReferencePrice
	default:
		return manualNotifyResult{}, errors.New("record type must be alert, aggressive, steady or value_area")
	}
	if symbol == "" || text == "" {
		return manualNotifyResult{}, errors.New("record has no valid Telegram message")
	}
	send, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	// Manual quotation is an operator action that may happen long after the
	// alert. Capture the click-time chart task so its photo uses the newest
	// Binance candles, including the currently forming candle.
	photoTask := rtm.currentAlertChartTask(symbol, side, markerAt, referencePrice)
	if err := rtm.sender.Send(send, token, chatID, "📣 手动报警\n"+text); err != nil {
		return manualNotifyResult{}, err
	}
	photo, err := photoTask.Photo(send)
	if err != nil {
		return manualNotifyResult{}, fmt.Errorf("文字报警已发送，但 K 线截图生成失败: %w", err)
	}
	if err = rtm.sender.SendPhoto(send, token, chatID, photo, photoTask.PhotoName, photoTask.PhotoCaption); err != nil {
		return manualNotifyResult{}, fmt.Errorf("文字报警已发送，但 K 线截图发送失败: %w", err)
	}
	statusContext := context.WithoutCancel(ctx)
	var markErr error
	if recordType == "alert" {
		markErr = rtm.store.MarkLiquidationAlertNotified(statusContext, recordID, "sent", "")
	} else {
		markErr = rtm.store.MarkTradeSignalNotified(statusContext, recordID, "sent", "")
	}
	if markErr != nil {
		rtm.log.Warn("record manual notification status failed", "record_type", recordType, "record_id", recordID, "error", markErr)
	}
	return manualNotifyResult{RecordType: recordType, RecordID: recordID, Symbol: symbol, Side: side, Status: "accepted"}, nil
}

// categoryEnabled reports whether a notification category may be sent.
func (rtm *alertRuntime) categoryEnabled(category string) bool {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	if !rtm.settings.TelegramEnabled {
		return false
	}
	switch category {
	case "alert":
		return rtm.settings.NotifyAlerts
	case domain.SignalAggressive:
		return rtm.settings.NotifyAggressive
	case domain.SignalSteady:
		return rtm.settings.NotifySteady
	case domain.SignalValueArea:
		return rtm.settings.NotifyValueArea
	default:
		return false
	}
}

// orderSignalEnabled reports whether a live liquidation category may send an
// opening request to the trading webhook.
func (rtm *alertRuntime) orderSignalEnabled(category string) bool {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	switch category {
	case "alert":
		return rtm.settings.OrderAlerts
	case domain.SignalAggressive:
		return rtm.settings.OrderAggressive
	case domain.SignalSteady:
		return rtm.settings.OrderSteady
	case domain.SignalValueArea:
		return rtm.settings.OrderValueArea
	default:
		return false
	}
}

// orderCloseEnabled reports whether a live liquidation category may send the
// opposite-position preclose request. It is intentionally independent from the
// opening switch so a tenant can close risk without opening a new position.
func (rtm *alertRuntime) orderCloseEnabled(category string) bool {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	switch category {
	case "alert":
		return rtm.settings.OrderAlertsClose
	case domain.SignalAggressive:
		return rtm.settings.OrderAggressiveClose
	case domain.SignalSteady:
		return rtm.settings.OrderSteadyClose
	case domain.SignalValueArea:
		return rtm.settings.OrderValueAreaClose
	default:
		return false
	}
}

// submitSignal queues a signal message and reports the decision the page shows.
// The worker coalesces bursts per symbol and kind, so a suppressed submission is a
// normal outcome rather than a failure.
func (rtm *alertRuntime) submitSignal(signal domain.TradeSignal, allowNotify bool) (string, string) {
	if !allowNotify {
		return "restored", "重启回放，不重复通知"
	}
	if (signal.Kind == domain.SignalAggressive || signal.Kind == domain.SignalSteady) && signal.FilterApplied && !signal.OpenAllowed {
		for _, tag := range signal.FilterTags {
			if tag == "value_area" {
				return "filtered", "VAL/VAH 开仓过滤未通过，仅保留历史记录"
			}
		}
	}
	if signal.Kind == domain.SignalValueArea && !rtm.valueAreaWindowSnapshot().Contains(signal.CreatedAt) {
		return "muted", valueAreaWindowNotificationMessage(rtm.valueAreaWindowSnapshot())
	}
	if !rtm.categoryEnabled(signal.Kind) {
		return "muted", "Telegram 通知未启用或该类别已关闭"
	}
	key := signal.Kind + "|" + signal.Symbol
	if signal.Kind == domain.SignalValueArea {
		key += "|" + signal.ID
	}
	task := rtm.alertChartTask(signal.Symbol, signal.Side, signal.CreatedAt, signal.ReferencePrice)
	task.Key = key
	task.Text = signalMessage(signal)
	if !rtm.notifier.Submit(task) {
		return "suppressed", "已抑制：冷却期内、未配置或队列已满"
	}
	return "queued", ""
}

// snapshotSettings returns the masked settings view. The bot token itself is never
// part of the result.
func (rtm *alertRuntime) snapshotSettings() domain.NotificationSettings {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	out := rtm.settings
	out.TelegramToken = ""
	token, chatID := rtm.effectiveCredentials()
	out.TelegramChatID = chatID
	out.HasToken = token != ""
	out.TokenMask = notify.MaskToken(token)
	switch {
	case strings.TrimSpace(rtm.settings.TelegramToken) != "":
		out.TokenSource = "database"
	case strings.TrimSpace(rtm.envToken) != "":
		out.TokenSource = "environment"
	default:
		out.TokenSource = "unset"
	}
	return out
}

// updateSettings validates a form submission, keeps the stored token when the form
// left it empty, persists the result and returns the masked view.
func (rtm *alertRuntime) updateSettings(ctx context.Context, in domain.NotificationSettings) (domain.NotificationSettings, error) {
	rtm.mu.Lock()
	out := domain.NotificationSettings{
		TelegramEnabled:      in.TelegramEnabled,
		NotifyAlerts:         in.NotifyAlerts,
		NotifyAggressive:     in.NotifyAggressive,
		NotifySteady:         in.NotifySteady,
		NotifyValueArea:      in.NotifyValueArea,
		NotifyExtraBTC:       in.NotifyExtraBTC,
		OrderAlerts:          in.OrderAlerts,
		OrderAggressive:      in.OrderAggressive,
		OrderSteady:          in.OrderSteady,
		OrderValueArea:       in.OrderValueArea,
		OrderAlertsClose:     in.OrderAlertsClose,
		OrderAggressiveClose: in.OrderAggressiveClose,
		OrderSteadyClose:     in.OrderSteadyClose,
		OrderValueAreaClose:  in.OrderValueAreaClose,
		TelegramChatID:       strings.TrimSpace(in.TelegramChatID),
		TelegramToken:        strings.TrimSpace(rtm.settings.TelegramToken),
	}
	if out.TelegramChatID != "" && !notify.ValidChatID(out.TelegramChatID) {
		rtm.mu.Unlock()
		return domain.NotificationSettings{}, errors.New("Telegram Chat ID 需为数字 ID 或 @频道名")
	}
	if token := strings.TrimSpace(in.TelegramToken); token != "" {
		if !notify.ValidToken(token) {
			rtm.mu.Unlock()
			return domain.NotificationSettings{}, errors.New("Telegram Token 格式应为 bot_id:secret")
		}
		out.TelegramToken = token
	}
	token, chatID := out.TelegramToken, out.TelegramChatID
	if token == "" {
		token = strings.TrimSpace(rtm.envToken)
	}
	if chatID == "" {
		chatID = strings.TrimSpace(rtm.envChat)
	}
	if out.TelegramEnabled && (!notify.ValidToken(token) || !notify.ValidChatID(chatID)) {
		rtm.mu.Unlock()
		return domain.NotificationSettings{}, errors.New("启用通知需要有效的 Telegram Token 与 Chat ID，可在下方填写或配置环境变量")
	}
	out.UpdatedAt = time.Now().UTC()
	rtm.settings = out
	rtm.syncTelegramBTCLocked()
	rtm.mu.Unlock()
	if err := rtm.store.SaveAlertSettings(ctx, out); err != nil {
		return domain.NotificationSettings{}, err
	}
	return rtm.snapshotSettings(), nil
}

func (rtm *alertRuntime) snapshotOrderSignalSettings() domain.OrderSignalSettings {
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	return domain.OrderSignalSettings{
		Alerts: rtm.settings.OrderAlerts, Aggressive: rtm.settings.OrderAggressive,
		Steady: rtm.settings.OrderSteady, AlertsClose: rtm.settings.OrderAlertsClose,
		AggressiveClose: rtm.settings.OrderAggressiveClose, SteadyClose: rtm.settings.OrderSteadyClose,
		ValueArea: rtm.settings.OrderValueArea, ValueAreaClose: rtm.settings.OrderValueAreaClose,
		UpdatedAt: rtm.settings.UpdatedAt,
	}
}

func (rtm *alertRuntime) updateOrderSignalSettings(ctx context.Context, in domain.OrderSignalSettings) (domain.OrderSignalSettings, error) {
	rtm.mu.Lock()
	out := rtm.settings
	out.OrderAlerts, out.OrderAggressive, out.OrderSteady = in.Alerts, in.Aggressive, in.Steady
	out.OrderAlertsClose, out.OrderAggressiveClose, out.OrderSteadyClose = in.AlertsClose, in.AggressiveClose, in.SteadyClose
	out.OrderValueArea, out.OrderValueAreaClose = in.ValueArea, in.ValueAreaClose
	out.UpdatedAt = time.Now().UTC()
	rtm.settings = out
	rtm.mu.Unlock()
	if err := rtm.store.SaveAlertSettings(ctx, out); err != nil {
		return domain.OrderSignalSettings{}, err
	}
	return rtm.snapshotOrderSignalSettings(), nil
}

// sendTest posts one message synchronously so the settings form shows the real
// Telegram answer instead of only queueing a task.
func (rtm *alertRuntime) sendTest(ctx context.Context) error {
	token, chatID, ok := rtm.notifierSettings()
	if !ok {
		return errors.New("Telegram 通知未启用，或 Token / Chat ID 未配置")
	}
	send, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return rtm.sender.Send(send, token, chatID, testMessage(chatID, rtm.engine.Thresholds()))
}

// notificationStatus combines the settings state with the worker counters.
func (rtm *alertRuntime) notificationStatus() domain.NotificationStatus {
	settings := rtm.snapshotSettings()
	status, depth := rtm.notifier.Snapshot()
	out := domain.NotificationStatus{ExtraBTCActive: rtm.extraBTC() != nil, Enabled: settings.TelegramEnabled, Configured: settings.HasToken && settings.TelegramChatID != "", QueueDepth: depth, Sent: status.Sent, Suppressed: status.Suppressed, Failed: status.Failed, LastError: status.LastError}
	if !status.LastAttemptAt.IsZero() {
		at := status.LastAttemptAt.UTC()
		out.LastAttemptAt = &at
	}
	if !status.LastSuccessAt.IsZero() {
		at := status.LastSuccessAt.UTC()
		out.LastSuccessAt = &at
	}
	return out
}

// webhookStatus exposes queue health without exposing the endpoint, nonce, or
// token. Durations are converted to the JSON units used by the alert page.
func (rtm *alertRuntime) webhookStatus() domain.WebhookStatus {
	status, depth := rtm.webhook.Snapshot()
	_, _, configured := rtm.webhookSettings()
	out := domain.WebhookStatus{
		Configured:           configured,
		QueueDepth:           depth,
		OldestTaskAgeSeconds: status.OldestTaskAge.Seconds(),
		LastQueueWaitMS:      status.LastQueueWait.Milliseconds(),
		LastSendLatencyMS:    status.LastSendLatency.Milliseconds(),
		Sent:                 status.Sent,
		Suppressed:           status.Suppressed,
		Failed:               status.Failed,
		Expired:              status.Expired,
		LastError:            status.LastError,
	}
	if !status.LastAttemptAt.IsZero() {
		at := status.LastAttemptAt.UTC()
		out.LastAttemptAt = &at
	}
	if !status.LastSuccessAt.IsZero() {
		at := status.LastSuccessAt.UTC()
		out.LastSuccessAt = &at
	}
	return out
}
