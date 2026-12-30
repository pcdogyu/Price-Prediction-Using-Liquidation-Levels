package httpapi

import (
	"context"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGEXQuery(t *testing.T) {
	srv, st := testService(t, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	start := time.Now().Truncate(time.Minute).Add(-48 * time.Hour).UnixMilli()
	flow := 1.
	if err := st.SaveGEX(context.Background(), domain.GEXMinute{Symbol: "BTCUSDT", Start: start, OI: &flow}, domain.GEXBaseline{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    string
		code int
	}{{"hours=48&interval=1m", 200}, {"hours=8760&interval=1m", 200}, {"hours=0", 400}, {"interval=2h", 400}, {"metric=unknown", 400}, {"symbols=BTCUSDT,BTCUSDT", 400}, {"sign=bad", 400}, {"from_ms=1", 400}, {"metric=trade&sign=call_put&interval=1h", 200}} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/options/binance-gex?"+tc.q, nil))
		if w.Code != tc.code {
			t.Fatal(tc.q, w.Code)
		}
		if strings.HasPrefix(tc.q, "hours=8760") && (!strings.Contains(w.Body.String(), `"next_ms"`) || !strings.Contains(w.Body.String(), `"value":1`)) {
			t.Fatal("missing pagination or sample")
		}
	}
}
