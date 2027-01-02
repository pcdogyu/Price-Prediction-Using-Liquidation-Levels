package app

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

// AlertNotificationStatus avoids history queries for the five-second status
// poll on the notification settings page.
func (s *Service) AlertNotificationStatus(ctx context.Context) (domain.NotificationStatus, domain.WebhookStatus, error) {
	r, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.NotificationStatus{}, domain.WebhookStatus{}, err
	}
	return r.notificationStatus(), r.webhookStatus(), nil
}

// Alerts returns the alert page payload: live monitoring rows, the newest alerts and
// signals, the effective thresholds and the notification status.
func (s *Service) Alerts(ctx context.Context) (domain.AlertsView, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertsView{}, err
	}
	now := time.Now().UTC()
	view := domain.AlertsView{
		State:       "waiting_watch_list",
		Thresholds:  rtm.engine.Thresholds(),
		Gamma:       s.CurrentGamma(ctx, ""),
		Monitor:     []domain.AlertMonitor{},
		Watch:       []domain.WatchSymbol{},
		Alerts:      []domain.LiquidationAlert{},
		Signals:     []domain.TradeSignal{},
		GeneratedAt: now,
	}
	strategy := rtm.snapshotStrategySettings()
	view.Thresholds.BlockOpen0800To0900 = strategy.BlockOpen0800To0900
	view.Thresholds.BlockOpen1600To1700 = strategy.BlockOpen1600To1700
	view.Thresholds.BlockOpen2130To2230 = strategy.BlockOpen2130To2230
	view.Thresholds.ValueAreaStartMinute = strategy.ValueAreaStartMinute
	view.Thresholds.ValueAreaEndMinute = strategy.ValueAreaEndMinute
	rtm.mu.RLock()
	view.Watch = append(view.Watch, rtm.watch...)
	view.WatchError = rtm.watchErr
	view.WatchScope = rtm.watchScope
	view.WatchExceptions = rtm.watchExceptionCount
	if !rtm.watchAt.IsZero() {
		at := rtm.watchAt
		view.WatchUpdatedAt = &at
	}
	rtm.mu.RUnlock()
	view.WatchScopeLabel = domain.AlertWatchScopeLabel(view.WatchScope, view.Thresholds.TopSymbols)
	view.Method = domain.AlertMonitorMethod(view.Thresholds.WindowMinutes, view.Thresholds.RefreshMinutes, view.Thresholds.TopSymbols, view.WatchScopeLabel, view.Thresholds.ValueAreaFilterEnabled)
	view.Monitor = rtm.engine.Snapshot(now)
	if len(view.Monitor) > 0 {
		view.State = "ok"
		if view.WatchError != "" {
			view.State = "watch_error"
		}
		// Candidate rankings refresh once per day at 07:50 Beijing time. Keep a
		// modest grace period so a delayed public API does not make a healthy
		// persisted snapshot appear stale after the old ten-minute cadence.
		if view.WatchError == "" && view.WatchUpdatedAt != nil && now.Sub(*view.WatchUpdatedAt) > 26*time.Hour {
			view.State = "stale"
		}
	}
	alerts, err := rtm.store.LiquidationAlerts(ctx, "", "", 30, "")
	if err != nil {
		return view, err
	}
	signals, err := rtm.store.TradeSignals(ctx, "", "", 30, "")
	if err != nil {
		return view, err
	}
	view.Alerts, view.AlertTotal = alerts.Rows, alerts.AlertCount
	view.Signals, view.SignalTotal = signals.Rows, signals.SignalCount
	view.AggressiveTotal, view.SteadyTotal = signals.AggressiveCount, signals.SteadyCount
	view.ValueAreaTotal = signals.ValueAreaCount
	oldest, err := rtm.store.AlertOldestTime(ctx)
	if err != nil {
		return view, err
	}
	if !oldest.IsZero() {
		view.AvailableFrom = &oldest
	}
	view.Notifications = rtm.notificationStatus()
	view.Webhook = rtm.webhookStatus()
	return view, nil
}

// AlertHistory reads stored alerts.
func (s *Service) AlertHistory(ctx context.Context, symbol, side string, limit int, cursor string) (domain.AlertPage, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertPage{}, err
	}
	page, err := rtm.store.LiquidationAlerts(ctx, symbol, side, limit, cursor)
	if err != nil {
		return page, err
	}
	page.Gamma = s.CurrentGamma(ctx, symbol)
	return page, nil
}

