package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotokx"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

func TestBinanceTradeMonitorPollIntervalHasSixtySecondMinimum(t *testing.T) {
	cfg := config.Default()
	cfg.Trading.FillMonitor.PollIntervalSeconds = 20
	if got := binanceTradeMonitorPollInterval(cfg); got != 60*time.Second {
		t.Fatalf("poll interval = %s, want 60s", got)
	}
	cfg.Trading.FillMonitor.PollIntervalSeconds = 120
	if got := binanceTradeMonitorPollInterval(cfg); got != 120*time.Second {
		t.Fatalf("configured poll interval = %s, want 120s", got)
	}
}

func TestBinanceExitOrderEvidenceCacheIndexesManagedOrdersByFill(t *testing.T) {
	cache := newBinanceExitOrderEvidenceCache([]storage.OrderRecord{
		{
			APIID: "main", TargetExchange: trading.ExchangeBinance, PositionEffect: trading.PositionEffectClose, PositionSide: "LONG",
			Result: trading.OrderResult{APIID: "main", TargetExchange: trading.ExchangeBinance, InstID: "BTCUSDT", OrdID: "9101, 9102"},
		},
		{
			APIID: "other", TargetExchange: trading.ExchangeBinance, PositionEffect: trading.PositionEffectClose,
			Result: trading.OrderResult{APIID: "other", TargetExchange: trading.ExchangeBinance, InstID: "BTCUSDT", OrdID: "9101"},
		},
		{
			APIID: "main", TargetExchange: trading.ExchangeBinance, PositionEffect: "open",
			Result: trading.OrderResult{APIID: "main", TargetExchange: trading.ExchangeBinance, InstID: "BTCUSDT", OrdID: "9103"},
		},
	})

	match, ok := cache.match(storage.BinanceFill{APIID: "main", Symbol: "BTCUSDT", OrderID: "9102"})
	if !ok || !match.managed || match.positionSide != "LONG" {
		t.Fatalf("managed order evidence = %#v, %v", match, ok)
	}
	for _, fill := range []storage.BinanceFill{
		{APIID: "other-account", Symbol: "BTCUSDT", OrderID: "9101"},
		{APIID: "main", Symbol: "ETHUSDT", OrderID: "9101"},
		{APIID: "main", Symbol: "BTCUSDT", OrderID: "9103"},
	} {
		if match, ok := cache.match(fill); ok {
			t.Fatalf("unexpected evidence for fill %#v: %#v", fill, match)
		}
	}
}

type tradeMonitorExecutor struct {
	signals []trading.Signal
}

func (e *tradeMonitorExecutor) ExecuteSignal(ctx context.Context, signal trading.Signal, cfg trading.RuntimeConfig) (trading.OrderResult, error) {
	e.signals = append(e.signals, signal)
	return trading.OrderResult{
		APIID:          signal.APIID,
		TargetExchange: trading.ExchangeBinance,
		InstID:         "BTCUSDT",
		ClOrdID:        "reentry-client",
		OrdID:          "9901",
		OrdType:        "MARKET",
		Leverage:       signal.Leverage,
	}, nil
}

func (e *tradeMonitorExecutor) Check(ctx context.Context, cfg trading.RuntimeConfig) (map[string]any, error) {
	return map[string]any{"ok": true}, nil
}

