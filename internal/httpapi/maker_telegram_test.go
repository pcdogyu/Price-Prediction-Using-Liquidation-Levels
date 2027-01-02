package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/authn"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestMakerTelegramSettings(t *testing.T) {
	b := make([]byte, 24)
	rand.Read(b)
	password := hex.EncodeToString(b)
	hash, err := authn.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	rand.Read(b)
	secret := hex.EncodeToString(b)
	var checks, sends, photos atomic.Int32
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot1:" + secret + "/getMe":
			checks.Add(1)
		case "/bot1:" + secret + "/sendPhoto":
			n := photos.Add(1)
			file, header, err := r.FormFile("photo")
			if err != nil {
				t.Error("missing attachment")
				w.WriteHeader(400)
				return
			}
			defer file.Close()
			cfg, err := png.DecodeConfig(file)
			caption := r.FormValue("caption")
			symbol, other := "BTCUSDT", "ETHUSDT"
			if n == 2 || n == 5 {
				symbol, other = other, symbol
			}
			if err != nil || cfg.Width != 1280 || cfg.Height != 768 || header.Filename != symbol+"-24h.png" ||
				!strings.HasPrefix(caption, "【测试】"+symbol) || strings.Contains(caption, other) {
				t.Error("invalid group test image or caption")
			}
			if r.FormValue("chat_id") != "-44" && !(r.FormValue("chat_id") == "-46" && symbol == "BTCUSDT") {
				http.Error(w, secret, 403)
				return
			}
		case "/bot1:" + secret + "/sendMessage":
			sends.Add(1)
			if r.FormValue("chat_id") != "-44" || !strings.Contains(r.FormValue("text"), "测试") {
				http.Error(w, secret, 403)
				return
			}
		default:
			http.Error(w, secret, 401)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer bot.Close()
	cfg := config.Config{DatabasePath: filepath.Join(t.TempDir(), "test.db"), AuthUsername: "owner", AuthPasswordHash: hash, BasePath: "/liquidation/", TelegramAPIBase: bot.URL}
	srv, st := testService(t, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	var cookie string
	request := func(method, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/market-maker/telegram", strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "sealed_token") {
			t.Fatalf("unexpected or unredacted response, code %d", w.Code)
		}
		return w.Body.String()
	}
	request("GET", "", 401)
	request("POST", `{"test":"token"}`, 401)
	cookie, _, err = srv.auth.Login("127.0.0.1", cfg.AuthUsername, password)
	if err != nil {
		t.Fatal(err)
	}
	request("POST", `{"use_alerts":true}`, 400)
	if err := st.SaveAlertSettingsForTenant(t.Context(), cfg.AuthUsername, domain.NotificationSettings{TelegramEnabled: true, TelegramToken: "1:" + secret, TelegramChatID: "-44"}); err != nil {
		t.Fatal(err)
	}
	request("POST", `{"use_alerts":true,"chat_id":"-41"}`, 400)
	if got := request("POST", `{"use_alerts":true}`, 200); !strings.Contains(got, `"chat_id":"-44"`) || strings.Contains(got, `"enabled_at":0`) {
		t.Fatal("failed to activate saved channel")
	}
	request("DELETE", "", 200)
	request("POST", `{"token":"bad","chat_id":"-42"}`, 400)
	request("POST", `{"token":"1:`+secret+`","chat_id":"-42","user":"other"}`, 400)
	request("POST", `{}`, 400)
	request("POST", `{"test":"unknown"}`, 400)
	request("POST", `{"test":"chat","chat_id":"-44"}`, 400)
	request("POST", `{"test":"token","token":"1:`+secret+`"}`, 200)
	if !strings.Contains(request("GET", "", 200), `"has_token":false`) {
		t.Fatal("test persisted token")
	}
	draft := request("POST", `{"chat_id":"-42"}`, 200)
	if !strings.Contains(draft, `"enabled_at":0`) || !strings.Contains(draft, `"chat_id":"-42"`) {
		t.Fatal("group-only draft")
	}
	if users, err := st.MakerSubscribers(t.Context(), cfg.AuthUsername); err != nil || len(users) != 0 {
		t.Fatal("incomplete settings must not receive notifications")
	}
	active := request("POST", `{"token":"1:`+secret+`"}`, 200)
	if !strings.Contains(active, `"chat_id":"-42"`) || strings.Contains(active, `"enabled_at":0`) {
		t.Fatal("token must preserve saved group")
	}
	request("POST", `{"test":"token"}`, 200)
	request("POST", `{"test":"token","token":"2:`+secret+`"}`, 502)
	request("POST", `{"test":"chat","chat_id":"-44"}`, 200)
	request("POST", `{"test":"chat","chat_id":"-45"}`, 502)
	if checks.Load() != 2 || sends.Load() != 3 || request("GET", "", 200) != active {
		t.Fatal("unexpected test calls or subscription changes")
	}
	// A single complete GEX observation per five-minute bar suffices to
	// plot the net series even when a symbol has no confirmed crossings.
	for _, sym := range []string{"BTCUSDT", "ETHUSDT"} {
		for i := 1; i <= 6; i++ {
			v := float64(i)
			at := time.Now().UTC().Truncate(time.Minute).Add(-time.Duration(i) * time.Minute)
			if err := st.SaveGEX(t.Context(), domain.GEXMinute{Symbol: sym, Start: at.UnixMilli(), Close: &v}, domain.GEXBaseline{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, kind := range []string{"text", "trend"} {
		r := httptest.NewRequest("GET", "/api/v1/market-maker/telegram?preview="+kind, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), secret) {
			t.Fatal("unexpected preview response")
		}
		if kind == "text" && !strings.Contains(w.Body.String(), "暂无有效的穿越数据") || kind == "trend" && w.Header().Get("Content-Type") != "image/png" {
			t.Fatal("wrong preview type or missing data not indicated")
		}
	}
	if photos.Load() != 0 || sends.Load() != 3 {
		t.Fatal("preview sent a message")
	}
	for symbol, status := range map[string]int{"": 400, "OTHER": 400, "BTCUSDT": 503, "ETHUSDT": 503} {
		r := httptest.NewRequest("GET", "/api/v1/market-maker/telegram?preview=alert&symbol="+symbol, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("live preview %q without a crossing: status %d", symbol, w.Code)
		}
	}
	request("POST", `{"test":"chat","chat_id":"-44"}`, 200)
	request("POST", `{"test":"chat","chat_id":"-45"}`, 502)
	if got := request("POST", `{"test":"chat","chat_id":"-46"}`, 502); !strings.Contains(got, "BTC 测试消息已发送") {
		t.Fatal("partial success should be reported without resending BTC")
	}
	if photos.Load() != 5 || sends.Load() != 5 || request("GET", "", 200) != active {
		t.Fatal("expected separate photos per symbol and text fallback only on failure")
	}
	request("DELETE", "", 200)
	draft = request("POST", `{"token":"1:`+secret+`"}`, 200)
	if !strings.Contains(draft, `"has_token":true`) || !strings.Contains(draft, `"enabled_at":0`) {
		t.Fatal("token-only draft")
	}
	if strings.Contains(request("POST", `{"chat_id":"-42"}`, 200), `"enabled_at":0`) {
		t.Fatal("group must activate saved token")
	}
	request("POST", `{"token":"1:`+secret+`","chat_id":"-42"}`, 200)
	if !strings.Contains(request("GET", "", 200), `"chat_id":"-42"`) {
		t.Fatal("missing group")
	}
	request("POST", `{"chat_id":"-43"}`, 200)
	request("DELETE", "", 200)
	if !strings.Contains(request("GET", "", 200), `"enabled_at":0`) {
		t.Fatal("still enabled")
	}
}
