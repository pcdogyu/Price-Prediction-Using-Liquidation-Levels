package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	storage "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
)

func testQuantGlassImbalance(direction string) float64 {
	return map[string]float64{"up": .15, "down": -.15}[direction]
}

func testQuantGlassPositiveGamma(context.Context, string) GammaSnapshot {
	return GammaSnapshot{State: "ok", Value: new(0.2)}
}

func TestQuantGlassSubmitsOneMinimumOrFullClosePerSlot(t *testing.T) {
	srv := newTestServer(t)
	srv.GammaProvider = testQuantGlassPositiveGamma
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return true, nil }
	var mu sync.Mutex
	position := "0"
	entryPrice := "120"
	var orders []url.Values
	leverageRequests := 0
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo":
			fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"0.001","stepSize":"0.001"},{"filterType":"MARKET_LOT_SIZE","minQty":"0.01","stepSize":"0.01","maxQty":"10"},{"filterType":"MIN_NOTIONAL","notional":"10"}]}]}`)
		case "/fapi/v1/premiumIndex":
			fmt.Fprint(w, `{"markPrice":"120"}`)
		case "/fapi/v1/positionSide/dual":
			fmt.Fprint(w, `{"dualSidePosition":false}`)
		case "/fapi/v1/openOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v3/positionRisk":
			fmt.Fprintf(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":%q,"entryPrice":%q}]`, position, entryPrice)
		case "/fapi/v1/leverage":
			if r.Method != http.MethodPost || r.ParseForm() != nil || r.Form.Get("leverage") != "5" {
				t.Error("incorrect leverage request")
			}
			leverageRequests++
			fmt.Fprint(w, `{"symbol":"BTCUSDT","leverage":5}`)
		case "/fapi/v1/order":
			if r.Method != http.MethodPost || r.ParseForm() != nil {
				t.Error("expected a market order POST")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			orders = append(orders, cloneValues(r.Form))
			fmt.Fprintf(w, `{"orderId":%d,"status":"FILLED"}`, len(orders))
		default:
			t.Errorf("unexpected Binance path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer broker.Close()
	settings := config.QuantGlassConfig{Symbol: "BTCUSDT", OpenEnabled: true, CloseEnabled: true, Leverage: 5}
	cfg := srv.ConfigStore.Get()
	cfg.Trading.QuantGlass = settings
	cfg.Trading.TargetExchange, cfg.Trading.TargetTradeEnv, cfg.Trading.TargetAPIID = "binance", "demo", "main"
	cfg.Trading.BinanceDemoBaseURL = broker.URL
	cfg.Trading.MaxOpenCoinpairs = 0
	srv.ConfigStore = config.NewStore("", cfg)
	srv.BinanceHTTPClient = broker.Client()
	if _, err := srv.BinanceCredentials.UpdateAccount(binance.CredentialAccountUpdate{
		ID: "main", Active: true, Credentials: binance.Credentials{APIKey: "test-key", SecretKey: "test-only"},
	}); err != nil {
		t.Fatal(err)
	}
	slot := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	now := slot
	srv.Now = func() time.Time { return now }
	srv.QuantGlassLiquidationProvider = nil
	if status, _ := srv.ExecuteQuantGlass(context.Background(), settings, .15, 120, slot); status != "failed" {
		t.Fatalf("missing liquidation source: %s", status)
	}
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) {
		return false, fmt.Errorf("database unavailable")
	}
	if status, _ := srv.ExecuteQuantGlass(context.Background(), settings, .15, 120, slot); status != "failed" {
		t.Fatalf("liquidation source failure: %s", status)
	}
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return false, nil }
	if status, _ := srv.ExecuteQuantGlass(context.Background(), settings, .15, 120, slot); status != "skipped" {
		t.Fatalf("missing qualifying liquidation: %s", status)
	}
	for i, step := range []struct{ position, direction, outcome string }{
		{"0", "up", "submitted"},    // Open long at the rounded exchange minimum.
		{"0.09", "up", "submitted"}, // A fresh slot can add to the same side.
		{"0.18", "up", "submitted"},
		{"0.27", "up", "submitted"},
		{"0.36", "up", "submitted"},
		{"0.45", "up", "submitted"},
		{"0.54", "up", "skipped"},        // The sixth addition exceeds the limit.
		{"0.18", "down", "submitted"},    // Close the entire opposing position.
		{"0.02", "down", "submitted"},    // Close the entire remaining opposing position.
		{"0", "down", "submitted"},       // A later slot can open short.
		{"-0.09", "down", "submitted"},   // Short positions can also be increased.
		{"-0.09", "balanced", "skipped"}, // Balanced data cannot place an order.
		{"-0.18", "up", "submitted"},     // Close short before reversing.
		{"0", "up", "submitted"},         // A new long resets its earlier count.
		{"0.09", "up", "submitted"},      // The new long can add again.
	} {
		mu.Lock()
		position = step.position
		entryPrice = "120"
		if (i >= 1 && i <= 6) || i == 14 {
			entryPrice = "122"
		}
		if i == 10 {
			entryPrice = "118"
		}
		mu.Unlock()
		slotTime := slot.Add(time.Duration(i) * 10 * time.Minute)
		now = slotTime
		srv.QuantGlassLiquidationProvider = func(_ context.Context, symbol, side string, at time.Time) (bool, error) {
			expected := "long"
			if step.direction == "down" {
				expected = "short"
			}
			if symbol != "BTCUSDT" || side != expected || !at.Equal(now) {
				t.Fatalf("wrong liquidation query: %s %s %v", symbol, side, at)
			}
			return true, nil
		}
		if i == 7 || i == 8 || i == 12 {
			srv.QuantGlassLiquidationProvider = nil // Closing must not depend on liquidation availability.
		}
		if i == 7 || i == 12 {
			// Equal POC is insufficient, and the comparison uses the position
			// being closed rather than the new signal direction.
			srv.QuantGlassPOCProvider = func(context.Context, string) (float64, bool, error) { return 120, true, nil }
			if status, _ := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(step.direction), 120, slotTime); status != "skipped" {
				t.Fatalf("equal POC must block close: %s", status)
			}
			wrong, right := 121.0, 119.0
			if i == 12 {
				wrong, right = right, wrong
			}
			srv.QuantGlassPOCProvider = func(context.Context, string) (float64, bool, error) { return wrong, true, nil }
			if status, _ := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(step.direction), 120, slotTime); status != "skipped" {
				t.Fatalf("wrong side of POC must block close: %s", status)
			}
			srv.QuantGlassPOCProvider = func(context.Context, string) (float64, bool, error) { return right, true, nil }
		} else if i == 8 {
			srv.QuantGlassPOCProvider = func(context.Context, string) (float64, bool, error) { return 0, false, fmt.Errorf("offline") }
		} else {
			srv.QuantGlassPOCProvider = nil
		}
		status, reason := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(step.direction), 120, slotTime)
		if status != step.outcome {
			t.Fatalf("slot %d: %s: %s", i, status, reason)
		}
		if status == "submitted" {
			status, _ = srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(step.direction), 120, slotTime)
			if status != "skipped" {
				t.Fatalf("duplicate slot %d: %s", i, status)
			}
		}
	}
	mu.Lock()
	position = "0"
	mu.Unlock()
	if status, reason := srv.ExecuteQuantGlass(context.Background(), settings, .15, 119, slot.Add(2*time.Hour)); status != "skipped" || reason != "Binance mark price moved more than 0.25% from the CoinGlass snapshot" {
		t.Fatalf("excessive price drift: %s: %s", status, reason)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(orders) != 13 {
		t.Fatalf("expected thirteen market orders, got %d", len(orders))
	}
	if leverageRequests != 10 {
		t.Fatalf("expected leverage changes for ten entries only, got %d", leverageRequests)
	}
	for i, expected := range []struct{ side, quantity, reduceOnly string }{
		{"BUY", "0.09", ""}, {"BUY", "0.09", ""}, {"BUY", "0.09", ""}, {"BUY", "0.09", ""}, {"BUY", "0.09", ""}, {"BUY", "0.09", ""}, {"SELL", "0.18", "true"}, {"SELL", "0.02", "true"}, {"SELL", "0.09", ""}, {"SELL", "0.09", ""}, {"BUY", "0.18", "true"}, {"BUY", "0.09", ""}, {"BUY", "0.09", ""},
	} {
		order := orders[i]
		if order.Get("type") != "MARKET" || order.Get("side") != expected.side || order.Get("quantity") != expected.quantity || order.Get("reduceOnly") != expected.reduceOnly || order.Get("newClientOrderId") == "" {
			t.Errorf("slot %d: unexpected request fields", i)
		}
	}
}