func TestTradeMonitorStateMachineClassifiesExitFills(t *testing.T) {
	cases := []struct {
		name        string
		realizedPnl string
		wantStatus  string
	}{
		{name: "sl", realizedPnl: "-5.25", wantStatus: storage.TradeLifecycleSLHit},
		{name: "tp", realizedPnl: "7.50", wantStatus: storage.TradeLifecycleTPHit},
		{name: "flat", realizedPnl: "0", wantStatus: storage.TradeLifecycleExited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot.db"), "")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			now := time.Date(2026, 7, 30, 2, 0, 0, 0, time.UTC)
			rec := submitMonitorTestOrder(t, store, now, "9001")
			if _, err := store.UpsertTradeLifecycleFromOrder(rec, "", 0, now); err != nil {
				t.Fatal(err)
			}
			srv := &Server{Orders: store, Now: func() time.Time { return now }}
			cfg := config.Default()
			entry := storage.BinanceFill{
				APIID:       "main",
				Symbol:      "BTCUSDT",
				TradeID:     "entry-" + tc.name,
				OrderID:     "9001",
				Side:        "BUY",
				Price:       "50000",
				Qty:         "0.01",
				RealizedPnl: "0",
				FillTime:    now.UnixMilli(),
			}
			if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, entry, now); err != nil {
				t.Fatal(err)
			}
			seedManagedBinanceExitOrder(t, store, now, "9101")
			exit := storage.BinanceFill{
				APIID:       "main",
				Symbol:      "BTCUSDT",
				TradeID:     "exit-" + tc.name,
				OrderID:     "9101",
				Side:        "SELL",
				Price:       "49500",
				Qty:         "0.01",
				RealizedPnl: tc.realizedPnl,
				FillTime:    now.Add(time.Minute).UnixMilli(),
			}
			if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, exit, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			lifecycle, found, err := store.FindTradeLifecycle(rec.SignalID)
			if err != nil {
				t.Fatal(err)
			}
			if !found || lifecycle.Status != tc.wantStatus {
				t.Fatalf("bad lifecycle found=%v lifecycle=%#v", found, lifecycle)
			}
		})
	}
}

