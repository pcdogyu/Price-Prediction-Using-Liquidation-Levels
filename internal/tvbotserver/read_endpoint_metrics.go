package server

import (
	"net/http"
	"strings"
	"time"
)

const slowTVBotReadEndpointThreshold = time.Second

type tvbotReadMetricResponseWriter struct {
	http.ResponseWriter
	startedAt    time.Time
	statusCode   int
	responseSize int
	staleData    bool
}

func (w *tvbotReadMetricResponseWriter) WriteHeader(statusCode int) {
	if w.statusCode != 0 {
		return
	}
	w.statusCode = statusCode
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *tvbotReadMetricResponseWriter) Write(p []byte) (int, error) {
	if w.statusCode == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.responseSize += n
	return n, err
}

func (w *tvbotReadMetricResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) trackTVBotReadEndpoint(w http.ResponseWriter, r *http.Request, endpoint string) (*tvbotReadMetricResponseWriter, func()) {
	metricWriter := &tvbotReadMetricResponseWriter{
		ResponseWriter: w,
		startedAt:      time.Now(),
	}
	return metricWriter, func() {
		if s.Logger == nil {
			return
		}
		statusCode := metricWriter.statusCode
		if statusCode == 0 {
			statusCode = http.StatusOK
		}
		duration := time.Since(metricWriter.startedAt)
		if duration < slowTVBotReadEndpointThreshold && statusCode < http.StatusBadRequest {
			return
		}
		attrs := []any{
			"endpoint", endpoint,
			"duration_ms", duration.Milliseconds(),
			"http_status", statusCode,
			"response_bytes", metricWriter.responseSize,
			"stale_data", metricWriter.staleData,
			"refresh_requested", strings.EqualFold(r.URL.Query().Get("refresh"), "true"),
		}
		if exchange := strings.TrimSpace(r.URL.Query().Get("exchange")); exchange != "" {
			attrs = append(attrs, "exchange", exchange)
		}
		if env := strings.TrimSpace(r.URL.Query().Get("env")); env != "" {
			attrs = append(attrs, "env", env)
		}
		if statusCode >= http.StatusBadRequest {
			s.Logger.Warn("TVBot read endpoint slow or failed", attrs...)
			return
		}
		s.Logger.Info("TVBot read endpoint slow", attrs...)
	}
}
