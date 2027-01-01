package httpapi

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/gammastats"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

//go:embed gamma-stats.html
var gammaStatsHTML []byte

//go:embed gamma-stats.css
var gammaStatsCSS []byte

//go:embed gamma-stats.js
var gammaStatsJS []byte

func gammaDates(from, to string, now time.Time) (time.Time, time.Time, bool) {
	const maxDays = domain.OptionGammaRetentionDays
	zone := time.FixedZone("UTC+8", 8*3600)
	y, m, d := now.In(zone).Date()
	earliest := time.Date(y, m, d-maxDays, 0, 0, 0, 0, zone)
	a, e1 := time.ParseInLocation(time.DateOnly, from, zone)
	b, e2 := time.ParseInLocation(time.DateOnly, to, zone)
	valid := e1 == nil && e2 == nil && !a.Before(earliest) && !a.After(b) && !b.After(now) && a.Before(now) && b.Sub(a) < maxDays*24*time.Hour
	return a, b, valid
}

func validGammaPeriod(p store.UserGammaPreferences, now time.Time) bool {
	switch p.Period {
	case "1h", "4h", "12h", "24h", "48h", "7d", "14d", "21d", "30d", "60d", "90d", "180d", "365d":
		return p.From == "" && p.To == ""
	case "custom":
		_, _, ok := gammaDates(p.From, p.To, now)
		return ok
	}
	return false
}

func (s *Server) userGammaPreferences(w http.ResponseWriter, r *http.Request) {
	username, ok := s.unifiedUser(r)
	if !ok || username == "" {
		problem(w, http.StatusUnauthorized, errors.New("authentication required"))
		return
	}
	if s.userStore == nil {
		problem(w, http.StatusServiceUnavailable, errors.New("user preference store is not configured"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var p store.UserGammaPreferences
	now := time.Now().UTC().Truncate(time.Minute)
	switch r.Method {
	case http.MethodGet:
		var err error
		p, err = s.userStore.LoadUserGammaPreferences(r.Context(), username)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, errors.New("cannot load gamma preferences"))
			return
		}
		if p.Mode == "" {
			p.Mode = "ETH"
		}
		if p.Direction == "" {
			p.Direction = "BTC"
		}
		// A custom date can age out without invalidating the user's asset choice.
		if !validGammaPeriod(p, now) {
			p.Period, p.From, p.To = "24h", "", ""
		}
	case http.MethodPut:
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF ||
			(p.Mode != "ETH" && p.Mode != "BTC" && p.Mode != "dual") ||
			(p.Direction != "ETH" && p.Direction != "BTC") || !validGammaPeriod(p, now) {
			problem(w, http.StatusBadRequest, errors.New("invalid gamma preferences"))
			return
		}
		if err := s.userStore.SaveUserGammaPreferences(r.Context(), username, p); err != nil {
			problem(w, http.StatusServiceUnavailable, errors.New("cannot save gamma preferences"))
			return
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		problem(w, http.StatusMethodNotAllowed, errors.New("gamma preferences only accept GET and PUT"))
		return
	}
	writeJSON(w, http.StatusOK, p)
}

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
		a, b, valid := gammaDates(q.Get("from"), q.Get("to"), now)
		if q.Has("days") || !valid {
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
