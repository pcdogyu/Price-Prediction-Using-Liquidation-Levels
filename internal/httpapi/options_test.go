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
