package httpapi

import (
	"context"
	"crypto/rand"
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
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/gammastats"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestGammaPreferencesPerUser(t *testing.T) {
	password := rand.Text()
	hash, err := authn.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	srv, st := testService(t, config.Config{AuthUsername: "alice", AuthPasswordHash: hash}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	ctx := context.Background()
	if err := st.CreateAuthUser(ctx, "bob", hash, "user"); err != nil {
		t.Fatal(err)
	}
	if err := srv.auth.ReloadUsers(ctx); err != nil {
		t.Fatal(err)
	}
	login := func(user string) string {
		t.Helper()
		token, _, err := srv.auth.Login("127.0.0.1", user, password)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	request := func(token, method, body string, status int) store.UserGammaPreferences {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/user/gamma-preferences", strings.NewReader(body))
		if token != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		}
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s status=%d want=%d", method, w.Code, status)
		}
		var p store.UserGammaPreferences
		if status == 200 && (w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &p) != nil) {
			t.Fatal("missing cache protection or invalid preferences")
		}
		return p
	}
	request("", "GET", "", 401)
	alice, bob := login("alice"), login("bob")
	defaults := store.UserGammaPreferences{Mode: "ETH", Direction: "BTC", Period: "24h"}
	if p := request(alice, "GET", "", 200); p != defaults {
		t.Fatal(p)
	}
	saved := request(alice, "PUT", `{"mode":"BTC","direction":"ETH","period":"4h"}`, 200)
	if saved.Mode != "BTC" || saved.Period != "4h" || request(bob, "GET", "", 200) != defaults {
		t.Fatal("preferences not isolated")
	}
	for _, body := range []string{
		`{"mode":"BTC","direction":"BTC","period":"4h","username":"bob"}`,
		`{"mode":"DOGE","direction":"BTC","period":"24h"}`,
		`{"mode":"ETH","direction":"BTC","period":"2h"}`,
		`{"mode":"ETH","direction":"BTC","period":"custom","from":"2000-01-01","to":"2000-01-02"}`,
	} {
		request(alice, "PUT", body, 400)
	}
	if request(login("alice"), "GET", "", 200) != saved {
		t.Fatal("saved selection changed across sessions")
	}
	yesterday := time.Now().UTC().Add(-24 * time.Hour).Format(time.DateOnly)
	custom := store.UserGammaPreferences{Mode: "dual", Direction: "ETH", Period: "custom", From: yesterday, To: yesterday}
	body, _ := json.Marshal(custom)
	request(bob, "PUT", string(body), 200)
	if request(bob, "GET", "", 200) != custom {
		t.Fatal("custom range not restored")
	}
	custom.From, custom.To = "2000-01-01", "2000-01-02"
	if err := st.SaveUserGammaPreferences(ctx, "bob", custom); err != nil {
		t.Fatal(err)
	}
	if p := request(bob, "GET", "", 200); p != (store.UserGammaPreferences{Mode: "dual", Direction: "ETH", Period: "24h"}) {
		t.Fatalf("expired dates did not fall back independently: %+v", p)
	}
}

