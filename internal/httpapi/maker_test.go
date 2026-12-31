package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestMakerReport(t *testing.T) {
	srv, st := testService(t, config.Config{BasePath: "/liquidation/"}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer st.Close()
	end := time.Now().Truncate(time.Minute).Add(-time.Minute).UnixMilli()
	for i := 1; i <= 6; i++ {
		v := float64(i)
		m := domain.GEXMinute{Symbol: "BTCUSDT", Start: end - int64(i)*60000, Close: &v, OI: &v, Call: &v, Put: &v, Premium: &domain.Premium{Buy: 4, Sell: 2, Calls: 1, Puts: 3}}
		if err := st.SaveGEX(context.Background(), m, domain.GEXBaseline{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/assets/maker.css", "/assets/maker.js", "/api/v1/market-maker?at=" + strconv.FormatInt(end, 10) + "&span=60", "/api/v1/market-maker?span=23", "/api/v1/market-maker?at=-100"} {
		w := httptest.NewRecorder()
		srv.http.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if strings.Contains(path, "span=23") || strings.Contains(path, "at=-100") {
			if w.Code != 400 {
				t.Fatal(w.Code)
			}
			continue
		}
		if w.Code != 200 {
			t.Fatal(path, w.Code)
		}
		if !strings.Contains(path, "span=60") {
			continue
		}
		var r app.MakerReport
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Assets) != 2 || len(r.Assets[0].Windows) != 10 || len(r.Assets[1].Bars) != 60 {
			t.Fatal("missing series")
		}
		b, e := r.Assets[0], r.Assets[1]
		f := b.Windows[0]
		if b.Coin != "BTC" || e.Coin != "ETH" || *f.Premium != 10 || *f.Change != -5 || *f.VolumePCR != 3 || *f.Trade != 30 || *f.Position != 15 || e.Windows[0].Premium != nil || b.Windows[1].Premium != nil || b.Windows[1].Coverage != 6 {
			t.Fatal(f)
		}
	}
}