func TestBinanceLossFillCreatesCooldownWithoutBackfill(t *testing.T) {
	srv := newTestServer(t)
	now := srv.now()
	call := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fapi/v1/userTrades" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		call++
		fillTime := now.Add(-time.Minute)
		tradeID := 100
		if call > 1 {
			fillTime = now.Add(time.Minute)
			tradeID = 101
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[{"symbol":"ETHUSDT","side":"SELL","positionSide":"BOTH","price":"2490","qty":"1","realizedPnl":"-5","commission":"0.1","commissionAsset":"USDT","time":%d,"id":%d,"orderId":900}]`, fillTime.UnixMilli(), tradeID)
	}))
	defer ts.Close()
	client := binance.Client{
		BaseURL:     ts.URL,
		Credentials: binance.Credentials{APIKey: "key", SecretKey: "secret"},
		HTTPClient:  ts.Client(),
		Now:         func() time.Time { return now },
	}
	cfg := config.Default()
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "ETHUSDT", now, 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	blocks, err := srv.Orders.ListActiveCoinpairBlocks(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("first Binance poll must not backfill cooldowns: %#v", blocks)
	}
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "ETHUSDT", now.Add(2*time.Minute), 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	blocks, err = srv.Orders.ListActiveCoinpairBlocks(now.Add(2 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || blocks[0].Keyword != "ETH" || blocks[0].TriggerPrice != "2490" || blocks[0].Source != "exchange_fill" {
		t.Fatalf("new Binance loss fill did not create cooldown: %#v", blocks)
	}
}

func TestBinanceTradeMonitorResetsStaleCheckpointWithinSevenDays(t *testing.T) {
	srv := newTestServer(t)
	now := srv.now()
	staleCheckpoint := storage.TradeMonitorCheckpoint{
		Exchange:     trading.ExchangeBinance,
		APIID:        "main",
		Symbol:       "ETHUSDT",
		LastFillTime: now.Add(-8 * 24 * time.Hour).UnixMilli(),
		LastTradeID:  "old-trade",
		LastPolledAt: now.Add(-8 * 24 * time.Hour),
		UpdatedAt:    now.Add(-8 * 24 * time.Hour),
	}
	if err := srv.Orders.UpsertTradeMonitorCheckpoint(staleCheckpoint); err != nil {
		t.Fatal(err)
	}

	var starts []time.Time
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fapi/v1/userTrades" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		q := r.URL.Query()
		startMS, err := strconv.ParseInt(q.Get("startTime"), 10, 64)
		if err != nil {
			t.Fatalf("invalid startTime %q: %v", q.Get("startTime"), err)
		}
		endMS, err := strconv.ParseInt(q.Get("endTime"), 10, 64)
		if err != nil {
			t.Fatalf("invalid endTime %q: %v", q.Get("endTime"), err)
		}
		if endMS-startMS >= binanceTradeMonitorMaxWindow.Milliseconds() {
			t.Fatalf("Binance userTrades window is too large: %d ms", endMS-startMS)
		}
		starts = append(starts, time.UnixMilli(startMS).UTC())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer ts.Close()

	client := binance.Client{
		BaseURL:     ts.URL,
		Credentials: binance.Credentials{APIKey: "key", SecretKey: "secret"},
		HTTPClient:  ts.Client(),
		Now:         func() time.Time { return now },
	}
	cfg := config.Default()
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "ETHUSDT", now, 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "ETHUSDT", now.Add(2*time.Minute), 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if len(starts) != 2 {
		t.Fatalf("expected two Binance polls, got %d", len(starts))
	}
	if !starts[0].Equal(now.Add(-binanceTradeMonitorMaxWindow + binanceTradeMonitorWindowMargin)) {
		t.Fatalf("stale checkpoint was not clamped to the 7-day window: got %s", starts[0])
	}
	if !starts[1].Equal(now.Add(2*time.Minute - 72*time.Hour)) {
		t.Fatalf("cleared checkpoint was not replaced by the configured lookback: got %s", starts[1])
	}
	cp, found, err := srv.Orders.TradeMonitorCheckpoint(trading.ExchangeBinance, "main", "ETHUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if !found || cp.LastFillTime != 0 || cp.LastTradeID != "" || cp.LastError != "" {
		t.Fatalf("stale checkpoint was not cleared after an empty poll: found=%v cp=%#v", found, cp)
	}
}

func TestBinanceProfitableOrderWithLossFillDoesNotCreateCooldown(t *testing.T) {
	srv := newTestServer(t)
	now := srv.now()
	call := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fapi/v1/userTrades" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		call++
		oldFill := fmt.Sprintf(`{"symbol":"BTCUSDT","side":"SELL","positionSide":"BOTH","price":"49000","qty":"1","realizedPnl":"-5","commission":"0.1","commissionAsset":"USDT","time":%d,"id":100,"orderId":900}`, now.Add(-time.Minute).UnixMilli())
		data := oldFill
		if call > 1 {
			lossFill := fmt.Sprintf(`{"symbol":"NOWUSDT","side":"SELL","positionSide":"BOTH","price":"116.27","qty":"1","realizedPnl":"-5","commission":"0.1","commissionAsset":"USDT","time":%d,"id":101,"orderId":901}`, now.Add(time.Minute).UnixMilli())
			profitFill := fmt.Sprintf(`{"symbol":"NOWUSDT","side":"SELL","positionSide":"BOTH","price":"118.50","qty":"1","realizedPnl":"14.744","commission":"0.1","commissionAsset":"USDT","time":%d,"id":102,"orderId":901}`, now.Add(time.Minute).UnixMilli())
			data = strings.Join([]string{oldFill, lossFill, profitFill}, ",")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[%s]`, data)
	}))
	defer ts.Close()
	client := binance.Client{
		BaseURL:     ts.URL,
		Credentials: binance.Credentials{APIKey: "key", SecretKey: "secret"},
		HTTPClient:  ts.Client(),
		Now:         func() time.Time { return now },
	}
	cfg := config.Default()
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "NOWUSDT", now, 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	if err := srv.pollBinanceSymbolFills(context.Background(), cfg, client, "main", "NOWUSDT", now.Add(2*time.Minute), 72*time.Hour, false); err != nil {
		t.Fatal(err)
	}
	blocks, err := srv.Orders.ListActiveCoinpairBlocks(now.Add(2 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("profitable Binance order must not create cooldown: %#v", blocks)
	}
}

