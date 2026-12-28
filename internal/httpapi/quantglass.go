package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/coinglass"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

type quantGlassRuntime interface {
	QuantGlassSettings(string, *tvbotconfig.QuantGlassConfig) (tvbotconfig.QuantGlassConfig, error)
	QuantGlassActive(context.Context) bool
	RunQuantGlassSlot(context.Context, time.Time, coinglass.Result)
}

func (s *Server) SetQuantGlassRuntime(runtime quantGlassRuntime) {
	s.quantGlass = runtime
}

func (s *Server) quantGlassSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	username, ok := s.menuUsername(r)
	if !ok {
		problem(w, http.StatusUnauthorized, errors.New("请先登录"))
		return
	}
	if s.quantGlass == nil {
		problem(w, http.StatusServiceUnavailable, errors.New("QuantGlass 服务不可用"))
		return
	}
	var in *tvbotconfig.QuantGlassConfig
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if contentType != "application/json" {
			problem(w, http.StatusUnsupportedMediaType, errors.New("请求必须使用 JSON"))
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil || in == nil || decoder.Decode(new(any)) != io.EOF {
			problem(w, http.StatusBadRequest, errors.New("QuantGlass 设置格式不正确"))
			return
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		problem(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	out, err := s.quantGlass.QuantGlassSettings(username, in)
	if err != nil {
		status := http.StatusBadRequest
		if in == nil {
			status = http.StatusServiceUnavailable
		}
		problem(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) startQuantGlassSchedule(ctx context.Context, captureInterval time.Duration) {
	const interval = 10 * time.Minute
	nextSlot := time.Now().UTC().Truncate(interval).Add(interval)
	var captureTicks <-chan time.Time
	var ticker *time.Ticker
	if captureInterval > 0 {
		if captureInterval == interval {
			s.setCoinGlassSchedule(captureInterval, nextSlot)
		} else {
			ticker = time.NewTicker(captureInterval)
			captureTicks = ticker.C
			s.setCoinGlassSchedule(captureInterval, time.Now().Add(captureInterval))
		}
	}
	go func() {
		if ticker != nil {
			defer ticker.Stop()
		}
		timer := time.NewTimer(time.Until(nextSlot))
		defer timer.Stop()
		if captureInterval > 0 {
			s.captureQuantGlassSlot(ctx, time.Time{})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case tick := <-captureTicks:
				s.setCoinGlassSchedule(captureInterval, tick.Add(captureInterval))
				s.captureQuantGlassSlot(ctx, time.Time{})
			case <-timer.C:
				slot := nextSlot
				nextSlot = time.Now().UTC().Truncate(interval).Add(interval)
				timer.Reset(time.Until(nextSlot))
				if captureInterval == interval {
					s.setCoinGlassSchedule(captureInterval, nextSlot)
				}
				if time.Since(slot) < 2*time.Minute && (captureInterval == interval || s.quantGlass.QuantGlassActive(ctx)) {
					s.captureQuantGlassSlot(ctx, slot)
				}
			}
		}
	}()
}

func (s *Server) captureQuantGlassSlot(ctx context.Context, slot time.Time) {
	result, err := s.cg.Capture(ctx)
	// The chart can be using the same persistent CoinGlass browser. Allow a
	// short retry before processing a slot, while never recycling an old map.
	for errors.Is(err, coinglass.ErrBusy) && !slot.IsZero() && time.Since(slot) < 30*time.Second {
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		result, err = s.cg.Capture(ctx)
	}
	if err != nil {
		s.log.Warn("scheduled CoinGlass capture failed", "error", err)
		if !slot.IsZero() && ctx.Err() == nil {
			s.quantGlass.RunQuantGlassSlot(ctx, slot, coinglass.Result{})
		}
		return
	}
	s.log.Info("scheduled CoinGlass capture saved", "file", result.File, "fresh_binance_maps", len(result.FreshBinanceMaps()))
	if !slot.IsZero() {
		s.quantGlass.RunQuantGlassSlot(ctx, slot, result)
	}
}