// AlertSignals reads stored order signals.
func (s *Service) AlertSignals(ctx context.Context, symbol, kind string, limit int, cursor string) (domain.SignalPage, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.SignalPage{}, err
	}
	page, err := rtm.store.TradeSignals(ctx, symbol, kind, limit, cursor)
	if err != nil {
		return page, err
	}
	page.Gamma = s.CurrentGamma(ctx, symbol)
	return page, nil
}

// AlertTimeline reads the unified alert and signal history.
func (s *Service) AlertTimeline(ctx context.Context, symbol, kind string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineFiltered(ctx, symbol, kind, "", limit, cursor)
}

// AlertTimelineFiltered reads the recent unified history with an optional
// persisted filter-state selection. An empty filter keeps legacy callers
// unchanged.
func (s *Service) AlertTimelineFiltered(ctx context.Context, symbol, kind, filter string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineWithNotifications(ctx, symbol, kind, filter, "", limit, cursor)
}

// AlertTimelineWithNotifications reads persisted history with optional radar
// and notification outcome filters. Notification filters always use stored rows.
func (s *Service) AlertTimelineWithNotifications(ctx context.Context, symbol, kind, filter, notification string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertTimelinePage{}, err
	}
	page, err := rtm.store.AlertTimelineSinceWithNotifications(ctx, symbol, kind, filter, notification, limit, cursor, time.Now().UTC().Add(-alertTimelineHistoryWindow))
	if err != nil {
		return page, err
	}
	page.Gamma = s.CurrentGamma(ctx, symbol)
	return page, nil
}

// AlertTimelineStoredForContext reads persisted history without starting a
// tenant alert runtime. Chart pages only need stored audit rows, and should not
// wait for the live alert engine to seed itself from recent market events.
func (s *Service) AlertTimelineStoredForContext(ctx context.Context, symbol, kind, filter string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineStoredWithNotificationsForContext(ctx, symbol, kind, filter, "", limit, cursor)
}

// AlertTimelineStoredWithNotificationsForContext reads the audit timeline with
// notification filtering without starting a tenant alert runtime.
func (s *Service) AlertTimelineStoredWithNotificationsForContext(ctx context.Context, symbol, kind, filter, notification string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	gamma := s.CurrentGamma(ctx, symbol)
	storeForTenant := s.store
	tenantID := tenantIDFromContext(ctx)
	if tenantID != "" {
		path := s.alertTenantStorePath(tenantID)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if s.isLegacyAlertTenant(tenantID) {
				storeForTenant = s.store
			} else {
				return domain.AlertTimelinePage{Rows: []domain.AlertTimelineItem{}, Gamma: gamma}, nil
			}
		} else if err != nil {
			return domain.AlertTimelinePage{}, err
		} else {
			tenantStore, err := store.OpenReadOnly(path)
			if err != nil {
				return domain.AlertTimelinePage{}, err
			}
			defer tenantStore.Close()
			storeForTenant = tenantStore
		}
	}
	page, err := storeForTenant.AlertTimelineSinceWithNotifications(ctx, symbol, kind, filter, notification, limit, cursor, time.Now().UTC().Add(-alertTimelineHistoryWindow))
	page.Gamma = gamma
	return page, err
}

const alertTimelineHistoryWindow = 30 * 24 * time.Hour

// AlertChartSignals replays the selected symbol with the currently saved alert
// parameters so the K-line signal layer follows the settings form immediately.
func (s *Service) AlertChartSignals(ctx context.Context, symbol string) (domain.AlertChartSignals, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertChartSignals{}, err
	}
	return rtm.AlertChartSignals(ctx, symbol)
}

// AlertChartSignalsForContextWindow replays one symbol with the current
// tenant strategy and a bounded history window. It is used by the explicit
// signal-recalculation action so the chart can show the freshly replayed 7-day
// result without changing the persisted audit trail.
func (s *Service) AlertChartSignalsForContextWindow(ctx context.Context, symbol string, window time.Duration) (domain.AlertChartSignals, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertChartSignals{}, err
	}
	cfg, err := s.alertStrategyConfigForContext(ctx, rtm)
	if err != nil {
		return domain.AlertChartSignals{}, err
	}
	return rtm.AlertChartSignalsWithConfigSince(ctx, symbol, cfg, time.Now().UTC().Add(-window))
}

const alertSignalRecalculationWindow = 7 * 24 * time.Hour

