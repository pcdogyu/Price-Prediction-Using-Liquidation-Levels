package httpapi

import (
	"fmt"
	"net/http"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/observability"
)

type serviceTaskStatus struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Schedule  string               `json:"schedule"`
	Status    string               `json:"status"`
	LastRunAt *time.Time           `json:"last_run_at,omitempty"`
	LatestLog *observability.Entry `json:"latest_log,omitempty"`
	NextRunAt *time.Time           `json:"next_run_at,omitempty"`
}

func (s *Server) serviceStatus(w http.ResponseWriter, r *http.Request) {
	if s.logs == nil {
		problem(w, http.StatusServiceUnavailable, fmt.Errorf("application log file is not configured"))
		return
	}
	page, err := s.logs.QueryFiltered(20, time.Time{}, "DEBUG", "")
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}
	taskLogs, err := s.logs.QueryRecentMessages(map[string]string{
		"market-poll":       "market poll cycle complete",
		"market-info":       "market info cycle complete",
		"deribit-gamma":     "Deribit Gamma collection cycle complete",
		"coinglass-capture": "scheduled CoinGlass capture",
		"volume-archive":    "volume archive import pass complete",
		"daily-maintenance": "daily database maintenance",
	})
	if err != nil {
		problem(w, http.StatusServiceUnavailable, err)
		return
	}

	now := time.Now().UTC()
	tasks := []serviceTaskStatus{
		newServiceTask("market-poll", "行情轮询", formatServiceInterval(s.cfg.MarketPollInterval, 10*time.Minute), taskLogs),
		newServiceTask("market-info", "市场指标采集", formatServiceInterval(s.cfg.MarketInfoInterval, time.Minute), taskLogs),
		newServiceTask("deribit-gamma", "Deribit Gamma 采集", "每分钟", taskLogs),
		newServiceTask("coinglass-capture", "CoinGlass 自动抓取", formatServiceInterval(s.cfg.CoinGlassCaptureInterval, 10*time.Minute), taskLogs),
		newServiceTask("volume-archive", "成交量历史归档", "启动后运行；每 6 小时及每天 22:00", taskLogs),
		newServiceTask("daily-maintenance", "每日数据维护", "启动时运行；每天 03:30（北京时间）", taskLogs),
	}
	if s.cfg.CoinGlassCaptureInterval <= 0 {
		for i := range tasks {
			if tasks[i].ID == "coinglass-capture" {
				tasks[i].Status = "disabled"
				tasks[i].Schedule = "未启用"
			}
		}
	}
	s.cgScheduleMu.RLock()
	nextCapture := s.cgNext
	s.cgScheduleMu.RUnlock()
	if !nextCapture.IsZero() {
		for i := range tasks {
			if tasks[i].ID == "coinglass-capture" {
				next := nextCapture.UTC()
				tasks[i].NextRunAt = &next
			}
		}
	}

	latest := page.Entries
	if len(latest) > 20 {
		latest = latest[:20]
	}
	sources := s.svc.Health()
	connected := 0
	for _, source := range sources {
		if source.Connected {
			connected++
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at":      now,
		"alive":             true,
		"ready":             s.svc.Ready(r.Context()),
		"connected_sources": connected,
		"total_sources":     len(sources),
		"tasks":             tasks,
		"latest_logs":       latest,
	})
}

func newServiceTask(id, name, schedule string, entries map[string]observability.Entry) serviceTaskStatus {
	task := serviceTaskStatus{ID: id, Name: name, Schedule: schedule, Status: "unknown"}
	if entry, ok := entries[id]; ok {
		entryCopy := entry
		task.LatestLog = &entryCopy
		runAt := entry.Time
		task.LastRunAt = &runAt
		task.Status = serviceTaskOutcome(entry)
	}
	return task
}

func serviceTaskOutcome(entry observability.Entry) string {
	if entry.Level == "ERROR" {
		return "failed"
	}
	if failed, ok := numericField(entry.Fields["failed"]); ok && failed > 0 {
		if succeeded, successOK := numericField(entry.Fields["success"]); successOK && succeeded > 0 {
			return "partial"
		}
		return "failed"
	}
	if ready, ok := entry.Fields["ready"].(bool); ok && !ready {
		return "partial"
	}
	if entry.Level == "WARN" {
		return "failed"
	}
	return "success"
}

func numericField(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	default:
		return 0, false
	}
}

func formatServiceInterval(value, fallback time.Duration) string {
	if value <= 0 {
		value = fallback
	}
	if value%time.Hour == 0 {
		return fmt.Sprintf("每 %d 小时", int(value/time.Hour))
	}
	if value%time.Minute == 0 {
		return fmt.Sprintf("每 %d 分钟", int(value/time.Minute))
	}
	if value%time.Second == 0 {
		return fmt.Sprintf("每 %d 秒", int(value/time.Second))
	}
	return "每 " + value.String()
}
