package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

//go:embed alerts.html
var alertsHTML []byte

//go:embed alerts-overview.html
var alertsOverviewHTML []byte

//go:embed alerts-history.html
var alertsHistoryHTML []byte

//go:embed alerts-backtest.html
var alertsBacktestHTML []byte

//go:embed alerts-strategy.html
var alertsStrategyHTML []byte

//go:embed alerts-notifications.html
var alertsNotificationsHTML []byte

//go:embed alerts.js
var alertsJS []byte

//go:embed alerts.css
var alertsCSS []byte

//go:embed alerts-chart.html
var alertsChartHTML []byte

//go:embed alerts-chart.js
var alertsChartJS []byte

//go:embed alerts-chart-app.js
var alertsChartAppJS []byte

//go:embed alerts-chart.css
var alertsChartCSS []byte

// alertKlineDefaultInterval is what a bare ?symbol=... link opens with; the nine
// supported periods themselves come from the exchange package.
const alertKlineDefaultInterval = "15m"

// alertSymbolPattern accepts Binance perpetual symbols such as BTCUSDT or
// 1000SHIBUSDT and rejects anything that could leak into an upstream query.
var alertSymbolPattern = regexp.MustCompile(`^[A-Z0-9]{2,32}$`)

// registerAlerts exposes the liquidation alert page, its polling endpoints and the
// Telegram and order-signal settings forms.
func (s *Server) registerAlerts(mux *http.ServeMux) {
	for _, page := range []struct {
		path    string
		key     string
		title   string
		content []byte
	}{
		{path: "/alerts", key: "alerts", title: "报警概览", content: alertsOverviewHTML},
		{path: "/alerts/history", key: "alerts-history", title: "预警与信号历史", content: alertsHistoryHTML},
		{path: "/alerts/backtest", key: "alerts-backtest", title: "报警回测", content: alertsBacktestHTML},
		{path: "/alerts/strategy", key: "alerts-strategy", title: "策略设置", content: alertsStrategyHTML},
		{path: "/alerts/notifications", key: "alerts-notifications", title: "通知与自动下单", content: alertsNotificationsHTML},
	} {
		page := page
		mux.HandleFunc(page.path, getOnly(func(w http.ResponseWriter, r *http.Request) {
			body := bytes.Replace(alertsHTML, []byte("{{ALERT_CONTENT}}"), page.content, 1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(s.renderPage(body, page.key, page.title, r))
		}))
	}
	mux.HandleFunc("/alerts/chart", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(alertsChartHTML, "alerts-chart", "币对K线", r))
	}))
	mux.HandleFunc("/assets/alerts.js", getOnly(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(alertsJS)
	}))
	mux.HandleFunc("/assets/alerts.css", getOnly(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(alertsCSS)
	}))
	mux.HandleFunc("/assets/alerts-chart.js", getOnly(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(alertsChartJS)
	}))
	mux.HandleFunc("/assets/alerts-chart-app.js", getOnly(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(alertsChartAppJS)
	}))
	mux.HandleFunc("/assets/alerts-chart.css", getOnly(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(alertsChartCSS)
	}))
	mux.HandleFunc("/api/v1/alerts", getOnly(s.alertOverview))
	mux.HandleFunc("/api/v1/alerts/history", getOnly(s.alertHistory))
	mux.HandleFunc("/api/v1/alerts/signals", getOnly(s.alertSignals))
	mux.HandleFunc("/api/v1/alerts/timeline", getOnly(s.alertTimeline))
	mux.HandleFunc("/api/v1/alerts/chart-signals", getOnly(s.alertChartSignals))
	mux.HandleFunc("/api/v1/alerts/recalculate", postOnly(s.alertRecalculate))
	mux.HandleFunc("/api/v1/alerts/backtest", s.alertBacktest)
	mux.HandleFunc("/api/v1/alerts/klines", getOnly(s.alertKlines))
	mux.HandleFunc("/api/v1/alerts/liquidation-delta", getOnly(s.alertLiquidationDelta))
	mux.HandleFunc("/api/v1/alerts/settings", s.alertSettings)
	mux.HandleFunc("/api/v1/alerts/order-settings", s.alertOrderSettings)
	mux.HandleFunc("/api/v1/alerts/strategy-settings", s.alertStrategySettings)
	mux.HandleFunc("/api/v1/alerts/quantglass-settings", s.quantGlassSettings)
	mux.HandleFunc("/api/v1/alerts/settings/test", postOnly(s.alertSettingsTest))
	mux.HandleFunc("/api/v1/alerts/trigger", postOnly(s.alertTrigger))
	mux.HandleFunc("/api/v1/alerts/notify", postOnly(s.alertNotify))
	mux.HandleFunc("/api/v1/alerts/telegram-chart", getOnly(s.telegramChart))
}