func TestOKXLossFillCreatesCooldownWithoutBackfill(t *testing.T) {
	srv := newTestServer(t)
	now := srv.now()
	call := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v5/trade/fills-history" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		call++
		oldFill := fmt.Sprintf(`{"instType":"SWAP","instId":"BTC-USDT-SWAP","tradeId":"100","ordId":"900","side":"sell","fillPx":"49000","fillSz":"1","fillPnl":"-5","fillTime":"%d"}`, now.Add(-time.Minute).UnixMilli())
		data := oldFill
		if call > 1 {
			newFill := fmt.Sprintf(`{"instType":"SWAP","instId":"ETH-USDT-SWAP","tradeId":"101","ordId":"901","side":"sell","fillPx":"2490","fillSz":"1","fillPnl":"-3","fillTime":"%d"}`, now.Add(time.Minute).UnixMilli())
			data = newFill + "," + oldFill
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":"0","msg":"","data":[%s]}`, data)
	}))
	defer ts.Close()
	client := okx.Client{
		BaseURL: ts.URL,
		Credentials: okx.Credentials{
			APIKey:     "key",
			SecretKey:  "secret",
			Passphrase: "pass",
		},
		HTTPClient: ts.Client(),
		Now:        func() time.Time { return now },
	}
	if err := srv.pollOKXCoinpairCooldownFills(context.Background(), client, "default", now); err != nil {
		t.Fatal(err)
	}
	blocks, err := srv.Orders.ListActiveCoinpairBlocks(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("first OKX poll must not backfill cooldowns: %#v", blocks)
	}
	if err := srv.pollOKXCoinpairCooldownFills(context.Background(), client, "default", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	blocks, err = srv.Orders.ListActiveCoinpairBlocks(now.Add(2 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || blocks[0].Keyword != "ETH" || blocks[0].TriggerPrice != "2490" || blocks[0].Source != "exchange_fill" {
		t.Fatalf("new OKX loss fill did not create cooldown: %#v", blocks)
	}
}

func TestOKXProfitableOrderWithLossFillDoesNotCreateCooldown(t *testing.T) {
	srv := newTestServer(t)
	now := srv.now()
	call := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v5/trade/fills-history" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		call++
		oldFill := fmt.Sprintf(`{"instType":"SWAP","instId":"BTC-USDT-SWAP","tradeId":"100","ordId":"900","side":"sell","fillPx":"49000","fillSz":"1","fillPnl":"-5","fillTime":"%d"}`, now.Add(-time.Minute).UnixMilli())
		data := oldFill
		if call > 1 {
			lossFill := fmt.Sprintf(`{"instType":"SWAP","instId":"NOW-USDT-SWAP","tradeId":"101","ordId":"901","side":"sell","fillPx":"116.27","fillSz":"1","fillPnl":"-5","fillTime":"%d"}`, now.Add(time.Minute).UnixMilli())
			profitFill := fmt.Sprintf(`{"instType":"SWAP","instId":"NOW-USDT-SWAP","tradeId":"102","ordId":"901","side":"sell","fillPx":"118.50","fillSz":"1","fillPnl":"14.744","fillTime":"%d"}`, now.Add(time.Minute).UnixMilli())
			data = strings.Join([]string{profitFill, lossFill, oldFill}, ",")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":"0","msg":"","data":[%s]}`, data)
	}))
	defer ts.Close()
	client := okx.Client{
		BaseURL: ts.URL,
		Credentials: okx.Credentials{
			APIKey:     "key",
			SecretKey:  "secret",
			Passphrase: "pass",
		},
		HTTPClient: ts.Client(),
		Now:        func() time.Time { return now },
	}
	if err := srv.pollOKXCoinpairCooldownFills(context.Background(), client, "default", now); err != nil {
		t.Fatal(err)
	}
	if err := srv.pollOKXCoinpairCooldownFills(context.Background(), client, "default", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	blocks, err := srv.Orders.ListActiveCoinpairBlocks(now.Add(2 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("profitable OKX order must not create cooldown: %#v", blocks)
	}
}

func TestTradeMonitorAutoReentrySubmitsOnce(t *testing.T) {
	store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 7, 30, 3, 0, 0, 0, time.UTC)
	rec := submitMonitorTestOrder(t, store, now, "9001")
	if _, err := store.UpsertTradeLifecycleFromOrder(rec, "", 0, now); err != nil {
		t.Fatal(err)
	}
	binanceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/fapi/v3/positionRisk":
			_, _ = w.Write([]byte(`[]`))
		case "/fapi/v1/ticker/bookTicker":
			_, _ = w.Write([]byte(`{"symbol":"BTCUSDT","bidPrice":"49990","bidQty":"1","askPrice":"50010","askQty":"1","time":1784880000000}`))
		default:
			t.Fatalf("unexpected Binance path %s", r.URL.Path)
		}
	}))
	defer binanceServer.Close()
	executor := &tradeMonitorExecutor{}
	srv := &Server{
		Orders:   store,
		Executor: executor,
		Now:      func() time.Time { return now },
	}
	cfg := config.Default()
	cfg.Trading.BinanceDemoBaseURL = binanceServer.URL
	cfg.Trading.AutoReentry.Enabled = true
	cfg.Trading.AutoReentry.ReentryAmountPct = 50
	srv.ConfigStore = config.NewStore("", cfg)
	seedTestMarketScopeCatalog(t, store, now)
	client := binance.Client{
		BaseURL:     binanceServer.URL,
		Credentials: binance.Credentials{APIKey: "key", SecretKey: "secret"},
		HTTPClient:  binanceServer.Client(),
	}
	entry := storage.BinanceFill{
		APIID:       "main",
		Symbol:      "BTCUSDT",
		TradeID:     "entry",
		OrderID:     "9001",
		Side:        "BUY",
		Price:       "50000",
		Qty:         "0.01",
		RealizedPnl: "0",
		FillTime:    now.UnixMilli(),
	}
	if err := srv.processBinanceFill(context.Background(), cfg, client, entry, now); err != nil {
		t.Fatal(err)
	}
	seedManagedBinanceExitOrder(t, store, now, "9101")
	exit := storage.BinanceFill{
		APIID:       "main",
		Symbol:      "BTCUSDT",
		TradeID:     "exit",
		OrderID:     "9101",
		Side:        "SELL",
		Price:       "49500",
		Qty:         "0.01",
		RealizedPnl: "-5",
		FillTime:    now.Add(time.Minute).UnixMilli(),
	}
	if err := srv.processBinanceFill(context.Background(), cfg, client, exit, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(executor.signals) != 1 {
		t.Fatalf("expected one auto reentry signal, got %#v", executor.signals)
	}
	if executor.signals[0].Amount.Value != 50 || executor.signals[0].Exchange != "server_fill_monitor" || executor.signals[0].TargetExchange != trading.ExchangeBinance {
		t.Fatalf("bad auto reentry signal: %#v", executor.signals[0])
	}
	lifecycle, found, err := store.FindTradeLifecycle(rec.SignalID)
	if err != nil {
		t.Fatal(err)
	}
	if !found || lifecycle.Status != storage.TradeLifecycleReentrySubmitted || lifecycle.ReentrySignalID == "" {
		t.Fatalf("bad parent lifecycle after reentry found=%v lifecycle=%#v", found, lifecycle)
	}
	pendingActions, err := store.ListPendingTradeLifecycleActions("main", 10)
	if err != nil || len(pendingActions) != 0 {
		t.Fatalf("auto reentry outbox action should be completed: pending=%#v err=%v", pendingActions, err)
	}
	if err := srv.processBinanceFill(context.Background(), cfg, client, exit, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(executor.signals) != 1 {
		t.Fatalf("duplicate stop fill should not submit another reentry, got %#v", executor.signals)
	}
}

func TestTradeMonitorAggregatesPartialFillsAndReplaysIdempotently(t *testing.T) {
	store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot-partial-fills.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 7, 30, 4, 0, 0, 0, time.UTC)
	rec := submitMonitorTestOrder(t, store, now, "9001")
	if _, err := store.UpsertTradeLifecycleFromOrder(rec, "", 0, now); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Orders: store, Now: func() time.Time { return now }}
	cfg := config.Default()
	entryFills := []storage.BinanceFill{
		{APIID: "main", Symbol: "BTCUSDT", TradeID: "entry-a", OrderID: "9001", Side: "BUY", Price: "50000", Qty: "0.004", FillTime: now.UnixMilli()},
		{APIID: "main", Symbol: "BTCUSDT", TradeID: "entry-b", OrderID: "9001", Side: "BUY", Price: "51000", Qty: "0.006", FillTime: now.Add(time.Second).UnixMilli()},
	}
	if _, err := store.UpsertBinanceFills(entryFills, now); err != nil {
		t.Fatal(err)
	}
	if err := srv.processBinanceFills(context.Background(), cfg, binance.Client{}, entryFills, now); err != nil {
		t.Fatal(err)
	}
	exitFills := []storage.BinanceFill{
		{APIID: "main", Symbol: "BTCUSDT", TradeID: "exit-a", OrderID: "9101", Side: "SELL", PositionSide: "BOTH", Price: "49500", Qty: "0.005", RealizedPnl: "-2.5", FillTime: now.Add(2 * time.Second).UnixMilli()},
		{APIID: "main", Symbol: "BTCUSDT", TradeID: "exit-b", OrderID: "9101", Side: "SELL", PositionSide: "BOTH", Price: "49300", Qty: "0.005", RealizedPnl: "-2.5", FillTime: now.Add(3 * time.Second).UnixMilli()},
	}
	if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, exitFills[0], now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	unreconciled, err := store.ListBinanceFillReconciliations(storage.TradeMonitorFilter{APIID: "main", Symbol: "BTCUSDT"}, 10)
	if err != nil || len(unreconciled) != 1 || unreconciled[0].Reason != "missing_close_order_evidence" || unreconciled[0].CandidateLifecycleCount != 1 {
		t.Fatalf("unverified exit should be visible for review: fills=%#v err=%v", unreconciled, err)
	}
	lifecycle, found, err := store.FindTradeLifecycle(rec.SignalID)
	if err != nil || !found || lifecycle.Status != storage.TradeLifecycleOpen || lifecycle.ExitQty != "0" {
		t.Fatalf("unverified opposite-side fill must not close a lifecycle: lifecycle=%#v found=%v err=%v", lifecycle, found, err)
	}
	seedManagedBinanceExitOrder(t, store, now, "9101")
	if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, exitFills[0], now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	unreconciled, err = store.ListBinanceFillReconciliations(storage.TradeMonitorFilter{}, 10)
	if err != nil || len(unreconciled) != 0 {
		t.Fatalf("reconciled exit should be removed from review queue: fills=%#v err=%v", unreconciled, err)
	}
	lifecycle, found, err = store.FindTradeLifecycle(rec.SignalID)
	if err != nil || !found || lifecycle.Status != storage.TradeLifecycleOpen || lifecycle.ExitQty != "0.005" {
		t.Fatalf("partial exit must stay open with cumulative quantity: lifecycle=%#v found=%v err=%v", lifecycle, found, err)
	}
	if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, exitFills[1], now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := srv.processBinanceFills(context.Background(), cfg, binance.Client{}, append(entryFills, exitFills...), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	lifecycle, found, err = store.FindTradeLifecycle(rec.SignalID)
	if err != nil || !found {
		t.Fatalf("load lifecycle found=%v err=%v", found, err)
	}
	if lifecycle.Status != storage.TradeLifecycleSLHit || lifecycle.EntryPrice != "50600" || lifecycle.EntryQty != "0.01" || lifecycle.ExitPrice != "49400" || lifecycle.ExitQty != "0.01" || lifecycle.RealizedPnl != "-5" {
		t.Fatalf("partial fills were not aggregated exactly once: %#v", lifecycle)
	}
}

