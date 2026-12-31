package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/authn"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestOptionsEndpointWindowAndZero(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	z := 0.
	p := domain.OptionGammaPoint{Symbol: "ETHUSDT", Underlying: "ETH", Source: "deribit", Time: time.Now().UTC().Add(-time.Second), Gamma: &z, Contracts: 80, SelectedContracts: 80, EligibleContracts: 100, State: "ok"}
	if err := st.SaveOptionGamma(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	for _, hours := range []string{"", "1", "72", "73", "336", "337", "8760"} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/options?hours="+hours, nil))
		var packet struct {
			Data domain.OptionsView `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &packet); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String(), err)
		}
		if len(packet.Data.Series) != 2 || packet.Data.Series[0].Symbol != "BTCUSDT" || packet.Data.Series[0].Latest != nil || len(packet.Data.Series[1].Points) != 1 || *packet.Data.Series[1].Latest.Gamma != 0 || packet.Data.To.Sub(packet.Data.From) != time.Duration(packet.Data.Hours)*time.Hour {
			t.Fatal(packet.Data)
		}
		for _, series := range packet.Data.Series {
			if series.Insights == nil || series.Insights.Plan.State != "incomplete" || series.Insights.Plan.Price.State != "incomplete" {
				t.Fatalf("missing data must pause the plan for %s: %+v", series.Symbol, series.Insights)
			}
		}
		if strings.Contains(w.Body.String(), `"points":null`) {
			t.Fatal("missing series not an empty array")
		}
		if hours == "" && packet.Data.Hours != 24 {
			t.Fatalf("default options window=%d, want 24", packet.Data.Hours)
		}
		if packet.Data.RefreshSeconds != 60 || packet.Data.RetentionDays != 365 || packet.Data.DenseHours != 8760 || packet.Data.ArchiveMinutes != 1 {
			t.Fatal(packet.Data)
		}
	}
	for _, query := range []string{"hours=8761", "hours=0", "hours=8760&since=bad", "since=-1"} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/options?"+query, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("query %s returned %d", query, w.Code)
		}
	}
	w := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/options", nil))
	if w.Code != 405 {
		t.Fatal(w.Code)
	}
}

func TestOptionsYearStreamPreservesMinutesAndIncrementalWindow(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Minute)
	start := now.Add(-364 * 24 * time.Hour).Truncate(time.Hour).Add(7 * time.Minute)
	// Include both sides of a read-batch boundary, a long gap, and an expired
	// sample still present before the daily cleanup.
	times := []time.Time{start, start.Add(time.Minute), start.Add(48*time.Hour - time.Minute), start.Add(48 * time.Hour), now.Add(-time.Minute)}
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
		for i, at := range append(times, now.Add(-366*24*time.Hour)) {
			g := float64(i) / 10
			p := domain.OptionGammaPoint{Symbol: symbol, Source: "deribit", Time: at, Gamma: &g, Contracts: 80, State: "ok"}
			if err := st.SaveOptionGamma(context.Background(), p); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		query   string
		first   int
		compact bool
	}{
		{"", 0, false},
		{"&compact=1", 0, true},
		{"&compact=1&since=" + strconv.FormatInt(times[3].UnixMilli(), 10), 3, true},
		{"&since=" + strconv.FormatInt(now.UnixMilli(), 10), len(times), false},
	} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/options?hours=8760"+tc.query, nil))
		var packet struct {
			Data    domain.OptionsView `json:"data"`
			Sources json.RawMessage    `json:"sources"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &packet); err != nil || w.Code != 200 || len(packet.Sources) == 0 {
			t.Fatalf("query %s status=%d error=%v", tc.query, w.Code, err)
		}
		v := packet.Data
		if v.To.Sub(v.From) != 365*24*time.Hour || v.AvailableFrom == nil || !v.AvailableFrom.Equal(start) || len(v.Series) != 2 {
			t.Fatalf("incorrect metadata for %s: %+v", tc.query, v)
		}
		for _, s := range v.Series {
			if s.Latest == nil || s.Latest.Contracts != 80 || s.Points == nil || len(s.Points) != len(times)-tc.first {
				t.Fatalf("query %s: %+v", tc.query, s)
			}
			for j, p := range s.Points {
				i := j + tc.first
				if !p.Time.Equal(times[i]) || p.Gamma == nil || *p.Gamma != float64(i)/10 || (p.Contracts == 0) != tc.compact {
					t.Fatalf("query %s point %d: %+v", tc.query, i, p)
				}
			}
		}
	}
}

