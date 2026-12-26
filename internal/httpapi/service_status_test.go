package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/observability"
)

func TestServiceStatusPageAndAPI(t *testing.T) {
	logger, logStore, err := observability.New(filepath.Join(t.TempDir(), "application.log"), 7)
	if err != nil {
		t.Fatal(err)
	}
	defer logStore.Close()

	logger.Info("market poll cycle complete", "symbols", 2, "success", 2, "failed", 0, "elapsed", "120ms")
	logger.Warn("market info cycle complete", "symbols", 2, "success", 1, "failed", 1, "elapsed", "220ms")
	logger.Info("scheduled CoinGlass capture saved", "responses", 2)
	for i := 0; i < 25; i++ {
		logger.Info("background task trace", "sequence", i)
	}

	cfg := config.Config{BasePath: "/liquidation/", MarketPollInterval: 3 * time.Minute, MarketInfoInterval: 2 * time.Minute, CoinGlassCaptureInterval: 15 * time.Minute}
	srv, st := testService(t, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), logStore)
	defer st.Close()
	nextCapture := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
	srv.setCoinGlassSchedule(cfg.CoinGlassCaptureInterval, nextCapture)

	page := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/serviceStatus", nil))
	pageBody := page.Body.String()
	serviceMenu := strings.Index(pageBody, `href="/liquidation/serviceStatus"`)
	exchangeMenu := strings.Index(pageBody, `href="/liquidation/system">交易所信息`)
	if page.Code != http.StatusOK || serviceMenu < 0 || exchangeMenu < 0 || serviceMenu >= exchangeMenu || !strings.Contains(pageBody, "/liquidation/assets/service-status.js") || !strings.Contains(pageBody, `id="service-actions-head"`) || !strings.Contains(pageBody, "最近 20 条日志") {
		t.Fatalf("service status page status=%d menu=%d exchange=%d body=%s", page.Code, serviceMenu, exchangeMenu, pageBody)
	}

	response := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/service-status", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("service status API status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Tasks           []serviceTaskStatus   `json:"tasks"`
		LatestLog       []observability.Entry `json:"latest_logs"`
		CanTriggerTasks bool                  `json:"can_trigger_tasks"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]serviceTaskStatus, len(body.Tasks))
	for _, task := range body.Tasks {
		byID[task.ID] = task
	}
	if task := byID["market-poll"]; task.Status != "success" || task.Schedule != "每 3 分钟" || task.LastRunAt == nil || task.LatestLog == nil {
		t.Fatalf("market poll status=%+v", task)
	}
	if task := byID["market-info"]; task.Status != "partial" || task.LatestLog == nil {
		t.Fatalf("market info status=%+v", task)
	}
	if task := byID["coinglass-capture"]; task.Status != "success" || task.Schedule != "每 15 分钟" || task.NextRunAt == nil || !task.NextRunAt.Equal(nextCapture) {
		t.Fatalf("CoinGlass status=%+v, want next capture %s", task, nextCapture)
	}
	if !body.CanTriggerTasks {
		t.Fatal("manual task triggers should be available when authentication is disabled")
	}
	if len(body.LatestLog) != 20 || body.LatestLog[0].Message != "background task trace" || body.LatestLog[0].Fields["sequence"] != float64(24) {
		t.Fatalf("latest logs=%+v", body.LatestLog)
	}

	unknownTask := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(unknownTask, httptest.NewRequest(http.MethodPost, "/api/v1/service-status/tasks/not-a-task", nil))
	if unknownTask.Code != http.StatusNotFound {
		t.Fatalf("unknown service task status=%d body=%s", unknownTask.Code, unknownTask.Body.String())
	}

	asset := httptest.NewRecorder()
	srv.http.Handler.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/assets/service-status.css", nil))
	if asset.Code != http.StatusOK || !strings.Contains(asset.Body.String(), "service-state-success") {
		t.Fatalf("service status CSS status=%d body=%s", asset.Code, asset.Body.String())
	}
}

func TestServiceTaskOutcomeTreatsDeferredArchivesAsPartial(t *testing.T) {
	entry := observability.Entry{Level: "WARN", Fields: map[string]any{"failed": float64(0), "ready": false, "deferred_latest_day": true}}
	if got := serviceTaskOutcome(entry); got != "partial" {
		t.Fatalf("deferred archive task status=%q, want partial", got)
	}
}

func TestCoinGlassTaskCountsFreshMaps(t *testing.T) {
	for fresh, want := range []string{"failed", "partial", "partial", "success"} {
		entry := observability.Entry{Level: "INFO", Fields: map[string]any{"fresh_binance_maps": float64(fresh)}}
		if got := serviceTaskOutcome(entry); got != want {
			t.Fatalf("%d fresh maps: got %s, want %s", fresh, got, want)
		}
	}
}