func TestQuantGlassConfirmationPositionChange(t *testing.T) {
	srv := newTestServer(t)
	srv.GammaProvider = testQuantGlassPositiveGamma
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return true, nil }
	dbPath := filepath.Join(t.TempDir(), "orders.db")
	store, err := storage.NewSQLiteOrderStore(dbPath, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.Orders = store
	t.Cleanup(func() { _ = srv.Orders.Close() })
	var version int64 = 1000
	var submissions int
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo":
			fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"0.001","stepSize":"0.001"},{"filterType":"MARKET_LOT_SIZE","minQty":"0.01","stepSize":"0.01","maxQty":"10"},{"filterType":"MIN_NOTIONAL","notional":"10"}]}]}`)
		case "/fapi/v1/premiumIndex":
			fmt.Fprint(w, `{"markPrice":"120"}`)
		case "/fapi/v1/positionSide/dual":
			fmt.Fprint(w, `{"dualSidePosition":false}`)
		case "/fapi/v1/openOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v3/positionRisk":
			fmt.Fprintf(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":"0.1","updateTime":%d}]`, version)
		case "/fapi/v1/order":
			submissions++
			fmt.Fprintf(w, `{"orderId":%d,"status":"FILLED"}`, submissions)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer broker.Close()
	settings := config.QuantGlassConfig{Symbol: "BTCUSDT", OpenEnabled: true, CloseEnabled: true, ConfirmationMode: "consecutive", ConfirmationCount: 2}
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
	slot := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	now := slot
	srv.Now = func() time.Time { return now }
	check := func(want string) {
		t.Helper()
		got, reason := srv.ExecuteQuantGlass(context.Background(), settings, -.15, 120, now)
		if got != want {
			t.Fatalf("got %s (%s), want %s", got, reason, want)
		}
	}
	check("skipped")
	if err := srv.Orders.Close(); err != nil {
		t.Fatal(err)
	}
	srv.Orders, err = storage.NewSQLiteOrderStore(dbPath, "")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	check("submitted")
	version = 2000
	now = now.Add(10 * time.Minute)
	check("skipped")
	now = now.Add(10 * time.Minute)
	check("submitted")
	version = 0
	now = now.Add(10 * time.Minute)
	check("skipped")
	// A new position or addition restarts the waiting period. Only strong
	// reverse signals after that period can start a confirmation sequence.
	settings.MinCloseImbalancePercent, settings.CloseDelayMinutes = 25, 20
	cfg.Trading.QuantGlass = settings
	srv.ConfigStore = config.NewStore("", cfg)
	verify := func(imbalance float64, want string, contains string) {
		t.Helper()
		got, reason := srv.ExecuteQuantGlass(context.Background(), settings, imbalance, 120, now)
		if got != want || !strings.Contains(reason, contains) {
			t.Fatalf("at %s: got %s (%s), want %s containing %q", now, got, reason, want, contains)
		}
		now = now.Add(10 * time.Minute)
	}
	now = now.Add(10 * time.Minute)
	version = now.Add(-10 * time.Minute).UnixMilli()
	verify(-.4, "skipped", "deferred")
	verify(-.25, "skipped", "1/2")
	verify(-.249, "skipped", "imbalance")
	verify(-.4, "skipped", "1/2")
	verify(-.25, "submitted", "")
	settings.ConfirmationMode = "cumulative"
	cfg.Trading.QuantGlass = settings
	srv.ConfigStore = config.NewStore("", cfg)
	version = now.Add(-20 * time.Minute).UnixMilli()
	verify(-.26, "skipped", "1/2")
	verify(-.19, "skipped", "imbalance")
	verify(-.28, "submitted", "")
	settings.ConfirmationCount = 1
	cfg.Trading.QuantGlass = settings
	srv.ConfigStore = config.NewStore("", cfg)
	version = 0
	verify(-.4, "skipped", "identity unavailable")
	version = now.Add(-10 * time.Minute).UnixMilli()
	verify(-.4, "skipped", "deferred")
	verify(-.25, "submitted", "")
	if submissions != 5 {
		t.Fatalf("submissions = %d", submissions)
	}
}

