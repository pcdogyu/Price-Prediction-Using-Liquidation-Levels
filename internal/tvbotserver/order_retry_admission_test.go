package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	tvbotbinance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	tvbotstorage "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
	tvbottrading "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

func TestOrderRetryRechecksBinanceEntryAdmission(t *testing.T) {
	for _, test := range []struct {
		name         string
		sourceCode   string
		pending      string
		positions    string
		dryRun       bool
		lookupFails  bool
		wantStatus   int
		wantReason   string
		wantResponse string
	}{
		{name: "stale submitted entry no longer blocks", sourceCode: "pyramid_waiting_for_position", wantStatus: 202, wantResponse: "accepted"},
		{name: "pending pyramid retry after settlement", sourceCode: "pyramid_order_pending", wantStatus: 202, wantResponse: "accepted"},
		{name: "live order still blocks", sourceCode: "pyramid_waiting_for_position", pending: `[{"symbol":"BTCUSDT","orderId":123}]`, wantStatus: 202, wantReason: "pyramid_waiting_for_position", wantResponse: "ignored"},
		{name: "failed retry also respects live order", pending: `[{"symbol":"BTCUSDT","orderId":123}]`, wantStatus: 202, wantReason: "pyramid_waiting_for_position", wantResponse: "ignored"},
		{name: "live position rechecks favorable price", sourceCode: "pyramid_waiting_for_position", positions: `[{"symbol":"BTCUSDT","positionAmt":"0.01","entryPrice":"50000","marginAsset":"USDT"}]`, wantStatus: 202, wantReason: "pyramid_price_not_favorable", wantResponse: "ignored"},
		{name: "exchange error fails closed", sourceCode: "pyramid_waiting_for_position", lookupFails: true, wantStatus: 503},
		{name: "preview does not execute", sourceCode: "pyramid_waiting_for_position", dryRun: true, wantStatus: 200, wantResponse: "ready"},
		{name: "blocked preview does not record", sourceCode: "pyramid_waiting_for_position", dryRun: true, pending: `[{"symbol":"BTCUSDT","orderId":123}]`, wantStatus: 200, wantReason: "pyramid_waiting_for_position", wantResponse: "ignored"},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := newTestServer(t)
			var pendingChecks atomic.Int32
			exchange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/fapi/v1/ticker/bookTicker":
					_, _ = w.Write([]byte(`{"symbol":"BTCUSDT","bidPrice":"49999","askPrice":"50001"}`))
				case "/fapi/v3/balance":
					_, _ = w.Write([]byte(`[{"asset":"USDT","balance":"10000"}]`))
				case "/fapi/v3/positionRisk":
					positions := test.positions
					if positions == "" {
						positions = "[]"
					}
					_, _ = w.Write([]byte(positions))
				case "/fapi/v1/openOrders":
					pendingChecks.Add(1)
					if test.lookupFails {
						http.Error(w, `{"code":-1000,"msg":"unavailable"}`, http.StatusBadGateway)
						return
					}
					pending := test.pending
					if pending == "" {
						pending = "[]"
					}
					_, _ = w.Write([]byte(pending))
				default:
					http.Error(w, "unexpected exchange request", http.StatusNotFound)
				}
			}))
			defer exchange.Close()
			credentials, err := tvbotbinance.NewCredentialStore("", tvbotbinance.Credentials{APIKey: "test-key", SecretKey: "test-secret"})
			if err != nil {
				t.Fatal(err)
			}
			srv.BinanceCredentials = credentials
			srv.BinanceHTTPClient = exchange.Client()
			cfg := srv.ConfigStore.Get()
			cfg.Trading.TargetExchange = tvbottrading.ExchangeBinance
			cfg.Trading.Env = tvbotconfig.EnvDemo
			cfg.Trading.BinanceDemoBaseURL = exchange.URL
			cfg.Trading.PyramidOrder.Enabled = true
			srv.ConfigStore = tvbotconfig.NewStore("", cfg)
			signal := validSignal(t, srv)
			signal.TargetExchange = tvbottrading.ExchangeBinance
			signal.TradeEnv = tvbottrading.TradeEnvDemo
			signal.APIID = tvbotbinance.DefaultCredentialID
			signal.Coinpair = "BTCUSDT"
			signal.PositionEffect = tvbottrading.PositionEffectOpen
			signal.PositionSide = tvbottrading.PositionSideLong
			signal.RawJSON = `{"condition":"aggressive_liquidation_signal","source":"liquidation_alert"}`
			oldTime := srv.now().Add(-24 * time.Hour)
			old, _, err := srv.Orders.RecordAccepted(signal, "historical-submitted", oldTime)
			if err != nil {
				t.Fatal(err)
			}
			if err := srv.Orders.MarkSubmitted(old.SignalID, tvbottrading.OrderResult{OrdID: "old-filled-order"}, oldTime); err != nil {
				t.Fatal(err)
			}
			var source tvbotstorage.OrderRecord
			if test.sourceCode == "" {
				source, _, err = srv.Orders.RecordAccepted(signal, "failed-source", oldTime.Add(time.Second))
				if err == nil {
					err = srv.Orders.MarkFailed(source.SignalID, errors.New("seed failure"), oldTime)
				}
			} else {
				source, err = srv.Orders.RecordIgnoredReason(signal, test.sourceCode, "seed ignored", oldTime)
			}
			if err != nil {
				t.Fatal(err)
			}
			stateKey := tvbotstorage.PyramidStateKey{TargetExchange: signal.TargetExchange, TradeEnv: signal.TradeEnv, APIID: signal.APIID, Coinpair: "BTCUSDT", PositionSide: signal.PositionSide}
			if err := srv.Orders.UpsertPyramidState(tvbotstorage.PyramidState{TargetExchange: stateKey.TargetExchange, TradeEnv: stateKey.TradeEnv, APIID: stateKey.APIID, Coinpair: stateKey.Coinpair, PositionSide: stateKey.PositionSide, Level: 1, UpdatedAt: oldTime}); err != nil {
				t.Fatal(err)
			}
			before := srv.Orders.List(100)
			target := "/tvbot/orders/" + source.SignalID + "/retry"
			if test.dryRun {
				target += "?dry_run=true"
			}
			req := httptest.NewRequest(http.MethodPost, target, nil)
			req.SetBasicAuth("admin", "Admin123")
			rr := httptest.NewRecorder()
			srv.ServeHTTP(rr, req)
			if rr.Code != test.wantStatus {
				t.Fatalf("retry status=%d want=%d body=%s", rr.Code, test.wantStatus, rr.Body.String())
			}
			if pendingChecks.Load() != 1 {
				t.Fatalf("expected live pending order check, got %d", pendingChecks.Load())
			}
			var resp struct {
				Status   string `json:"status"`
				Reason   string `json:"reason"`
				SignalID string `json:"signal_id"`
				RetryOf  string `json:"retry_of"`
				DryRun   bool   `json:"dry_run"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if !test.lookupFails && (resp.Status != test.wantResponse || resp.Reason != test.wantReason || resp.RetryOf != source.SignalID || resp.DryRun != test.dryRun) {
				t.Fatalf("unexpected retry response: %#v", resp)
			}
			if test.wantResponse == "accepted" {
				select {
				case got := <-srv.Executor.(fakeExecutor).calls:
					if !got.PyramidEnabled || got.PyramidLevel != 0 || got.Price.Value != 50000 || got.Amount.Value != signal.Amount.Value || got.APIID != signal.APIID {
						t.Fatalf("retry lost settings or first entry semantics: %#v", got)
					}
				case <-time.After(time.Second):
					t.Fatal("cleared pending state did not reach executor")
				}
				waitOrderStatus(t, srv.Orders, resp.SignalID, tvbotstorage.StatusSubmitted)
				// A second retry must see the first accepted/submitted retry.
				again := httptest.NewRecorder()
				srv.ServeHTTP(again, req.Clone(req.Context()))
				var second map[string]any
				if err := json.Unmarshal(again.Body.Bytes(), &second); err != nil {
					t.Fatal(err)
				}
				if again.Code != http.StatusAccepted || second["reason"] != "pyramid_waiting_for_position" {
					t.Fatalf("repeat retry not blocked: %d %s", again.Code, again.Body.String())
				}
			} else {
				select {
				case <-srv.Executor.(fakeExecutor).calls:
					t.Fatal("blocked or preview retry reached executor")
				default:
				}
			}
			if test.dryRun {
				if !reflect.DeepEqual(before, srv.Orders.List(100)) {
					t.Fatal("preview changed order history")
				}
				if state, found, err := srv.Orders.GetPyramidState(stateKey); err != nil || !found || state.Level != 1 {
					t.Fatalf("preview changed pyramid state: %#v found=%v err=%v", state, found, err)
				}
			}
		})
	}
}

func TestOrderHistoryRetryEligibilityMatchesHandler(t *testing.T) {
	srv := newTestServer(t)
	signal := validSignal(t, srv)
	signal.PositionEffect = tvbottrading.PositionEffectOpen
	want := map[string]bool{}
	for _, code := range []string{"pyramid_waiting_for_position", "pyramid_order_pending", "coinpair_filtered", "unsafe_reason"} {
		record, err := srv.Orders.RecordIgnoredReason(signal, code, "seed", srv.now())
		if err != nil {
			t.Fatal(err)
		}
		want[record.SignalID] = code != "unsafe_reason"
	}
	req := httptest.NewRequest(http.MethodGet, "/tvbot/orders", nil)
	req.SetBasicAuth("admin", "Admin123")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	var response struct {
		Orders []orderHistoryRecord `json:"orders"`
	}
	if rr.Code != http.StatusOK {
		t.Fatalf("history status=%d body=%s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Orders) != len(want) {
		t.Fatalf("history count=%d", len(response.Orders))
	}
	for _, order := range response.Orders {
		if order.CanRetry != want[order.SignalID] || order.CanRetry != orderCanRetry(order.OrderRecord) {
			t.Fatalf("incorrect history retry eligibility: %#v", order)
		}
	}
}