func (s *Server) telegramChart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if user, ok := s.unifiedUser(r); !ok || user == "" {
		problem(w, 401, errors.New("请先登录"))
		return
	}
	q := r.URL.Query()
	symbol, kind := q.Get("symbol"), q.Get("kind")
	if (symbol != "BTCUSDT" && symbol != "ETHUSDT") || (kind != "alert" && kind != "maker") {
		problem(w, 400, errors.New("无效的币对或通知类型"))
		return
	}
	photo, err := s.svc.TelegramChartPreview(s.alertContext(r), symbol, kind == "maker")
	if err != nil {
		problem(w, 503, errors.New("暂无可用的 K 线或近期穿越记录"))
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(photo)
}

func (s *Server) alertContext(r *http.Request) context.Context {
	ctx := r.Context()
	if username, ok := s.unifiedUser(r); ok {
		return app.WithTenantID(ctx, username)
	}
	return ctx
}

func (s *Server) alertTrigger(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RecordType string `json:"record_type"`
		RecordID   string `json:"record_id"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("invalid trigger request: %w", err))
		return
	}
	in.RecordType = strings.ToLower(strings.TrimSpace(in.RecordType))
	in.RecordID = strings.TrimSpace(in.RecordID)
	if (in.RecordType != "alert" && in.RecordType != domain.SignalAggressive && in.RecordType != domain.SignalSteady && in.RecordType != domain.SignalValueArea) || in.RecordID == "" || len(in.RecordID) > 256 {
		problem(w, http.StatusBadRequest, errors.New("record_type and record_id are invalid"))
		return
	}
	result, err := s.svc.TriggerAlert(s.alertContext(r), in.RecordType, in.RecordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, http.StatusNotFound, errors.New("alert or signal not found"))
			return
		}
		problem(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusAccepted, result)
}

// alertNotify sends the selected persisted alert or signal to the configured
// Telegram group. The record is read server-side so the browser cannot alter
// the message contents or destination.
func (s *Server) alertNotify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RecordType string `json:"record_type"`
		RecordID   string `json:"record_id"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("invalid notify request: %w", err))
		return
	}
	in.RecordType = strings.ToLower(strings.TrimSpace(in.RecordType))
	in.RecordID = strings.TrimSpace(in.RecordID)
	if (in.RecordType != "alert" && in.RecordType != domain.SignalAggressive && in.RecordType != domain.SignalSteady && in.RecordType != domain.SignalValueArea) || in.RecordID == "" || len(in.RecordID) > 256 {
		problem(w, http.StatusBadRequest, errors.New("record_type and record_id are invalid"))
		return
	}
	result, err := s.svc.NotifyAlertForContext(s.alertContext(r), in.RecordType, in.RecordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, http.StatusNotFound, errors.New("alert or signal not found"))
			return
		}
		problem(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusAccepted, result)
}

