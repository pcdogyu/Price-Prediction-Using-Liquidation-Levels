package httpapi

import (
	_ "embed"
	"fmt"
	"html"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
	tvbotserver "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotserver"
)

//go:embed pages.html
var pagesHTML []byte

//go:embed pages.css
var pagesCSS []byte

//go:embed pages.js
var pagesJS []byte

//go:embed liquidation-analysis.js
var liquidationAnalysisJS []byte

//go:embed bubble-chart.js
var bubbleChartJS []byte

//go:embed options.html
var optionsHTML []byte

//go:embed gex.js
var gexJS []byte

//go:embed options.js
var optionsJS []byte

//go:embed options.css
var optionsCSS []byte

//go:embed shared.js
var sharedJS []byte

//go:embed theme.js
var themeJS []byte

//go:embed theme.css
var themeCSS []byte

//go:embed logs.html
var logsHTML []byte

//go:embed logs.js
var logsJS []byte

//go:embed service-status.html
var serviceStatusHTML []byte

//go:embed service-status.js
var serviceStatusJS []byte

//go:embed service-status.css
var serviceStatusCSS []byte

//go:embed logs.css
var logsCSS []byte

func isDashboardPage(path string) bool {
	switch path {
	case "/", "/bubbles", "/liquidations", "/hedge-wall", "/market-info", "/options", "/gamma-stats", "/market-maker", "/alerts", "/alerts/history", "/alerts/backtest", "/alerts/strategy", "/alerts/notifications", "/alerts/chart", "/tvbot", "/tvbot/", "/system", "/admin", "/menu", "/logs":
		return true
	}
	return false
}
func (s *Server) renderPage(body []byte, page, title string, r *http.Request) []byte {
	base := html.EscapeString(s.auth.BasePath())
	menu := s.menuForRequest(r)
	items := make([]tvbotserver.TopMenuItem, 0, len(menu))
	for _, item := range menu {
		items = append(items, tvbotserver.TopMenuItem{Key: item.Key, Title: item.Title, Href: item.Href})
	}
	link := func(path string) string {
		if path != "/upgrade" && strings.HasPrefix(path, "/") {
			return base + strings.TrimPrefix(path, "/")
		}
		return path
	}
	username := ""
	if current, ok := s.unifiedUser(r); ok {
		username = strings.TrimSpace(current)
	}
	active := func(item tvbotserver.TopMenuItem) bool {
		if item.Key == "alerts" {
			return page == "alerts" || page == "alerts-chart" || strings.HasPrefix(page, "alerts-")
		}
		if item.Key == "alerts-overview" {
			return page == "alerts"
		}
		return item.Key == page || strings.HasPrefix(item.Key, page+"#")
	}
	nav := tvbotserver.RenderUnifiedNav(items, link, active, username, base+`auth/logout`)
	replacer := strings.NewReplacer("{{BASE}}", base, "{{NAV}}", nav, "{{PAGE}}", page, "{{TITLE}}", title, "{{VERSION}}", versionFooter())
	return []byte(replacer.Replace(string(body)))
}
func (s *Server) registerDashboard(mux *http.ServeMux) {
	mux.HandleFunc("/bubbles", getOnly(s.index))
	mux.HandleFunc("/logs", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(logsHTML, "logs", "程序日志", r))
	}))
	mux.HandleFunc("/serviceStatus", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(serviceStatusHTML, "service-status", "服务状态", r))
	}))
	mux.HandleFunc("/gamma-stats", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(gammaStatsHTML, "gamma-stats", "Gamma 统计", r))
	}))
	mux.HandleFunc("/market-maker", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(makerHTML, "market-maker", "做市商", r))
	}))
	mux.HandleFunc("/api/v1/market-maker", getOnly(s.maker))
	mux.HandleFunc("/api/v1/market-maker/telegram", s.makerTelegram)
	mux.HandleFunc("/api/v1/gamma-stats", getOnly(s.gammaStats))
	mux.HandleFunc("/options", getOnly(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.renderPage(optionsHTML, "options", "期权", r))
	}))
	for path, title := range map[string]string{"/liquidations": "清算历史", "/hedge-wall": "对冲墙", "/market-info": "市场信息"} {
		p, t := path, title
		mux.HandleFunc(p, getOnly(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(s.renderPage(pagesHTML, strings.TrimPrefix(p, "/"), t, r))
		}))
	}
	for path, data := range map[string][]byte{"/assets/pages.css": pagesCSS, "/assets/pages.js": pagesJS, "/assets/maker.js": makerJS, "/assets/maker.css": makerCSS, "/assets/gamma-stats.js": gammaStatsJS, "/assets/gamma-stats.css": gammaStatsCSS, "/assets/options.js": optionsJS, "/assets/gex.js": gexJS, "/assets/options.css": optionsCSS, "/assets/liquidation-analysis.js": liquidationAnalysisJS, "/assets/bubble-chart.js": bubbleChartJS, "/assets/shared.js": sharedJS, "/assets/theme.js": themeJS, "/assets/theme.css": themeCSS, "/assets/logs.js": logsJS, "/assets/logs.css": logsCSS, "/assets/service-status.js": serviceStatusJS, "/assets/service-status.css": serviceStatusCSS} {
		p, b := path, data
		mux.HandleFunc(p, getOnly(func(w http.ResponseWriter, r *http.Request) {
			kind := "text/javascript"
			if strings.HasSuffix(p, ".css") {
				kind = "text/css"
			}
			w.Header().Set("Content-Type", kind+"; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(b)
		}))
	}
	mux.HandleFunc("/api/v1/liquidations", getOnly(s.liquidationHistory))
	mux.HandleFunc("/api/v1/hedge-wall", getOnly(s.hedgeWall))
	mux.HandleFunc("/api/v1/hedge-wall/history", getOnly(s.hedgeHistory))
	mux.HandleFunc("/api/v1/market-info", getOnly(s.marketInfo))
	mux.HandleFunc("/api/v1/options/binance-gex", getOnly(s.binanceGEX))
	mux.HandleFunc("/api/v1/options", getOnly(s.options))
	mux.HandleFunc("/api/v1/options/history", getOnly(s.optionHistory))
	mux.HandleFunc("/api/v1/options/gamma-cross", getOnly(s.gammaCross))
}

