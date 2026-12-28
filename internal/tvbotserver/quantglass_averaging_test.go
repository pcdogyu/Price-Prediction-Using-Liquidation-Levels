package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

func TestQuantGlassIndependentAddPriceBoundaries(t *testing.T) {
	q := config.QuantGlassConfig{LongAddDeviationPct: 2, ShortAddDeviationPct: 3}
	for _, tc := range []struct {
		side         string
		price, entry float64
		want         bool
	}{
		{"long", 98, 100, true}, {"long", 98.001, 100, false},
		{"short", 103, 100, true}, {"short", 102.999, 100, false},
		{"long", 1, 0, false}, {"short", 103, 0, false},
	} {
		if got := quantGlassAddPriceMatched(q, tc.side, tc.price, tc.entry); got != tc.want {
			t.Errorf("%+v got %v", tc, got)
		}
	}
	if !quantGlassAddPriceMatched(config.QuantGlassConfig{}, "long", 99, 100) || !quantGlassAddPriceMatched(config.QuantGlassConfig{}, "short", 101, 100) {
		t.Fatal("legacy defaults are not 1%")
	}
}

type quantGlassHedgeBroker struct {
	snapshot    string
	requests    []url.Values
	rejectOrder bool
}

func newQuantGlassHedgeServer(t *testing.T, settings config.QuantGlassConfig) (*Server, *quantGlassHedgeBroker) {
	t.Helper()
	srv := newTestServer(t)
	state := &quantGlassHedgeBroker{snapshot: "[]"}
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo":
			fmt.Fprint(w, `{"symbols":[{"symbol":"ETHUSDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"0.001","stepSize":"0.001"},{"filterType":"MARKET_LOT_SIZE","minQty":"0.01","stepSize":"0.01","maxQty":"10"},{"filterType":"MIN_NOTIONAL","notional":"10"}]}]}`)
		case "/fapi/v1/premiumIndex":
			fmt.Fprint(w, `{"markPrice":"101"}`)
		case "/fapi/v1/positionSide/dual":
			fmt.Fprint(w, `{"dualSidePosition":true}`)
		case "/fapi/v1/openOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v3/positionRisk":
			fmt.Fprint(w, state.snapshot)
		case "/fapi/v1/order":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				return
			}
			state.requests = append(state.requests, cloneValues(r.Form))
			if state.rejectOrder {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"code":-1000,"msg":"test error"}`)
				return
			}
			fmt.Fprintf(w, `{"orderId":%d,"status":"FILLED"}`, len(state.requests))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(broker.Close)
	cfg := srv.ConfigStore.Get()
	cfg.Trading.QuantGlass = settings
	cfg.Trading.TargetExchange, cfg.Trading.TargetTradeEnv, cfg.Trading.TargetAPIID = "binance", "demo", "main"
	cfg.Trading.BinanceDemoBaseURL = broker.URL
	cfg.Trading.MaxOpenCoinpairs = 0
	srv.ConfigStore = config.NewStore("", cfg)
	srv.BinanceHTTPClient = broker.Client()
	if _, err := srv.BinanceCredentials.UpdateAccount(binance.CredentialAccountUpdate{ID: "main", Active: true, Credentials: binance.Credentials{APIKey: "test-key", SecretKey: "test-only"}}); err != nil {
		t.Fatal(err)
	}
	return srv, state
}

func TestQuantGlassIndependentAddAndReverseFallback(t *testing.T) {
	settings := config.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, CloseEnabled: true, EntryConfirmationCount: 3, LongAddDeviationPct: 2, ShortAddDeviationPct: 1}
	srv, broker := newQuantGlassHedgeServer(t, settings)
	srv.GammaProvider = testQuantGlassPositiveGamma
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100"}]`
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	srv.QuantGlassLiquidationProvider = func(_ context.Context, symbol, side string, _ time.Time) (bool, error) {
		if symbol != "ETHUSDT" || side != "short" {
			t.Errorf("unexpected liquidation %s %s", symbol, side)
		}
		return true, nil
	}
	check := func(direction string, ref float64, status, side, positionSide string) {
		t.Helper()
		before := len(broker.requests)
		got, reason := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(direction), ref, now)
		if got != status {
			t.Fatalf("got %s: %s, want %s", got, reason, status)
		}
		if side != "" {
			if len(broker.requests) != before+1 {
				t.Fatalf("expected exactly one order, got %d", len(broker.requests)-before)
			}
			req := broker.requests[len(broker.requests)-1]
			if req.Get("side") != side || req.Get("positionSide") != positionSide {
				t.Fatalf("unexpected order %s %s", req.Get("side"), req.Get("positionSide"))
			}
		} else if len(broker.requests) != before {
			t.Fatal("unexpected order")
		}
		now = now.Add(10 * time.Minute)
	}
	check("", 0, "submitted", "SELL", "SHORT")     // no CoinGlass and no entry confirmation
	check("up", 90, "submitted", "SELL", "SHORT")  // excessive drift does not block add
	check("up", 101, "submitted", "SELL", "SHORT") // add beats valid reverse close
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.3","entryPrice":"100.5"}]`
	check("down", 101, "skipped", "", "")         // updated average prevents add
	check("up", 101, "submitted", "BUY", "SHORT") // close remains possible
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.3","entryPrice":"100"},{"symbol":"ETHUSDT","positionSide":"LONG","positionAmt":"0.2","entryPrice":"110"}]`
	check("", 0, "skipped", "", "")               // both sides prohibit add
	check("up", 101, "submitted", "BUY", "SHORT") // original hedge close
	broker.snapshot = `[{"symbol":"ETHUSDT","positionSide":"SHORT","positionAmt":"-0.1","entryPrice":"100"}]`
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return false, nil }
	check("up", 101, "submitted", "BUY", "SHORT") // failed add filter falls through to reverse close
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return true, nil }
	broker.rejectOrder = true
	check("up", 101, "failed", "SELL", "SHORT") // never close after unconfirmed add order
}
