package httpapi

import (
	_ "embed"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"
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