// RecalculateAlertSignalsForContext performs an in-memory replay for every
// currently monitored pair over the last 7 days. Historical alert and signal
// rows remain unchanged because they are the audit trail for past parameters.
func (s *Service) RecalculateAlertSignalsForContext(ctx context.Context) (domain.AlertSignalRecalculation, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return domain.AlertSignalRecalculation{}, err
	}
	to := time.Now().UTC()
	from := to.Add(-alertSignalRecalculationWindow)
	cfg, err := s.alertStrategyConfigForContext(ctx, rtm)
	if err != nil {
		return domain.AlertSignalRecalculation{}, err
	}
	// Retain the replay flag for compatibility with older strategy payloads;
	// peak-decay and price-absorption are no longer live or replay gates.
	cfg.SkipPeakDecay = true
	symbols := s.alertReplaySymbols(rtm)

	result := domain.AlertSignalRecalculation{
		WindowHours:    int(alertSignalRecalculationWindow / time.Hour),
		From:           from,
		To:             to,
		RecalculatedAt: to,
		SymbolCount:    len(symbols),
	}
	replayed, alertCount, signalCount, replayErr := s.replayAlertTimeline(ctx, rtm, cfg, symbols, from, to)
	if replayErr != nil {
		return domain.AlertSignalRecalculation{}, replayErr
	}
	result.AlertCount = alertCount
	result.SignalCount = signalCount
	rtm.mu.Lock()
	rtm.replayTimeline = replayed
	rtm.replayTo = to
	rtm.replayReady = true
	rtm.mu.Unlock()
	return result, nil
}

// TriggerAlert sends one manually requested order signal for a persisted alert
// or signal. The record is read server-side so the browser cannot alter its
// symbol, direction, or reference price.
func (s *Service) TriggerAlert(ctx context.Context, recordType, recordID string) (any, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return nil, err
	}
	return rtm.triggerWebhook(ctx, recordType, recordID)
}

// NotifyAlert sends one manually requested alert or signal to Telegram. The
// record is loaded from SQLite so the browser cannot forge its contents.
func (s *Service) NotifyAlert(ctx context.Context, recordType, recordID string) (any, error) {
	rtm, err := s.alertRuntimeForContext(ctx)
	if err != nil {
		return nil, err
	}
	return rtm.notifyTelegram(ctx, recordType, recordID)
}

// AlertSettings returns the masked notification settings.
func (s *Service) AlertSettings() domain.NotificationSettings {
	return s.alerts.snapshotSettings()
}

// SaveAlertSettings validates and stores the notification settings.
func (s *Service) SaveAlertSettings(ctx context.Context, in domain.NotificationSettings) (domain.NotificationSettings, error) {
	if s.alerts == nil {
		return domain.NotificationSettings{}, errors.New("alert engine unavailable")
	}
	return s.alerts.updateSettings(ctx, in)
}

// AlertOrderSignalSettings returns the close/open switches currently used by
// the trading webhook for each live signal category.
func (s *Service) AlertOrderSignalSettings() domain.OrderSignalSettings {
	return s.alerts.snapshotOrderSignalSettings()
}

// SaveAlertOrderSignalSettings persists the live order-signal category switches.
func (s *Service) SaveAlertOrderSignalSettings(ctx context.Context, in domain.OrderSignalSettings) (domain.OrderSignalSettings, error) {
	if s.alerts == nil {
		return domain.OrderSignalSettings{}, errors.New("alert engine unavailable")
	}
	return s.alerts.updateOrderSignalSettings(ctx, in)
}

// AlertStrategySettings returns the effective editable alert parameters.
func (s *Service) AlertStrategySettings() domain.AlertStrategySettings {
	return s.alerts.snapshotStrategySettings()
}

// SaveAlertStrategySettings validates, persists and applies the editable alert
// parameters to the running engine.
func (s *Service) SaveAlertStrategySettings(ctx context.Context, in domain.AlertStrategySettings) (domain.AlertStrategySettings, error) {
	if s.alerts == nil {
		return domain.AlertStrategySettings{}, errors.New("alert engine unavailable")
	}
	return s.alerts.updateStrategySettings(ctx, in)
}

// TelegramTest sends one test message and returns the delivery error, if any.
func (s *Service) TelegramTest(ctx context.Context) error {
	if s.alerts == nil {
		return errors.New("alert engine unavailable")
	}
	return s.alerts.sendTest(ctx)
}

// AlertWatchSnapshot exposes the current watch list and its failure text, used by
// the health endpoint.
func (s *Service) AlertWatchSnapshot() ([]domain.WatchSymbol, time.Time, string) {
	rtm := s.alerts
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	rows := make([]domain.WatchSymbol, len(rtm.watch))
	copy(rows, rtm.watch)
	return rows, rtm.watchAt, rtm.watchErr
}
