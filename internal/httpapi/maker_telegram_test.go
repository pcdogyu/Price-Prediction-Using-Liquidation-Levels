package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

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
	var checks, sends atomic.Int32
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot1:" + secret + "/getMe":
			checks.Add(1)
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
	if checks.Load() != 2 || sends.Load() != 2 || request("GET", "", 200) != active {
		t.Fatal("unexpected test calls or subscription changes")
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
