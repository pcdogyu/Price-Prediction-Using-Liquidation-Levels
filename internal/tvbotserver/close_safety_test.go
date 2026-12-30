package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	config "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	okx "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotokx"
	storage "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
	trading "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

func TestLifecyclePollSkipsClosesAndPreservesReentry(t *testing.T) {
	s := newTestServer(t)
	var logs bytes.Buffer
	s.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	now := time.Now().UTC()
	entry := storage.OrderRecord{SignalID: "child", Status: storage.StatusSubmitted, TargetExchange: trading.ExchangeBinance, UpdatedAt: now, Result: trading.OrderResult{InstID: "ETHUSDT", OrdID: "11"}}
	if _, err := s.Orders.UpsertTradeLifecycleFromOrder(entry, "parent", 2, now); err != nil {
		t.Fatal(err)
	}
	close1, close2 := entry, entry
	close1.SignalID, close1.PositionEffect = "exit", " CLOSE "
	close2.SignalID, close2.Result.PositionEffect, close2.Status = "legacy", "close", storage.StatusPartial
	for i := 1; i < 3; i++ {
		if err := s.ensureRecentBinanceTradeLifecyclesFromOrders(config.Default(), now.Add(time.Duration(i)*time.Minute), time.Hour, []storage.OrderRecord{entry, close1, close2}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(logs.String(), "level=WARN") || strings.Count(logs.String(), "exits=2") != 2 {
		t.Fatal("unexpected lifecycle warning")
	}
	for _, id := range []string{"exit", "legacy"} {
		if _, found, err := s.Orders.FindTradeLifecycle(id); err != nil || found {
			t.Fatal("exit was treated as an entry")
		}
	}
	got, found, err := s.Orders.FindTradeLifecycle("child")
	if err != nil || !found || got.ReentryCount != 2 || got.ReentryOfLifecycleID != "parent" || !got.UpdatedAt.Equal(now) {
		t.Fatal("poll rewrote entry metadata")
	}
	entry.Result.OrdID = "12"
	if _, err := s.Orders.UpsertTradeLifecycleFromOrder(entry, "", 0, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.Orders.FindTradeLifecycle("child")
	if err != nil || got.ReentryCount != 2 || len(got.EntryOrderIDs) != 1 || got.EntryOrderIDs[0] != "12" {
		t.Fatal("changed evidence lost")
	}
}

func TestBinanceReversalStopsOldCloseAndOrphanSweep(t *testing.T) {
	var writes atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
			http.Error(w, "unexpected write", 400)
			return
		}
		switch r.URL.Path {
		case "/fapi/v3/positionRisk":
			io.WriteString(w, `[{"symbol":"ETHUSDT","positionSide":"BOTH","positionAmt":"-2","entryPrice":"100"}]`)
		case "/fapi/v1/openOrders":
			io.WriteString(w, `[{"symbol":"ETHUSDT","orderId":12}]`)
		case "/fapi/v1/openAlgoOrders":
			io.WriteString(w, `[]`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.Error(w, "unexpected", 400)
		}
	}))
	defer h.Close()
	c := binance.Client{BaseURL: h.URL, HTTPClient: h.Client(), Credentials: binance.Credentials{APIKey: t.Name(), SecretKey: t.Name()}}
	old := okx.Position{InstID: "ETHUSDT", PosSide: "net", Pos: "2"}
	active := positionCloseOrder{Position: old, Ack: okx.OrderAck{OrdID: "11"}}
	if _, err := refreshBinanceClosePosition(t.Context(), c, old); !errors.Is(err, errPositionNotOpen) {
		t.Fatal("reversal followed")
	}
	if _, closed, err := refreshBinanceLimitPositionClose(c, active); err != nil || !closed {
		t.Fatal("old close still active")
	}
	if err := fallbackBinanceMarketPositionClose(c, active); err != nil {
		t.Fatal(err)
	}
	if _, _, ready, err := cancelOrphanBinanceOrders(t.Context(), c, nil); err != nil || !ready {
		t.Fatal("snapshot failed")
	}
	if writes.Load() != 0 {
		t.Fatal("modified orders for reversed position")
	}
}

func TestBinanceIncompleteSnapshotNeverCancels(t *testing.T) {
	var writes atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		if r.URL.Path == "/fapi/v1/openOrders" {
			io.WriteString(w, `[{"symbol":"ETHUSDT","orderId":12}]`)
			return
		}
		<-r.Context().Done()
	}))
	defer h.Close()
	c := binance.Client{BaseURL: h.URL, HTTPClient: h.Client(), Credentials: binance.Credentials{APIKey: t.Name(), SecretKey: t.Name()}}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, _, ready, err := cancelOrphanBinanceOrders(ctx, c, nil); err == nil || ready || writes.Load() != 0 {
		t.Fatal("partial account snapshot was used")
	}
}

func TestUnsupportedOKXHasNoTradingOrAccountRoutes(t *testing.T) {
	s := newTestServer(t)
	s.DisableOKX = true
	cfg := s.ConfigStore.Get()
	cfg.Trading.TargetExchange = "okx"
	s.ConfigStore = config.NewStore("", cfg)
	if s.primaryExchangeForConfig(cfg) != "" || s.requirePrimaryExchange(cfg, "okx") == nil || s.requirePrimaryExchange(cfg, "binance") == nil || s.exchangeOrderSyncDue() {
		t.Fatal("legacy OKX target still active or redirected")
	}
	if _, err := s.exchangeOrderTarget(); !errors.Is(err, errNoExchangeTarget) {
		t.Fatal("empty target accepted")
	}
	for _, tc := range []struct {
		route, body string
		handler     http.HandlerFunc
	}{
		{"/tvbot/api-keys?exchange=okx", "", s.handleAPIKeys},
		{"/tvbot/api-keys", `{"exchange":"okx"}`, s.handleAPIKeys},
		{"/tvbot/api-keys/test", `{"exchange":"okx"}`, s.handleAPIKeyTest},
		{"/tvbot/templates", `{"target_exchange":"okx"}`, s.handleTemplates},
		{"/tvbot/check-exchange", `{"exchange":"okx"}`, s.handleCheckOKX},
	} {
		method := "POST"
		if tc.body == "" {
			method = "GET"
		} else if tc.route == "/tvbot/api-keys" {
			method = "PUT"
		}
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest(method, tc.route, strings.NewReader(tc.body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "unsupported_exchange") {
			t.Errorf("%s: %d", tc.route, w.Code)
		}
	}
}