func (s *Server) gammaCross(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	report := s.svc.GammaPaperReport()
	if report == nil {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "loading"})
		return
	}
	out := *report
	out.Results = append([]domain.GammaPaperResult(nil), report.Results...)
	if r.URL.Query().Get("all") != "1" {
		for j, v := range out.Results {
			if len(v.Trades) > 12 {
				out.Results[j].Trades = v.Trades[len(v.Trades)-12:]
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) optionHistory(w http.ResponseWriter, r *http.Request) {
	symbol := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("symbol")))
	from, to, err := queryTimeRange(r)
	if err != nil {
		problem(w, http.StatusBadRequest, err)
		return
	}
	if r.URL.Query().Get("from") == "" {
		from = to.Add(-time.Hour)
	}
	if (symbol != "BTCUSDT" && symbol != "ETHUSDT") || to.Sub(from) > 24*time.Hour {
		problem(w, http.StatusBadRequest, fmt.Errorf("expected BTCUSDT or ETHUSDT and a window of at most 24 hours"))
		return
	}
	var data any
	if r.URL.Query().Get("view") == "changes" {
		data, err = s.svc.OptionChanges(r.Context(), symbol, from, to)
	} else {
		data, err = s.svc.OptionHistory(r.Context(), symbol, from, to)
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"symbol": symbol, "from": from, "to": to, "data": data})
}

