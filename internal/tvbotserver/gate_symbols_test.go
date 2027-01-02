package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotgate"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

func TestGateDemoZeroTurnoverReplacesOldRankingWithoutAllowingOrders(t *testing.T) {
	srv := newTestServer(t)
	cfg := srv.ConfigStore.Get()
	syncDemo := func(turnover string) gateInstrumentSet {
		t.Helper()
		resp := emptySymbolsResponse(cfg.Symbols)
		resp.Gate.Demo.Count = 1
		resp.Gate.Demo.Instruments = gateSymbolInstrumentsWithTickers(
			[]gate.Contract{{Name: "BTC_USDT", Status: "trading"}},
			[]gate.Ticker{{Contract: "BTC_USDT", Volume24hQuote: turnover}},
		)
		applyMarketScopeRankings(&resp, cfg.Trading.MarketTurnoverScope)
		markUnavailableMarketScopeRankings(&resp, cfg.Trading.MarketTurnoverScope)
		items, err := symbolCatalogCacheItems(resp, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		prev, err := srv.Orders.ListSymbolCatalogCaches()
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.Orders.UpsertSymbolCatalogCaches(preserveSuccessfulSymbolCatalogCaches(items, prev)); err != nil {
			t.Fatal(err)
		}
		cached, err := srv.cachedSymbolsResponse(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return cached.Gate.Demo
	}
	if set := syncDemo("25"); len(set.TopInstruments) != 1 {
		t.Fatal("expected an initial ranking")
	}
	set := syncDemo("0.00")
	if set.TickerError != "" || !set.NoTurnover || set.SyncedAt == "" || len(set.Instruments) != 1 ||
		set.Instruments[0].TurnoverUSDT24h != "0" || set.TopInstruments == nil || len(set.TopInstruments) != 0 {
		t.Fatalf("expected fresh unranked demo catalog: %+v", set)
	}
	decision, err := srv.marketScopeDecision(trading.Signal{TargetExchange: trading.ExchangeGate, TradeEnv: trading.TradeEnvDemo, Coinpair: "BTC"})
	if err != nil || decision.Available || decision.Allowed {
		t.Fatalf("unranked catalog qualified for trading: %+v err=%v", decision, err)
	}
	if set := syncDemo("100"); set.NoTurnover || len(set.TopInstruments) != 1 || set.TickerError != "" {
		t.Fatalf("ranking did not resume: %+v", set)
	}
}

func TestGateZeroTurnoverRequiresCompleteDemoData(t *testing.T) {
	contract := gate.Contract{Name: "BTC_USDT", Status: "trading"}
	for _, raw := range []string{"", "-1", "bad", "NaN", "Inf"} {
		rows := gateSymbolInstrumentsWithTickers([]gate.Contract{contract}, []gate.Ticker{{Contract: contract.Name, Volume24hQuote: raw}})
		set := gateInstrumentSet{Demo: true, Instruments: rows}
		markGateRankingUnavailable(&set, 100)
		if set.NoTurnover || set.TickerError == "" {
			t.Errorf("invalid turnover %q accepted as zero", raw)
		}
	}
	zero := gateSymbolInstrument{Symbol: contract.Name, Status: "trading", TurnoverUSDT24h: "0"}
	for _, set := range []gateInstrumentSet{
		{Demo: true},
		{Instruments: []gateSymbolInstrument{zero}},
		{Demo: true, Instruments: []gateSymbolInstrument{zero, {Symbol: "ETH_USDT", Status: "trading"}}},
		{Demo: true, Instruments: []gateSymbolInstrument{zero}, TickerError: "timeout"},
		{Demo: true, Instruments: []gateSymbolInstrument{{Symbol: "OLD_USDT", Status: "delisted", TurnoverUSDT24h: "0"}}},
	} {
		markGateRankingUnavailable(&set, 100)
		if set.NoTurnover || set.TickerError == "" {
			t.Errorf("expected unavailable ranking: %+v", set)
		}
	}
}

func TestFetchGateInstrumentSetBuildsUSDTCatalogAndTurnoverRanking(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v4/futures/usdt/contracts":
			_, _ = w.Write([]byte(`[
                {"name":"ETH_USDT","type":"direct","quanto_multiplier":"0.01","order_size_min":"1","order_size_max":"100000","order_price_round":"0.01","status":"trading","enable_decimal":false},
                {"name":"BTC_USDT","type":"direct","quanto_multiplier":"0.0001","order_size_min":"1","order_size_max":"100000","order_price_round":"0.1","status":"trading","enable_decimal":false},
                {"name":"USDC_USDT","type":"direct","quanto_multiplier":"1","order_size_min":"1","order_size_max":"100000","order_price_round":"0.01","status":"trading","enable_decimal":false},
                {"name":"OLD_USDT","type":"direct","status":"delisted"},
                {"name":"BTC_USDC","type":"direct","status":"trading"}
            ]`))
		case "/api/v4/futures/usdt/tickers":
			_, _ = w.Write([]byte(`[
                {"contract":"ETH_USDT","last":"3000","volume_24h_quote":"100"},
                {"contract":"BTC_USDT","last":"60000","volume_24h_quote":"200"},
                {"contract":"USDC_USDT","last":"1","volume_24h_quote":"999"},
                {"contract":"OLD_USDT","last":"1","volume_24h_quote":"300"}
            ]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	srv := newTestServer(t)
	cfg := srv.ConfigStore.Get()
	cfg.Trading.GateDemoBaseURL = server.URL
	srv.ConfigStore = config.NewStore("", cfg)
	srv.GateHTTPClient = server.Client()

	set := srv.fetchGateInstrumentSet(context.Background(), cfg, true)
	if set.Error != "" || set.TickerError != "" {
		t.Fatalf("Gate catalog errors: %#v", set)
	}
	if set.Env != config.EnvDemo || !set.Demo || set.Count != 4 || len(set.Instruments) != 4 {
		t.Fatalf("unexpected Gate catalog: %#v", set)
	}
	if set.Instruments[0].Symbol != "BTC_USDT" || set.Instruments[0].BaseAsset != "BTC" || set.Instruments[0].TickSize != "0.1" {
		t.Fatalf("Gate instrument fields were not mapped: %#v", set.Instruments[0])
	}
	top := topGateInstruments(set.Instruments, 2)
	if len(top) != 2 || top[0].Symbol != "BTC_USDT" || top[1].Symbol != "ETH_USDT" {
		t.Fatalf("unexpected Gate turnover ranking: %#v", top)
	}
	if len(topGateInstruments(set.Instruments, 2)) != 2 {
		t.Fatal("Gate ranking limit was not applied")
	}
}