func TestTradeMonitorQueuesAmbiguousExitFillsWithoutAllocatingPnL(t *testing.T) {
	store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot-ambiguous-exit.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 7, 30, 5, 0, 0, 0, time.UTC)
	first := submitMonitorTestOrder(t, store, now, "9001")
	second := first
	second.SignalID = first.SignalID + "-second"
	second.Result.OrdID = "9002"
	second.Result.ClOrdID = "entry-9002"
	second.Result.RiskOrders = append([]trading.RiskOrderResult(nil), first.Result.RiskOrders...)
	for i := range second.Result.RiskOrders {
		second.Result.RiskOrders[i].AlgoID = "8" + second.Result.RiskOrders[i].AlgoID
		second.Result.RiskOrders[i].ClientAlgoID = "entry-9002" + second.Result.RiskOrders[i].ClientAlgoID[len("entry-9001"):]
	}
	for _, rec := range []storage.OrderRecord{first, second} {
		if _, err := store.UpsertTradeLifecycleFromOrder(rec, "", 0, now); err != nil {
			t.Fatal(err)
		}
		if _, err := store.UpdateTradeLifecycle(rec.SignalID, storage.TradeLifecycleUpdate{
			Status: storage.TradeLifecycleOpen, EntryPrice: "50000", EntryQty: "0.01", UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	srv := &Server{Orders: store, Now: func() time.Time { return now }}
	cfg := config.Default()
	seedManagedBinanceExitOrder(t, store, now, "9101")
	exit := storage.BinanceFill{
		APIID: "main", Symbol: "BTCUSDT", TradeID: "ambiguous-exit", OrderID: "9101", Side: "SELL", PositionSide: "BOTH",
		Price: "49500", Qty: "0.01", RealizedPnl: "-5", FillTime: now.Add(time.Minute).UnixMilli(),
	}
	if err := srv.processBinanceFill(context.Background(), cfg, binance.Client{}, exit, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	unreconciled, err := store.ListBinanceFillReconciliations(storage.TradeMonitorFilter{}, 10)
	if err != nil || len(unreconciled) != 1 || unreconciled[0].Status != storage.BinanceFillReconciliationAmbiguous || unreconciled[0].Reason != "ambiguous_exit_lifecycles" || unreconciled[0].CandidateLifecycleCount != 2 {
		t.Fatalf("ambiguous exit should be queued with both candidates: fills=%#v err=%v", unreconciled, err)
	}
	for _, lifecycleID := range []string{first.SignalID, second.SignalID} {
		lifecycle, found, err := store.FindTradeLifecycle(lifecycleID)
		if err != nil || !found || lifecycle.Status != storage.TradeLifecycleOpen || lifecycle.ExitQty != "" {
			t.Fatalf("ambiguous fill must not affect lifecycle %s: lifecycle=%#v found=%v err=%v", lifecycleID, lifecycle, found, err)
		}
	}
}

func TestTradeMonitorAPIIncludesUnreconciledFills(t *testing.T) {
	store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot-monitor-api.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 7, 30, 6, 0, 0, 0, time.UTC)
	fill := storage.BinanceFill{APIID: "main", Symbol: "BTCUSDT", TradeID: "api-fill", OrderID: "9101", Side: "SELL", FillTime: now.UnixMilli()}
	if _, err := store.UpsertBinanceFills([]storage.BinanceFill{fill}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordBinanceFillReconciliation(fill, storage.BinanceFillReconciliationUnmatched, "missing_close_order_evidence", 1, now); err != nil {
		t.Fatal(err)
	}
	srv := &Server{Orders: store, ConfigStore: config.NewStore("", config.Default()), Now: func() time.Time { return now }}
	response := httptest.NewRecorder()
	srv.handleTradeMonitor(response, httptest.NewRequest(http.MethodGet, "/tvbot/trade-monitor?exchange=binance&api_id=main", nil))
	var payload struct {
		OK                bool                                `json:"ok"`
		UnreconciledFills []storage.BinanceFillReconciliation `json:"unreconciled_fills"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !payload.OK || len(payload.UnreconciledFills) != 1 || payload.UnreconciledFills[0].TradeID != "api-fill" {
		t.Fatalf("monitor API did not expose reconciliation queue: code=%d payload=%#v body=%s", response.Code, payload, response.Body.String())
	}
}

func seedManagedBinanceExitOrder(t *testing.T, store *storage.OrderStore, now time.Time, orderID string) {
	t.Helper()
	if _, err := store.UpsertExchangeOrders([]storage.ExchangeOrder{{
		Exchange: trading.ExchangeBinance, APIID: "main", TradeEnv: "demo", RemoteOrderID: orderID,
		InstID: "BTCUSDT", Side: "SELL", PositionSide: "BOTH", Status: "FILLED", ReduceOnly: true,
		CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second), FinishedAt: now.Add(time.Second),
	}}, now); err != nil {
		t.Fatal(err)
	}
}

func TestRecordTradeMonitorEventSkipsExpiredTimestamp(t *testing.T) {
	store, err := storage.NewSQLiteOrderStore(filepath.Join(t.TempDir(), "tvbot-expired-event.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv := &Server{Orders: store}
	srv.recordTradeMonitorEvent(storage.TradeMonitorEvent{
		EventTime: time.Now().UTC().Add(-31 * 24 * time.Hour),
		Exchange:  trading.ExchangeBinance,
		APIID:     "main",
		Symbol:    "BTCUSDT",
		EventType: "poll_error",
	})
	events, err := store.ListTradeMonitorEvents(storage.TradeMonitorFilter{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("expired event was persisted: %#v", events)
	}
}

func submitMonitorTestOrder(t *testing.T, store *storage.OrderStore, now time.Time, orderID string) storage.OrderRecord {
	t.Helper()
	tp := trading.NewFlexibleFloat(2)
	sl := trading.NewFlexibleFloat(1)
	signal := trading.Signal{
		Action:         trading.ActionLong,
		APIID:          "main",
		TargetExchange: trading.ExchangeBinance,
		Coinpair:       "BTC",
		Ticker:         "BTCUSDT",
		Price:          trading.NewFlexibleFloat(50000),
		SentAt:         now.Format(time.RFC3339Nano),
		Leverage:       10,
		Amount:         trading.NewFlexibleFloat(100),
		Risk: trading.Risk{
			Type:  trading.RiskTPSL,
			TPPct: &tp,
			SLPct: &sl,
		},
	}
	signal.Normalize()
	rec, _, err := store.RecordAccepted(signal, storage.DedupeKey(signal), now)
	if err != nil {
		t.Fatal(err)
	}
	result := trading.OrderResult{
		APIID:          "main",
		TargetExchange: trading.ExchangeBinance,
		InstID:         "BTCUSDT",
		OrdID:          orderID,
		ClOrdID:        "entry-" + orderID,
		OrdType:        "MARKET",
		Leverage:       10,
		RiskOrders: []trading.RiskOrderResult{
			{Exchange: trading.ExchangeBinance, AlgoID: "7001", ClientAlgoID: "entry-" + orderID + "TP", OrderType: "TAKE_PROFIT_MARKET", TriggerPrice: "51000"},
			{Exchange: trading.ExchangeBinance, AlgoID: "7002", ClientAlgoID: "entry-" + orderID + "SL", OrderType: "STOP_MARKET", TriggerPrice: "49500"},
		},
	}
	if err := store.MarkSubmitted(rec.SignalID, result, now); err != nil {
		t.Fatal(err)
	}
	rec, ok := store.Get(rec.SignalID)
	if !ok {
		t.Fatal("submitted order not found")
	}
	return rec
}