func (s *Server) options(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	hours := 24
	var err error
	if raw := query.Get("hours"); raw != "" {
		hours, err = strconv.Atoi(raw)
	}
	if err != nil || hours < 1 || hours > domain.OptionGammaMaxHours {
		problem(w, 400, fmt.Errorf("hours must be an integer between 1 and %d", domain.OptionGammaMaxHours))
		return
	}
	var since time.Time
	if raw := query.Get("since"); raw != "" {
		ms, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || ms < 0 || ms > time.Now().UnixMilli() {
			problem(w, 400, fmt.Errorf("since must be a past Unix timestamp in milliseconds"))
			return
		}
		since = time.UnixMilli(ms).UTC()
	}
	w.Header().Set("Cache-Control", "no-store")
	compact := query.Get("compact") == "1"
	if hours > 14*24 || compact || !since.IsZero() || query.Get("btc_price") == "1" {
		view, err := s.svc.OptionsMetadata(r.Context(), hours)
		if err != nil {
			problem(w, 503, err)
			return
		}
		stream := &optionsResponse{ResponseWriter: w}
		if err := s.streamOptions(stream, r, view, since, compact); err != nil && r.Context().Err() == nil {
			if !stream.started {
				problem(w, 503, err)
				return
			}
			// Never append a successful closing bracket to partial history.
			s.log.Warn("option history stream failed", "error", err)
		}
		return
	}
	view, err := s.svc.Options(r.Context(), hours)
	if err != nil {
		problem(w, 503, err)
		return
	}
	writeJSON(w, 200, map[string]any{"data": view, "sources": s.svc.Health()})
}
func queryLimit(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 50, nil
	}
	n, e := strconv.Atoi(raw)
	if e != nil || n < 1 || n > 500 {
		return 0, fmt.Errorf("limit must be between 1 and 500")
	}
	return n, nil
}
func queryTimeRange(r *http.Request) (time.Time, time.Time, error) {
	from := time.UnixMilli(0).UTC()
	to := time.Now().UTC()
	q := r.URL.Query()
	for _, key := range []string{"from", "to"} {
		if v := q.Get(key); v != "" {
			t, e := time.Parse(time.RFC3339Nano, v)
			if e != nil {
				return from, to, fmt.Errorf("%s must be RFC3339", key)
			}
			if key == "from" {
				from = t
			} else {
				to = t
			}
		}
	}
	if !from.Before(to) {
		return from, to, fmt.Errorf("from must be before to")
	}
	if _, _, e := store.DecodeCursor(q.Get("cursor")); e != nil {
		return from, to, e
	}
	return from, to, nil
}
func (s *Server) liquidationHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, to, e := queryTimeRange(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	limit, e := queryLimit(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	f := domain.LiquidationFilter{Symbol: strings.ToUpper(strings.TrimSpace(q.Get("symbol"))), Side: q.Get("side"), Field: q.Get("field"), Cursor: q.Get("cursor"), From: from, To: to, Limit: limit, RowsOnly: q.Get("rows_only") == "1"}
	if f.Symbol == "" {
		f.Symbol = "ALL"
	}
	if f.Side != "" && f.Side != "all" && f.Side != "long" && f.Side != "short" {
		problem(w, 400, fmt.Errorf("side must be all, long, or short"))
		return
	}
	if f.Field != "" && f.Field != "notional_usd" && f.Field != "quantity" {
		problem(w, 400, fmt.Errorf("field must be notional_usd or quantity"))
		return
	}
	if value := q.Get("minimum"); value != "" {
		f.Minimum, e = strconv.ParseFloat(value, 64)
		if e != nil || math.IsNaN(f.Minimum) || math.IsInf(f.Minimum, 0) || f.Minimum < 0 {
			problem(w, 400, fmt.Errorf("minimum must be a nonnegative finite number"))
			return
		}
	}
	page, e := s.svc.LiquidationHistory(r.Context(), f)
	if e != nil {
		problem(w, 503, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"data": page, "sources": s.svc.Health()})
}
func (s *Server) hedgeWall(w http.ResponseWriter, r *http.Request) {
	sym, e := s.symbol(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	half, window := 120, 5
	if raw := r.URL.Query().Get("half_life"); raw != "" {
		half, e = strconv.Atoi(raw)
		if e != nil || (half != 60 && half != 120 && half != 180) {
			problem(w, 400, fmt.Errorf("half_life must be 60,120,180"))
			return
		}
	}
	if raw := r.URL.Query().Get("window"); raw != "" {
		window, e = strconv.Atoi(raw)
		if e != nil || (window != 3 && window != 5 && window != 10) {
			problem(w, 400, fmt.Errorf("window must be 3,5,10"))
			return
		}
	}
	v, e := s.svc.WallView(r.Context(), sym, half, window)
	if e != nil {
		problem(w, 503, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, v)
}
func (s *Server) hedgeHistory(w http.ResponseWriter, r *http.Request) {
	sym, e := s.symbol(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "events"
	}
	if !store.ValidateHistoryKind(kind) {
		problem(w, 400, fmt.Errorf("kind must be events or snapshots"))
		return
	}
	kind = strings.ToLower(kind)
	from, to, e := queryTimeRange(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	limit, e := queryLimit(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	v, e := s.svc.WallHistory(r.Context(), sym, kind, from, to, limit, r.URL.Query().Get("cursor"))
	if e != nil {
		problem(w, 503, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, v)
}
func (s *Server) marketInfo(w http.ResponseWriter, r *http.Request) {
	sym, e := s.symbol(r)
	if e != nil {
		problem(w, 400, e)
		return
	}
	period := r.URL.Query().Get("range")
	if period == "" {
		period = "4h"
	}
	if _, ok := app.MarketRanges[period]; !ok {
		problem(w, 400, fmt.Errorf("unsupported range"))
		return
	}
	v, e := s.svc.MarketInfo(r.Context(), sym, period)
	if e != nil {
		problem(w, 503, e)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, v)
}