// alertTimeline reads the unified alert and signal history. The default page
// size stays at 20 for the alerts page; chart consumers can request larger
// pages to reduce the number of sequential history requests.
func (s *Server) alertTimeline(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol, _, err := alertFilters(query.Get("symbol"), "")
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(query.Get("kind")))
	if kind == "all" {
		kind = ""
	}
	if kind != "" && kind != "alert" && kind != domain.SignalAggressive && kind != domain.SignalSteady && kind != domain.SignalValueArea {
		problem(w, http.StatusBadRequest, fmt.Errorf("kind must be alert, aggressive, steady, value_area or all"))
		return
	}
	filter, err := alertTimelineFilter(query.Get("filter"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	notification, err := alertTimelineNotificationFilter(query.Get("notification"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	if err = alertCursor(query.Get("cursor")); err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	limit := domain.AlertTimelinePageSize
	if rawLimit := strings.TrimSpace(query.Get("limit")); rawLimit != "" {
		limit, err = strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 200 {
			problem(w, http.StatusBadRequest, errors.New("limit must be between 1 and 200"))
			return
		}
	}
	ctx := s.alertContext(r)
	var page domain.AlertTimelinePage
	if notification != "" || query.Get("stored") == "1" {
		page, err = s.svc.AlertTimelineStoredWithNotificationsForContext(ctx, symbol, kind, filter, notification, limit, query.Get("cursor"))
	} else if query.Get("replay") == "1" {
		replayed, ready, replayErr := s.svc.AlertTimelineReplayedFiltered(ctx, symbol, kind, filter, limit, query.Get("cursor"))
		if replayErr != nil {
			problem(w, http.StatusServiceUnavailable, replayErr)
			return
		}
		if ready {
			page = replayed
		} else {
			page, err = s.svc.AlertTimelineFiltered(ctx, symbol, kind, filter, limit, query.Get("cursor"))
		}
	} else {
		page, err = s.svc.AlertTimelineFiltered(ctx, symbol, kind, filter, limit, query.Get("cursor"))
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

// alertOverview serves the monitoring snapshot, the newest alerts and signals, and
// the masked Telegram settings in one poll.
func (s *Server) alertOverview(w http.ResponseWriter, r *http.Request) {
	ctx := s.alertContext(r)
	if r.URL.Query().Get("view") == "notifications" {
		settings, err := s.svc.AlertSettingsForContext(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, err)
			return
		}
		notifications, webhook, err := s.svc.AlertNotificationStatus(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"notifications": notifications, "webhook": webhook}, "settings": settings})
		return
	}
	view, err := s.svc.Alerts(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	strategy, strategyErr := s.svc.AlertStrategySettingsForContext(ctx)
	if strategyErr != nil {
		problem(w, http.StatusServiceUnavailable, strategyErr)
		return
	}
	view.Thresholds.WindowMinutes = strategy.WindowMinutes
	view.Thresholds.BTCUSD, view.Thresholds.ETHUSD, view.Thresholds.OtherUSD = strategy.BTCUSD, strategy.ETHUSD, strategy.OtherUSD
	view.Thresholds.VWAPRangeHours = strategy.VWAPRangeHours
	view.Thresholds.VWAPMinDrawdownPct = strategy.VWAPMinDrawdownPct
	view.Thresholds.VWAPDonchianPct = strategy.VWAPDonchianPct
	view.Thresholds.VWAPFilterEnabled = strategy.VWAPFilterEnabled
	view.Thresholds.DonchianFilterEnabled = strategy.DonchianFilterEnabled
	view.Thresholds.ValueAreaFilterEnabled = strategy.ValueAreaFilterEnabled
	view.Thresholds.BlockOpen0800To0900 = strategy.BlockOpen0800To0900
	view.Thresholds.BlockOpen1600To1700 = strategy.BlockOpen1600To1700
	view.Thresholds.BlockOpen2130To2230 = strategy.BlockOpen2130To2230
	view.WatchScopeLabel = domain.AlertWatchScopeLabel(view.WatchScope, view.Thresholds.TopSymbols)
	view.Method = domain.AlertMonitorMethod(view.Thresholds.WindowMinutes, view.Thresholds.RefreshMinutes, view.Thresholds.TopSymbols, view.WatchScopeLabel, view.Thresholds.ValueAreaFilterEnabled)
	w.Header().Set("Cache-Control", "no-store")
	settings, settingsErr := s.svc.AlertSettingsForContext(ctx)
	if settingsErr != nil {
		problem(w, http.StatusServiceUnavailable, settingsErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": view, "settings": settings, "sources": s.svc.Health()})
}

// alertCursor validates a pagination cursor before it reaches the store, so a bad
// value is a client error instead of a service failure.
func alertCursor(value string) error {
	if _, _, err := store.DecodeCursor(value); err != nil {
		return err
	}
	return nil
}

func alertTimelineFilter(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || value == "filtered" || value == "unfiltered" {
		return value, nil
	}
	return "", errors.New("filter must be filtered or unfiltered")
}

func alertTimelineNotificationFilter(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || value == "notified" || value == "not_notified" || value == "unknown" {
		return value, nil
	}
	return "", errors.New("notification must be notified, not_notified or unknown")
}

// alertHistory reads stored alerts with cursor pagination.
func (s *Server) alertHistory(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol, side, err := alertFilters(query.Get("symbol"), query.Get("side"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	if err = alertCursor(query.Get("cursor")); err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	limit, err := alertLimit(query.Get("limit"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	page, err := s.svc.AlertHistory(s.alertContext(r), symbol, side, limit, query.Get("cursor"))
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

// alertSignals reads stored order signals with cursor pagination.
func (s *Server) alertSignals(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol, _, err := alertFilters(query.Get("symbol"), "")
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(query.Get("kind")))
	if kind == "" || kind == "all" {
		kind = ""
	}
	if kind != "" && kind != domain.SignalAggressive && kind != domain.SignalSteady && kind != domain.SignalValueArea {
		problem(w, http.StatusBadRequest, fmt.Errorf("kind must be aggressive, steady, value_area or all"))
		return
	}
	if err = alertCursor(query.Get("cursor")); err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	limit, err := alertLimit(query.Get("limit"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	page, err := s.svc.AlertSignals(s.alertContext(r), symbol, kind, limit, query.Get("cursor"))
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

// alertKlines proxies the Binance USDⓈ-M klines for a single pair so the K-line
// page can chart every monitored symbol, not only the ones stored locally.
func (s *Server) alertKlines(w http.ResponseWriter, r *http.Request) {
	chartSymbol, chartInterval, chartLimit, chartBefore, err := alertKlineQuery(r.URL.Query())
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	view, err := s.svc.AlertKlines(r.Context(), chartSymbol, chartInterval, chartLimit, chartBefore)
	if err != nil {
		problem(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

// alertChartSignals replays one pair with the current saved thresholds and
// rolling window. The stored history endpoints remain unchanged because their
// rows describe the settings that were active when they were generated.
func (s *Server) alertChartSignals(w http.ResponseWriter, r *http.Request) {
	symbol, _, err := alertFilters(r.URL.Query().Get("symbol"), "")
	if err != nil || !alertSymbolPattern.MatchString(symbol) {
		if err == nil {
			err = fmt.Errorf("symbol must be 2 to 32 letters or digits")
		}
		problem(w, http.StatusBadRequest, err)
		return
	}
	replayHours, err := alertChartReplayHours(r.URL.Query().Get("window_hours"))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	var view domain.AlertChartSignals
	if replayHours > 0 {
		view, err = s.svc.AlertChartSignalsForContextWindow(s.alertContext(r), symbol, time.Duration(replayHours)*time.Hour)
	} else {
		view, err = s.svc.AlertChartSignalsForContext(s.alertContext(r), symbol)
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

// alertLiquidationDelta serves the compact 10-minute liquidation imbalance and
// its cumulative value shown below the symbol K-line. Without a range it
// returns the compatible 48-hour view; hours or from/to lets callers request
// another bounded window.
func (s *Server) alertLiquidationDelta(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	symbol, _, err := alertFilters(query.Get("symbol"), "")
	if err != nil || !alertSymbolPattern.MatchString(symbol) {
		if err == nil {
			err = fmt.Errorf("symbol must be 2 to 32 letters or digits")
		}
		problem(w, http.StatusBadRequest, err)
		return
	}
	interval := strings.ToLower(strings.TrimSpace(query.Get("interval")))
	if interval == "" {
		interval = "10m"
	}
	if interval != "10m" {
		problem(w, http.StatusBadRequest, fmt.Errorf("interval must be 10m"))
		return
	}
	hours := app.AlertLiquidationDeltaHours
	hoursProvided := false
	if raw := strings.TrimSpace(query.Get("hours")); raw != "" {
		hoursProvided = true
		hours, err = strconv.Atoi(raw)
		if err != nil || hours < 1 || hours > app.AlertLiquidationDeltaMaxHours {
			problem(w, http.StatusBadRequest, fmt.Errorf("hours must be between 1 and %d", app.AlertLiquidationDeltaMaxHours))
			return
		}
	}
	fromText, toText := strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to"))
	if (fromText == "") != (toText == "") {
		problem(w, http.StatusBadRequest, fmt.Errorf("from and to must be provided together"))
		return
	}
	var view domain.LiquidationDeltaView
	if fromText == "" {
		if !hoursProvided {
			view, err = s.svc.AlertLiquidationDelta(r.Context(), symbol)
		} else {
			to := time.Now().UTC().Truncate(app.AlertLiquidationDeltaInterval).Add(app.AlertLiquidationDeltaInterval)
			view, err = s.svc.AlertLiquidationDeltaWindow(r.Context(), symbol, to.Add(-time.Duration(hours)*time.Hour), to)
		}
	} else {
		from, fromErr := time.Parse(time.RFC3339Nano, fromText)
		to, toErr := time.Parse(time.RFC3339Nano, toText)
		if fromErr != nil || toErr != nil {
			problem(w, http.StatusBadRequest, fmt.Errorf("from and to must be RFC3339 timestamps"))
			return
		}
		if !from.Before(to) {
			problem(w, http.StatusBadRequest, fmt.Errorf("from must be before to"))
			return
		}
		if to.Sub(from) > app.AlertLiquidationDeltaMaxHours*time.Hour {
			problem(w, http.StatusBadRequest, fmt.Errorf("liquidation window must not exceed %d hours", app.AlertLiquidationDeltaMaxHours))
			return
		}
		view, err = s.svc.AlertLiquidationDeltaWindow(r.Context(), symbol, from, to)
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) alertRecalculate(w http.ResponseWriter, r *http.Request) {
	result, err := s.svc.RecalculateAlertSignalsForContext(s.alertContext(r))
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) alertBacktest(w http.ResponseWriter, r *http.Request) {
	ctx := s.alertContext(r)
	var status app.AlertBacktestStatus
	var err error
	switch r.Method {
	case http.MethodPost:
		params, parseErr := alertBacktestParameters(r)
		if parseErr != nil {
			problem(w, http.StatusBadRequest, parseErr)
			return
		}
		status, err = s.svc.StartAlertBacktestForContext(ctx, params)
	case http.MethodGet:
		status, err = s.svc.AlertBacktestStatusForContext(ctx, r.URL.Query().Get("job_id"))
	default:
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		problem(w, http.StatusMethodNotAllowed, fmt.Errorf("method must be GET or POST"))
		return
	}
	if err != nil {
		if errors.Is(err, app.ErrAlertBacktestNotFound) {
			problem(w, http.StatusNotFound, err)
		} else {
			problem(w, http.StatusServiceUnavailable, err)
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	code := http.StatusOK
	if status.Status == "running" {
		code = http.StatusAccepted
	} else if status.Status == "failed" {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, status)
}

func alertBacktestParameters(r *http.Request) (app.AlertBacktestParameters, error) {
	params := app.DefaultAlertBacktestParameters()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return app.AlertBacktestParameters{}, fmt.Errorf("read backtest parameters: %w", err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return params, nil
	}
	var requested struct {
		InitialEquity           *float64 `json:"initial_equity"`
		Leverage                *float64 `json:"leverage"`
		TakeProfitPct           *float64 `json:"take_profit_pct"`
		StopLossPct             *float64 `json:"stop_loss_pct"`
		EntryNotionalUSD        *float64 `json:"entry_notional_usd"`
		MaxAddOns               *int     `json:"max_add_ons"`
		VWAPRangeHours          *int     `json:"vwap_range_hours"`
		VWAPMinDrawdownPct      *float64 `json:"vwap_min_drawdown_pct"`
		VWAPDonchianPct         *float64 `json:"vwap_donchian_pct"`
		FeeBps                  *float64 `json:"fee_bps_per_side"`
		SlippageBps             *float64 `json:"slippage_bps_per_side"`
		GammaFlipNearPct        *float64 `json:"gamma_flip_near_pct"`
		GammaFlipConfirmSamples *int     `json:"gamma_flip_confirm_samples"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&requested); err != nil {
		return app.AlertBacktestParameters{}, fmt.Errorf("invalid backtest parameters: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return app.AlertBacktestParameters{}, errors.New("invalid backtest parameters: multiple JSON values")
		}
		return app.AlertBacktestParameters{}, fmt.Errorf("invalid backtest parameters: %w", err)
	}
	if requested.InitialEquity != nil {
		params.InitialEquity = *requested.InitialEquity
	}
	if requested.Leverage != nil {
		params.Leverage = *requested.Leverage
	}
	if requested.TakeProfitPct != nil {
		params.TakeProfitPct = *requested.TakeProfitPct
	}
	if requested.StopLossPct != nil {
		params.StopLossPct = *requested.StopLossPct
	}
	if requested.EntryNotionalUSD != nil {
		params.EntryNotionalUSD = *requested.EntryNotionalUSD
	}
	if requested.MaxAddOns != nil {
		params.MaxAddOns = *requested.MaxAddOns
	}
	if requested.VWAPRangeHours != nil {
		params.VWAPRangeHours = *requested.VWAPRangeHours
	}
	if requested.VWAPMinDrawdownPct != nil {
		params.VWAPMinDrawdownPct = *requested.VWAPMinDrawdownPct
	}
	if requested.VWAPDonchianPct != nil {
		params.VWAPDonchianPct = *requested.VWAPDonchianPct
	}
	if requested.FeeBps != nil {
		params.FeeBps = *requested.FeeBps
	}
	if requested.SlippageBps != nil {
		params.SlippageBps = *requested.SlippageBps
	}
	if requested.GammaFlipNearPct != nil {
		params.GammaFlipNearPct = *requested.GammaFlipNearPct
	}
	if requested.GammaFlipConfirmSamples != nil {
		params.GammaFlipConfirmSamples = *requested.GammaFlipConfirmSamples
	}
	if err := params.Validate(); err != nil {
		return app.AlertBacktestParameters{}, err
	}
	return params, nil
}

func alertChartReplayHours(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	hours, err := strconv.Atoi(raw)
	if err != nil || hours < 1 || hours > domain.AlertRetentionDays*24 {
		return 0, fmt.Errorf("window_hours must be between 1 and %d", domain.AlertRetentionDays*24)
	}
	return hours, nil
}

// alertKlineQuery validates the K-line query. The symbol is mandatory because the
// chart only ever opens from a symbol on the alert page, and every value is
// checked before it can reach the upstream Binance request.
func alertKlineQuery(query url.Values) (symbol, interval string, limit int, before time.Time, err error) {
	symbol = strings.ToUpper(strings.TrimSpace(query.Get("symbol")))
	if !alertSymbolPattern.MatchString(symbol) {
		return "", "", 0, time.Time{}, fmt.Errorf("symbol must be 2 to 32 letters or digits")
	}
	interval = strings.ToLower(strings.TrimSpace(query.Get("interval")))
	if interval == "" {
		interval = alertKlineDefaultInterval
	}
	if _, ok := exchange.KlineIntervalMinutes[interval]; !ok {
		return "", "", 0, time.Time{}, fmt.Errorf("interval must be one of %s", strings.Join(exchange.KlineIntervals, ", "))
	}
	limit = 300
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > exchange.KlinePageLimit {
			return "", "", 0, time.Time{}, fmt.Errorf("limit must be between 1 and %d", exchange.KlinePageLimit)
		}
	}
	if raw := strings.TrimSpace(query.Get("before")); raw != "" {
		before, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return "", "", 0, time.Time{}, fmt.Errorf("before must be an RFC3339 timestamp")
		}
		before = before.UTC()
		if before.Before(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)) {
			return "", "", 0, time.Time{}, fmt.Errorf("before is outside the supported range")
		}
		// The cursor is the oldest candle of the page in view, so a chart opened on
		// the newest data asks for a time only one bucket old. Only a timestamp
		// clearly ahead of this server is a bad cursor.
		if before.After(time.Now().UTC().Add(2 * time.Minute)) {
			return "", "", 0, time.Time{}, fmt.Errorf("before is in the future")
		}
	}
	return symbol, interval, limit, before, nil
}

// alertSettings reads or stores the Telegram notification settings. The bot token is
// write only: a read returns a masked value, and an empty submission keeps the
// stored token so the form never has to echo a secret back to the browser.
func (s *Server) alertSettings(w http.ResponseWriter, r *http.Request) {
	ctx := s.alertContext(r)
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		settings, err := s.svc.AlertSettingsForContext(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		problem(w, http.StatusMethodNotAllowed, fmt.Errorf("method must be GET or POST"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<10))
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	var in domain.NotificationSettings
	if err = json.Unmarshal(body, &in); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("settings body must be JSON: %w", err))
		return
	}
	// Keep the order-signal switches when an older client submits only the
	// Telegram fields. The dedicated order-settings endpoint is the preferred UI
	// path, but this makes the original settings API backward compatible.
	current, err := s.svc.AlertSettingsForContext(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(body, &fields); err == nil {
		if _, ok := fields["notify_extra_btc"]; !ok {
			in.NotifyExtraBTC = current.NotifyExtraBTC
		}
		if _, ok := fields["order_value_area"]; !ok {
			in.OrderValueArea = current.OrderValueArea
		}
		if _, ok := fields["order_value_area_close"]; !ok {
			in.OrderValueAreaClose = current.OrderValueAreaClose
		}
		if _, ok := fields["order_alerts"]; !ok {
			in.OrderAlerts = current.OrderAlerts
		}
		if _, ok := fields["order_aggressive"]; !ok {
			in.OrderAggressive = current.OrderAggressive
		}
		if _, ok := fields["order_steady"]; !ok {
			in.OrderSteady = current.OrderSteady
		}
		if _, ok := fields["order_alerts_close"]; !ok {
			in.OrderAlertsClose = current.OrderAlertsClose
		}
		if _, ok := fields["order_aggressive_close"]; !ok {
			in.OrderAggressiveClose = current.OrderAggressiveClose
		}
		if _, ok := fields["order_steady_close"]; !ok {
			in.OrderSteadyClose = current.OrderSteadyClose
		}
	}
	token, err := alertTokenFromBody(body)
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	in.TelegramToken = token
	stored, err := s.svc.SaveAlertSettingsForContext(ctx, in)
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, stored)
}

// alertOrderSettings reads or stores the live close/open switches sent to
// tvbot. These switches are independent from Telegram notification preferences.
func (s *Server) alertOrderSettings(w http.ResponseWriter, r *http.Request) {
	ctx := s.alertContext(r)
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		settings, err := s.svc.AlertOrderSignalSettingsForContext(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		problem(w, http.StatusMethodNotAllowed, fmt.Errorf("method must be GET or POST"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
	if err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("order settings body must be JSON: %w", err))
		return
	}
	var in domain.OrderSignalSettings
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("order settings body must be JSON: %w", err))
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("order settings body must be JSON: %w", err))
		return
	}
	current, err := s.svc.AlertOrderSignalSettingsForContext(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	if _, ok := fields["order_alerts_close"]; !ok {
		in.AlertsClose = current.AlertsClose
	}
	if _, ok := fields["order_aggressive_close"]; !ok {
		in.AggressiveClose = current.AggressiveClose
	}
	if _, ok := fields["order_steady_close"]; !ok {
		in.SteadyClose = current.SteadyClose
	}
	stored, err := s.svc.SaveAlertOrderSignalSettingsForContext(ctx, in)
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, stored)
}

// alertStrategySettings reads or stores the editable liquidation threshold and
// rolling-window parameters. The endpoint is protected by the page's existing
// authentication middleware just like the Telegram settings endpoint.
func (s *Server) alertStrategySettings(w http.ResponseWriter, r *http.Request) {
	ctx := s.alertContext(r)
	if r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		settings, err := s.svc.AlertStrategySettingsForContext(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, err)
			return
		}
		writeJSON(w, http.StatusOK, settings)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		problem(w, http.StatusMethodNotAllowed, fmt.Errorf("method must be GET or POST"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
	if err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("strategy settings body must be JSON: %w", err))
		return
	}
	var in domain.AlertStrategySettings
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("strategy settings body must be JSON: %w", err))
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		problem(w, http.StatusBadRequest, fmt.Errorf("strategy settings body must be a JSON object: %w", err))
		return
	}
	current, err := s.svc.AlertStrategySettingsForContext(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	// Older alert pages do not send the new booleans. Keep the effective
	// value in that case; an explicitly supplied false remains a real update.
	if _, ok := fields["vwap_filter_enabled"]; !ok {
		in.VWAPFilterEnabled = current.VWAPFilterEnabled
	}
	if _, ok := fields["donchian_filter_enabled"]; !ok {
		in.DonchianFilterEnabled = current.DonchianFilterEnabled
	}
	if _, ok := fields["value_area_filter_enabled"]; !ok {
		in.ValueAreaFilterEnabled = current.ValueAreaFilterEnabled
	}
	if _, ok := fields["block_open_0800_0900"]; !ok {
		in.BlockOpen0800To0900 = current.BlockOpen0800To0900
	}
	if _, ok := fields["block_open_1600_1700"]; !ok {
		in.BlockOpen1600To1700 = current.BlockOpen1600To1700
	}
	if _, ok := fields["block_open_2130_2230"]; !ok {
		in.BlockOpen2130To2230 = current.BlockOpen2130To2230
	}
	if _, ok := fields["value_area_start_minute"]; !ok {
		in.ValueAreaStartMinute = current.ValueAreaStartMinute
	}
	if _, ok := fields["value_area_end_minute"]; !ok {
		in.ValueAreaEndMinute = current.ValueAreaEndMinute
	}
	stored, err := s.svc.SaveAlertStrategySettingsForContext(ctx, in)
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, stored)
}

// alertSettingsTest sends one Telegram message immediately and reports the answer so
// the form can show the real API response.
func (s *Server) alertSettingsTest(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.TelegramTestForContext(s.alertContext(r)); err != nil {
		problem(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": true})
}

// alertFilters validates the symbol and side query parameters.
func alertFilters(rawSymbol, rawSide string) (symbol, side string, err error) {
	symbol = strings.ToUpper(strings.TrimSpace(rawSymbol))
	if len(symbol) > 32 {
		return "", "", fmt.Errorf("symbol is too long")
	}
	side = strings.ToLower(strings.TrimSpace(rawSide))
	if side == "" || side == "all" {
		side = ""
	}
	if side != "" && side != "long" && side != "short" {
		return "", "", fmt.Errorf("side must be long, short or all")
	}
	return symbol, side, nil
}

// alertLimit clamps the page size to the range the store accepts.
func alertLimit(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return 50, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 200 {
		return 0, fmt.Errorf("limit must be between 1 and 200")
	}
	return limit, nil
}

// alertTokenFromBody pulls the optional telegram_token out of the raw settings body.
// domain.NotificationSettings hides the token from JSON on purpose, so the submitted
// value has to be decoded without widening the struct's JSON surface.
func alertTokenFromBody(body []byte) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return "", fmt.Errorf("settings body must be a JSON object")
	}
	raw, ok := fields["telegram_token"]
	if !ok || string(raw) == "null" {
		return "", nil
	}
	var token string
	if err := json.Unmarshal(raw, &token); err != nil {
		return "", fmt.Errorf("telegram_token must be a string")
	}
	if len(token) > 128 {
		return "", fmt.Errorf("telegram_token is too long")
	}
	return token, nil
}