func TestQuantGlassSOLEntryIntervalAndLimit(t *testing.T) {
	srv := newTestServer(t)
	srv.GammaProvider = testQuantGlassPositiveGamma
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return true, nil }
	position := "0"
	var submissions int
	var requests []url.Values
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo":
			fmt.Fprint(w, `{"symbols":[{"symbol":"SOLUSDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"0.001","stepSize":"0.001"},{"filterType":"MARKET_LOT_SIZE","minQty":"0.01","stepSize":"0.01","maxQty":"10"},{"filterType":"MIN_NOTIONAL","notional":"10"}]}]}`)
		case "/fapi/v1/premiumIndex":
			fmt.Fprint(w, `{"markPrice":"120"}`)
		case "/fapi/v1/positionSide/dual":
			fmt.Fprint(w, `{"dualSidePosition":false}`)
		case "/fapi/v1/openOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v3/positionRisk":
			fmt.Fprintf(w, `[{"symbol":"SOLUSDT","positionSide":"BOTH","positionAmt":%q,"entryPrice":"122"}]`, position)
		case "/fapi/v1/order":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			requests = append(requests, cloneValues(r.Form))
			submissions++
			fmt.Fprintf(w, `{"orderId":%d,"status":"FILLED"}`, submissions)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer broker.Close()
	settings := config.QuantGlassConfig{Symbol: "SOLUSDT", OpenEnabled: true, CloseEnabled: true, MaxEntries: 2, EntryIntervalMinutes: 20}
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
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	check := func(direction, want string) {
		t.Helper()
		got, reason := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(direction), 120, now)
		if got != want {
			t.Fatalf("got %s (%s), want %s", got, reason, want)
		}
	}
	check("up", "submitted")
	position = "0.09"
	now = now.Add(10 * time.Minute)
	check("up", "skipped")
	now = now.Add(10 * time.Minute)
	check("up", "submitted")
	position = "0.18"
	now = now.Add(10 * time.Minute)
	check("down", "submitted")
	now = now.Add(10 * time.Minute)
	check("up", "skipped")
	if submissions != 3 {
		t.Fatalf("submissions = %d", submissions)
	}
	for i, req := range requests {
		if req.Get("symbol") != "SOLUSDT" || req.Get("type") != "MARKET" {
			t.Fatalf("unexpected SOL order %d", i)
		}
		if i == 2 && (req.Get("side") != "SELL" || req.Get("reduceOnly") != "true" || req.Get("quantity") != "0.18") {
			t.Fatal("SOL long close did not reduce the full position")
		}
	}
}

