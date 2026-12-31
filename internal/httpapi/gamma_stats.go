package httpapi

import (
	_ "embed"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/gammastats"
)

//go:embed gamma-stats.html
var gammaStatsHTML []byte

//go:embed gamma-stats.css
var gammaStatsCSS []byte

//go:embed gamma-stats.js
var gammaStatsJS []byte

func (s *Server) gammaStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src, dst := q.Get("source"), q.Get("target")
	if src == "" {
		src = "BTC"
	}
	if dst == "" {
		dst = src
	}
	h := 60
	if q.Has("horizon") {
		h, _ = strconv.Atoi(q.Get("horizon"))
	}
	coin := func(x string) bool { return x == "BTC" || x == "ETH" }
	if !coin(src) || !coin(dst) || !slices.Contains(gammastats.Horizons[:], h) {
		problem(w, 400, errors.New("invalid asset or horizon"))
		return
	}
	const maxDays = domain.OptionGammaRetentionDays
	now := time.Now().UTC().Truncate(time.Minute)
	to := now
	from := to.AddDate(0, 0, -30)
	if q.Has("hours") {
		hours, err := strconv.Atoi(q.Get("hours"))
		if err != nil || !slices.Contains([]int{1, 4, 12, 24, 48}, hours) || q.Has("days") || q.Has("from") || q.Has("to") {
			problem(w, 400, errors.New("invalid hours"))
			return
		}
		from = to.Add(-time.Duration(hours) * time.Hour)
	} else if q.Has("from") || q.Has("to") {
		zone := time.FixedZone("UTC+8", 8*3600)
		y, m, d := now.In(zone).Date()
		earliest := time.Date(y, m, d-maxDays, 0, 0, 0, 0, zone)
		a, e1 := time.ParseInLocation(time.DateOnly, q.Get("from"), zone)
		b, e2 := time.ParseInLocation(time.DateOnly, q.Get("to"), zone)
		if q.Has("days") || e1 != nil || e2 != nil || a.Before(earliest) || a.After(b) || b.After(now) || !a.Before(now) || b.Sub(a) >= maxDays*24*time.Hour {
			problem(w, 400, errors.New("invalid dates"))
			return
		}
		from = a.UTC()
		if end := b.AddDate(0, 0, 1).UTC(); end.Before(to) {
			to = end
		}
	} else if q.Has("days") {
		d, err := strconv.Atoi(q.Get("days"))
		if err != nil || d < 1 || d > maxDays {
			problem(w, 400, errors.New("invalid days"))
			return
		}
		from = to.AddDate(0, 0, -d)
	}
	report, err := s.svc.GammaStatistics(r.Context(), src, dst, from, to, h)
	if err != nil {
		problem(w, 503, errors.New("gamma statistics unavailable"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}