func TestOptionsBTCComparison(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Minute).Add(-49 * time.Hour)
	g := -.1
	p := domain.OptionGammaPoint{Symbol: "BTCUSDT", Source: "deribit", Time: start, Gamma: &g, Contracts: 80, State: "partial", USDCContracts: 10}
	if err := st.SaveOptionGamma(ctx, p); err != nil {
		t.Fatal(err)
	}
	last := start.Add(48 * time.Hour)
	var cs []domain.Candle
	for _, at := range []time.Time{start, last} {
		for sym, price := range map[string]float64{"BTCUSDT": 92000, "ETHUSDT": 3000} {
			cs = append(cs, domain.Candle{Exchange: "binance", Symbol: sym, Time: at, Open: price, Close: price + 1, High: price + 2, Low: price - 2})
		}
	}
	if err := st.UpsertCandles(ctx, cs); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query string
		count int
	}{
		{"", 0}, {"&btc_price=1", 2}, {"&btc_price=1&compact=1", 2},
		{"&btc_price=1&compact=1&since=" + strconv.FormatInt(last.UnixMilli(), 10), 1},
	} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/options?hours=72"+tc.query, nil))
		var packet struct {
			Data struct {
				Opens [][2]float64 `json:"btc_opens"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &packet); err != nil || w.Code != 200 || len(packet.Data.Opens) != tc.count {
			t.Fatalf("%s: status %d, err %v, prices %v", tc.query, w.Code, err, packet.Data.Opens)
		}
		if tc.count > 0 && packet.Data.Opens[tc.count-1] != [2]float64{float64(last.UnixMilli()), 92000} {
			t.Fatal(packet.Data.Opens)
		}
		if tc.count == 2 && strings.Contains(tc.query, "compact") && (!strings.Contains(w.Body.String(), `"invalid":true`) || !strings.Contains(w.Body.String(), `"usdc_contracts":10`)) {
			t.Fatal("compact history lost sample quality")
		}
	}
}

func TestOptionsAssetFollowsServerCadence(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	w := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/options.js", nil))
	body := w.Body.String()
	// The chart and the poller must adopt the cadence the API reports instead of
	// a different hardcoded cadence, otherwise the copy and the data drift apart.
	for _, marker := range []string{"cadence(data.refresh_seconds)", "let cadenceSeconds = 60", "cadenceSeconds=data.refresh_seconds", "scheduleRefresh()", "setInterval(() => { if (!document.hidden && !controller) load(true); }, next)"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("options asset lost %q", marker)
		}
	}
	if strings.Contains(body, "每分钟更新") || strings.Contains(body, "},60000)") {
		t.Fatal("options asset still hardcodes a one minute refresh")
	}
	w = httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/options", nil))
	if !strings.Contains(w.Body.String(), "后台每分钟采集，页面每分钟刷新") || !strings.Contains(w.Body.String(), "完整的 1 分钟采样") || !strings.Contains(w.Body.String(), "超过 4 分钟没有新数据") || !strings.Contains(w.Body.String(), "最长保留 365 天") || !strings.Contains(w.Body.String(), `max="8760"`) || strings.Contains(w.Body.String(), "整点和半点的值") {
		t.Fatal("options page copy does not describe one year of minute samples")
	}
}

func TestOptionsAuthenticationAndSubpath(t *testing.T) {
	hash, err := authn.HashPassword("test-options-password")
	if err != nil {
		t.Fatal(err)
	}
	srv, st := testService(t, config.Config{BasePath: "/liquidation/", AuthUsername: "fixture", AuthPasswordHash: hash}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	// Nginx strips the external base path before forwarding requests.
	for _, path := range []string{"/options", "/api/v1/options", "/api/v1/options/history?symbol=BTCUSDT", "/api/v1/options/gamma-cross", "/api/v1/options/binance-gex"} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		want := 401
		if strings.HasSuffix(path, "/options") && !strings.Contains(path, "api/") {
			want = 200
			if !strings.Contains(w.Body.String(), "password") {
				t.Fatal("page bypassed login")
			}
		}
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}

func TestOptionDecisionHistoryEndpoint(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	minute := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
	d := domain.OptionDecision{Symbol: "BTCUSDT", Minute: minute, AsOf: minute.Add(50 * time.Second), EvaluatedAt: minute.Add(51 * time.Second), Action: "wait", Insights: domain.OptionInsights{Plan: domain.OptionPlan{State: "incomplete"}}}
	if err := st.SaveOptionDecision(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/options/history?"+query, nil))
		return w
	}
	for _, q := range []string{"", "symbol=SOLUSDT", "symbol=BTCUSDT&from=invalid", "symbol=BTCUSDT&from=2025-01-01T00:00:00Z&to=2025-01-02T00:00:01Z"} {
		if w := get(q); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	for _, q := range []string{"symbol=btcusdt", "symbol=BTCUSDT&from=" + minute.Format(time.RFC3339) + "&to=" + minute.Add(time.Minute).Format(time.RFC3339)} {
		w := get(q)
		var packet struct {
			Data []domain.OptionHistoryEntry `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &packet); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || len(packet.Data) != 1 || packet.Data[0].Action != "wait" || packet.Data[0].Chain != nil || packet.Data[0].Insights.Plan.State != "incomplete" {
			t.Fatal(err, w.Body.String())
		}
	}
	if w := get("symbol=ETHUSDT"); w.Code != 200 || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Fatal(w.Body.String())
	}
}