func TestGammaStatsMenuAndQuery(t *testing.T) {
	old := []adminMenuItem{{Key: "custom"}, {Key: "options"}, {Key: "system-info"}}
	items, changed := ensureAdminMenuItems(old)
	if !changed || len(items) != 5 || items[3] != makerMenuItem || items[2] != gammaStatsMenuItem || items[0].Key != "custom" {
		t.Fatal(items)
	}
	if _, again := ensureAdminMenuItems(items); again {
		t.Fatal("menu not idempotent")
	}
	srv, st := testService(t, config.Config{BasePath: "/liquidation/"}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status {
			t.Fatalf("%s status %d", path, w.Code)
		}
		return w.Body.String()
	}
	for _, path := range []string{"/options", "/gamma-stats", "/market-maker", "/alerts"} {
		doc := get(path, 200)
		i := strings.Index(doc, `href="/liquidation/options"`)
		j := strings.Index(doc, `href="/liquidation/gamma-stats"`)
		k := strings.Index(doc, `href="/liquidation/market-maker"`)
		if i < 0 || j <= i || k <= j || strings.Count(doc[j:k], "<a ") != 1 || strings.Count(doc[i:j], "<a ") != 1 {
			t.Fatal("menu order", path, i, j)
		}
	}
	for _, ext := range []string{"js", "css"} {
		get("/assets/gamma-stats."+ext, 200)
	}
	const api = "/api/v1/gamma-stats?"
	zone := time.FixedZone("UTC+8", 8*3600)
	y, m, d := time.Now().In(zone).Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, zone)
	dates := func(start, end int) string {
		return "from=" + today.AddDate(0, 0, -start).Format(time.DateOnly) + "&to=" + today.AddDate(0, 0, -end).Format(time.DateOnly)
	}
	for _, q := range []string{
		"days=0", "days=366", dates(365, 0), dates(366, 366), "source=DOGE", "target=ALL", "horizon=2", "from=bad", "from=2000-01-01&to=2000-02-02",
		"hours=0", "hours=bad", "hours=49", "hours=12&days=7", "hours=4&from=2026-12-24", "hours=4&to=2026-12-25",
	} {
		get(api+q, 400)
	}
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Minute).Add(-30 * time.Minute)
	g := .3
	oldSample := start.AddDate(0, 0, -300)
	if err := st.SaveOptionGamma(ctx, domain.OptionGammaPoint{Source: "deribit", Contracts: 80, Symbol: "ETHUSDT", Time: oldSample, ObservedAt: oldSample.Add(10 * time.Second), Gamma: &g, State: "ok"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"days=365", dates(365, 1)} {
		var r gammastats.Report
		body := get(api+"source=ETH&"+q, 200)
		if err := json.Unmarshal([]byte(body), &r); err != nil || r.To-r.From != (365*24*time.Hour).Milliseconds() || r.Count != 1 || r.First != oldSample.Add(time.Minute).UnixMilli() {
			t.Fatalf("%s err=%v range=%d..%d count=%d first=%d", q, err, r.From, r.To, r.Count, r.First)
		}
		if strings.HasPrefix(q, "from=") && r.To != today.UnixMilli() {
			t.Fatalf("custom range ended at %d, want Beijing midnight %d", r.To, today.UnixMilli())
		}
	}
	for i := range 22 {
		at := start.Add(time.Duration(i) * time.Minute)
		for _, coin := range []string{"BTCUSDT", "ETHUSDT"} {
			p := domain.OptionGammaPoint{Source: "deribit", Contracts: 80, SelectedContracts: 80, Symbol: coin, Time: at, ObservedAt: at.Add(10 * time.Second), Gamma: &g, State: "ok"}
			if err := st.SaveOptionGamma(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.UpsertCandles(ctx, []domain.Candle{{Exchange: "binance", Symbol: "ETHUSDT", Time: at, Open: 100, High: 101, Low: 99, Close: 101}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, hours := range []int{1, 4, 12, 24, 48} {
		var r gammastats.Report
		body := get(api+"hours="+strconv.Itoa(hours), 200)
		if err := json.Unmarshal([]byte(body), &r); err != nil || r.To-r.From != int64(hours)*time.Hour.Milliseconds() ||
			r.To%time.Minute.Milliseconds() != 0 || r.Horizon != 60 || r.Count != 22 {
			t.Fatalf("hours=%d err=%v range=%d..%d horizon=%d count=%d", hours, err, r.From, r.To, r.Horizon, r.Count)
		}
	}
	for _, q := range []string{"days=7", "from=" + start.Add(8*time.Hour).Format(time.DateOnly) + "&to=" + time.Now().UTC().Add(8*time.Hour).Format(time.DateOnly)} {
		var r gammastats.Report
		body := get(api+"source=BTC&target=ETH&horizon=5&"+q, 200)
		if err := json.Unmarshal([]byte(body), &r); err != nil || r.Base.N != 4 || r.Joint[0].Up != 100 || r.First != start.Add(time.Minute).UnixMilli() {
			t.Fatal(err, r.Base, r.First)
		}
		if len(r.Heat) != 14 || len(r.Matrix) != 14 || len(r.OtherGrids) != 3 ||
			r.Heat[12][0].N != 4 || len(r.Changes) != 9 || r.Matrix[12][5].N != 1 || r.OtherGrids["0.20"].Heat[5][0].N != 4 ||
			len(r.OtherGrids["0.025"].Changes) != 17 || r.OtherGrids["0.025"].Matrix[20][9].N != 1 {
			t.Fatal("missing or inconsistent probability grids")
		}
	}
}
