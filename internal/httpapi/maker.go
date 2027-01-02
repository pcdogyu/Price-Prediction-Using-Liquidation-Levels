package httpapi

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

//go:embed maker.html
var makerHTML []byte

//go:embed maker.js
var makerJS []byte

//go:embed maker.css
var makerCSS []byte

func (s *Server) maker(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	now := time.Now().UTC().Truncate(time.Minute)
	at := now
	if q.Has("at") {
		n, err := strconv.ParseInt(q.Get("at"), 10, 64)
		at = time.UnixMilli(n).UTC()
		if err != nil || n%60000 != 0 || at.After(now) || at.Before(now.AddDate(0, 0, -365)) {
			problem(w, 400, errors.New("invalid cutoff"))
			return
		}
	}
	span := int64(1440)
	if q.Has("span") {
		span, _ = strconv.ParseInt(q.Get("span"), 10, 64)
	}
	if !slices.Contains([]int64{60, 240, 1440, 4320, 10080, 20160, 43200}, span) {
		problem(w, 400, errors.New("invalid span"))
		return
	}
	report, err := s.svc.Maker(r.Context(), at, span)
	if err != nil {
		problem(w, 503, errors.New("maker data unavailable"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}

func (s *Server) makerTelegram(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := s.unifiedUser(r)
	if !ok || user == "" {
		problem(w, 401, errors.New("请先登录"))
		return
	}
	ctx := r.Context()
	var err error
	switch r.Method {
	case http.MethodGet:
		if preview := r.URL.Query().Get("preview"); preview == "text" || preview == "trend" || preview == "alert" {
			symbol := r.URL.Query().Get("symbol")
			if (symbol != "" || preview == "alert") && symbol != "BTCUSDT" && symbol != "ETHUSDT" {
				problem(w, 400, errors.New("无效的币对"))
				return
			}
			if preview == "alert" {
				message, _, err := s.svc.MakerCrossPreview(ctx, symbol)
				if err != nil && message == "" {
					problem(w, 503, errors.New("暂无可用的穿越记录"))
					return
				}
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = io.WriteString(w, message)
				return
			}
			message, photo := s.svc.MakerTelegramPreview(ctx, time.Now(), symbol, preview == "trend")
			if preview == "text" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = io.WriteString(w, message)
			} else if len(photo) > 0 {
				w.Header().Set("Content-Type", "image/png")
				_, _ = w.Write(photo)
			} else {
				problem(w, 503, errors.New("暂无可用的 24 小时趋势图"))
			}
			return
		}
	case http.MethodPost:
		var in struct {
			Token     string `json:"token"`
			ChatID    string `json:"chat_id"`
			Test      string `json:"test"`
			UseAlerts bool   `json:"use_alerts"`
		}
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if kind != "application/json" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			problem(w, 400, app.ErrMakerSettings)
			return
		}
		if in.UseAlerts {
			if in.Test != "" || in.Token != "" || in.ChatID != "" {
				problem(w, 400, app.ErrMakerSettings)
				return
			}
			err = s.svc.UseAlertTelegramForMaker(ctx, user)
		} else if in.Test == "" {
			err = s.svc.SaveMakerTelegram(ctx, user, in.Token, in.ChatID)
		} else {
			err = s.svc.TestMakerTelegram(ctx, user, in.Test, in.Token, in.ChatID)
			if err == nil {
				writeJSON(w, 200, map[string]bool{"ok": true})
				return
			}
		}
	case http.MethodDelete:
		err = s.svc.DeleteMakerTelegram(ctx, user)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		w.WriteHeader(405)
		return
	}
	switch err {
	case app.ErrMakerSettings, app.ErrMakerTokenMissing, app.ErrMakerAlertChannel:
		problem(w, 400, err)
		return
	case app.ErrMakerBotTest, app.ErrMakerChatTest, app.ErrMakerPartialTest:
		problem(w, http.StatusBadGateway, err)
		return
	case nil:
		v, readErr := s.svc.MakerTelegram(ctx, user)
		if readErr == nil {
			writeJSON(w, 200, struct {
				store.MakerSubscription
				HasToken bool `json:"has_token"`
			}{v, len(v.Sealed) > 0})
			return
		}
	}
	problem(w, 503, errors.New("通知设置暂时不可用"))
}