func TestOptionChangesByEvaluationTime(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	start := time.Date(2026, 12, 30, 15, 58, 0, 0, time.UTC)
	save := func(symbol string, offset int, reason string) {
		t.Helper()
		slot := start.Add(time.Duration(offset) * time.Minute)
		plan := domain.OptionPlan{State: reason}
		if reason == "up" || reason == "down" {
			plan = domain.OptionPlan{State: "confirmed", Deribit: "aligned", Price: domain.OptionPriceSetup{State: "held", Direction: reason, Level: 1, VolumeOK: true}}
		}
		d := domain.OptionDecision{Symbol: symbol, Minute: slot, AsOf: slot.Add(50 * time.Second), EvaluatedAt: slot.Add(52 * time.Second), Action: plan.Action(), Insights: domain.OptionInsights{Plan: plan}}
		if err := st.SaveOptionDecision(context.Background(), d); err != nil {
			t.Fatal(err)
		}
	}
	for i, state := range []string{"up", "up", "reversed", "timeout", "down"} {
		save("ETHUSDT", i, state)
	}
	save("ETHUSDT", 7, "range")
	save("BTCUSDT", 2, "down")
	get := func(symbol string, from, to time.Time) domain.OptionChanges {
		t.Helper()
		w := httptest.NewRecorder()
		url := "/api/v1/options/history?view=changes&symbol=" + symbol + "&from=" + from.Format(time.RFC3339) + "&to=" + to.Format(time.RFC3339)
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		var packet struct {
			Data domain.OptionChanges `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &packet); err != nil || w.Code != 200 || strings.Contains(w.Body.String(), "insights") {
			t.Fatal(err, w.Body.String())
		}
		return packet.Data
	}
	end := start.Add(8 * time.Minute)
	h := get("ETHUSDT", start, end)
	e := h.Events
	if len(e) != 4 || e[0].Previous != "" || e[0].Action != "long" || !h.FirstAt.Equal(start.Add(52*time.Second)) ||
		e[1].Previous != "long" || e[1].Action != "wait" || e[1].State != "reversed" || !e[1].EvaluatedAt.Equal(start.Add(172*time.Second)) ||
		e[2].Previous != "wait" || e[2].Action != "short" || e[2].Deribit != "aligned" ||
		e[3].Previous != "" || e[3].GapMinutes != 2 || !h.LastAt.Equal(e[3].EvaluatedAt) {
		t.Fatal(h)
	}
	// The prior slot establishes the transition. Exclude the exact end instant.
	window := get("ETHUSDT", e[1].EvaluatedAt, e[2].EvaluatedAt)
	if len(window.Events) != 1 || window.Events[0].Previous != "long" || !window.LastAt.Equal(start.Add(232*time.Second)) {
		t.Fatal(window)
	}
	if same := get("ETHUSDT", start.Add(time.Minute), start.Add(2*time.Minute)); len(same.Events) != 0 || same.LastAt.IsZero() || same.LastAction != "long" {
		t.Fatal(same)
	}
	if btc := get("BTCUSDT", start, end); len(btc.Events) != 1 || btc.Events[0].Action != "short" {
		t.Fatal(btc)
	}
	if empty := get("BTCUSDT", end, end.Add(time.Hour)); empty.Events == nil || len(empty.Events) > 0 || !empty.LastAt.IsZero() {
		t.Fatal(empty)
	}
}
