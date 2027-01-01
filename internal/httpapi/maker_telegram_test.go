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
	"testing"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/authn"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
)

func TestMakerTelegramSettings(t *testing.T) {
	b := make([]byte, 24)
	rand.Read(b)
	password := hex.EncodeToString(b)
	hash, err := authn.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DatabasePath: filepath.Join(t.TempDir(), "test.db"), AuthUsername: "owner", AuthPasswordHash: hash, BasePath: "/liquidation/"}
	srv, st := testService(t, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	rand.Read(b)
	secret := hex.EncodeToString(b)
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
	cookie, _, err = srv.auth.Login("127.0.0.1", cfg.AuthUsername, password)
	if err != nil {
		t.Fatal(err)
	}
	request("POST", `{"token":"bad","chat_id":"-42"}`, 400)
	request("POST", `{"token":"1:`+secret+`","chat_id":"-42","user":"other"}`, 400)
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
