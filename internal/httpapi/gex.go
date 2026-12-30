package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func parseGEX(r *http.Request, now int64) (app.GEXQuery, error) {
	var q app.GEXQuery
	p := r.URL.Query()
	get := func(k, d string) string {
		if p.Has(k) {
			return p.Get(k)
		}
		return d
	}
	q.Metric = get("metric", "oi")
	q.Sign = get("sign", "taker")
	if q.Metric != "oi" && q.Metric != "trade" && q.Metric != "net" || q.Sign != "taker" && q.Sign != "call_put" {
		return q, fmt.Errorf("invalid metric or sign")
	}
	q.Step = map[string]int64{"1m": 1, "5m": 5, "15m": 15, "30m": 30, "1h": 60}[get("interval", "5m")] * domain.GEXMinuteMS
	if q.Step == 0 {
		return q, fmt.Errorf("invalid interval")
	}
	ss := strings.Split(get("symbols", "BTCUSDT,ETHUSDT"), ",")
	if len(ss) > 2 || (len(ss) == 2 && ss[0] == ss[1]) {
		return q, fmt.Errorf("invalid symbols")
	}
	for _, s := range ss {
		if s != "BTCUSDT" && s != "ETHUSDT" {
			return q, fmt.Errorf("invalid symbol")
		}
	}
	q.Symbols = ss
	if p.Has("from_ms") || p.Has("to_ms") {
		from, a := strconv.ParseInt(p.Get("from_ms"), 10, 64)
		to, b := strconv.ParseInt(p.Get("to_ms"), 10, 64)
		if a != nil || b != nil || p.Has("hours") || from <= 0 || to <= from || to > now+60000 || to-from > domain.OptionGammaMaxHours*3600000 || from < now-(domain.OptionGammaMaxHours+1)*3600000 {
			return q, fmt.Errorf("invalid time window")
		}
		q.From = from
		q.To = to
	} else {
		hours, err := strconv.Atoi(get("hours", "24"))
		if err != nil || hours < 1 || hours > domain.OptionGammaMaxHours {
			return q, fmt.Errorf("invalid hours")
		}
		q.To = now
		q.From = now - int64(hours)*3600000
	}
	return q, nil
}

func (s *Server) binanceGEX(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.cfg.DisableBinanceGEX {
		writeJSON(w, 200, map[string]bool{"disabled": true})
		return
	}
	now := time.Now()
	q, err := parseGEX(r, now.UnixMilli())
	if err != nil {
		problem(w, 400, err)
		return
	}
	data, err := s.svc.GEX(r.Context(), q, now)
	if err != nil {
		problem(w, 503, fmt.Errorf("GEX history unavailable"))
		return
	}
	writeJSON(w, 200, map[string]any{"data": data})
}