func TestQuantGlassEntryConfirmationPersistsAndResets(t *testing.T) {
	srv := newTestServer(t)
	srv.GammaProvider = testQuantGlassPositiveGamma
	srv.QuantGlassLiquidationProvider = func(context.Context, string, string, time.Time) (bool, error) { return true, nil }
	dbPath := filepath.Join(t.TempDir(), "entries.db")
	store, err := storage.NewSQLiteOrderStore(dbPath, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.Orders = store
	t.Cleanup(func() { _ = srv.Orders.Close() })
	position := "0"
	submissions := 0
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/exchangeInfo":
			fmt.Fprint(w, `{"symbols":[{"symbol":"BTCUSDT","status":"TRADING","filters":[{"filterType":"LOT_SIZE","minQty":"0.001","stepSize":"0.001"},{"filterType":"MARKET_LOT_SIZE","minQty":"0.01","stepSize":"0.01","maxQty":"10"},{"filterType":"MIN_NOTIONAL","notional":"10"}]}]}`)
		case "/fapi/v1/premiumIndex":
			fmt.Fprint(w, `{"markPrice":"120"}`)
		case "/fapi/v1/positionSide/dual":
			fmt.Fprint(w, `{"dualSidePosition":false}`)
		case "/fapi/v1/openOrders", "/fapi/v1/userTrades":
			fmt.Fprint(w, `[]`)
		case "/fapi/v3/positionRisk":
			fmt.Fprintf(w, `[{"symbol":"BTCUSDT","positionSide":"BOTH","positionAmt":%q}]`, position)
		case "/fapi/v1/order":
			submissions++
			fmt.Fprintf(w, `{"orderId":%d,"status":"FILLED"}`, submissions)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer broker.Close()
	settings := config.QuantGlassConfig{Symbol: "BTCUSDT", OpenEnabled: true, CloseEnabled: true, EntryConfirmationCount: 3}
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
	now := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)
	srv.Now = func() time.Time { return now }
	check := func(direction, want string) {
		t.Helper()
		got, reason := srv.ExecuteQuantGlass(context.Background(), settings, testQuantGlassImbalance(direction), 120, now)
		if got != want {
			t.Fatalf("%s: got %s (%s), want %s", now, got, reason, want)
		}
	}
	check("up", "skipped")
	if err := srv.Orders.Close(); err != nil {
		t.Fatal(err)
	}
	srv.Orders, err = storage.NewSQLiteOrderStore(dbPath, "")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Minute)
	check("up", "skipped")
	now = now.Add(10 * time.Minute)
	check("up", "submitted")
	position = "0.09"
	now = now.Add(10 * time.Minute)
	check("up", "skipped")
	now = now.Add(20 * time.Minute)
	check("up", "skipped") // missing slot breaks the sequence
	now = now.Add(10 * time.Minute)
	check("down", "submitted") // close is immediate
	position = "0"
	now = now.Add(10 * time.Minute)
	check("down", "skipped")
	now = now.Add(10 * time.Minute)
	check("down", "submitted") // close signal was first confirmation
	if submissions != 3 {
		t.Fatalf("submissions = %d", submissions)
	}
}
