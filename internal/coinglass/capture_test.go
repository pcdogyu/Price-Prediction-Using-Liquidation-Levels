package coinglass

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestLatestCacheFollowsReplacementAndIsolatesCallers(t *testing.T) {
	c := New("", t.TempDir())
	path := filepath.Join(c.dir, "latest.json")
	fixture := `{"parsed":[{"data":{"value":1}}],"responses":[{"body":{"value":1}}]}`
	if err := atomicWrite(path, []byte(fixture)); err != nil {
		t.Fatal(err)
	}
	first, err := c.Latest()
	if err != nil {
		t.Fatal(err)
	}
	first.Parsed[0].Data[0] = '['
	first.Responses[0].Body[0] = '['
	first.Parsed[0].Symbol = "changed"
	unchanged, err := c.Latest()
	if err != nil || string(unchanged.Parsed[0].Data) != `{"value":1}` || string(unchanged.Responses[0].Body) != `{"value":1}` || unchanged.Parsed[0].Symbol != "" {
		t.Fatalf("caller modified the stored capture: %+v, %v", unchanged, err)
	}
	if err := atomicWrite(path, []byte(strings.ReplaceAll(fixture, ":1", ":2"))); err != nil {
		t.Fatal(err)
	}
	updated, err := c.Latest()
	if err != nil || string(updated.Parsed[0].Data) != `{"value":2}` {
		t.Fatalf("replacement was not read: %+v, %v", updated, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Latest(); err == nil {
		t.Fatal("removed capture was still served")
	}
}

func TestCaptureStoresMapResponses(t *testing.T) {
	var locked atomic.Bool
	locked.Store(true)
	upgrader := websocket.Upgrader{}
	var server *httptest.Server
	handler := http.NewServeMux()
	handler.HandleFunc("/json/list", func(w http.ResponseWriter, _ *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/devtools/page/map"
		_ = json.NewEncoder(w).Encode([]target{{Type: "page", URL: mapURL, WebSocketDebuggerURL: wsURL}})
	})
	handler.HandleFunc("/devtools/page/map", func(w http.ResponseWriter, r *http.Request) {
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		var decodeCommand struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err = connection.ReadJSON(&decodeCommand); err != nil {
			t.Error(err)
			return
		}
		var params struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(decodeCommand.Params, &params)
		symbols := []string{"BTC", "ETH", "SOL"}
		if strings.Contains(params.Expression, `["SOL"]`) {
			symbols = []string{"SOL"}
		} else if !strings.Contains(params.Expression, `["BTC","ETH","SOL"]`) {
			t.Errorf("scheduled capture did not request BTC, ETH and SOL")
		}
		maps := make([]map[string]any, 0, len(symbols)*2)
		for _, symbol := range symbols {
			maps = append(maps,
				map[string]any{"symbol": symbol, "scope": "binance", "code": "0", "success": true, "data": map[string]any{"lastPrice": 100, "liqMapV2": map[string]any{
					"90":  [][]any{{90, 1000, 10, "h1"}, {90, 500, 25, "h2"}},
					"110": [][]any{{110, 2000, 50, "h2"}, {110, 3000, 100, "h3"}},
				}}},
				map[string]any{"symbol": symbol, "scope": "aggregate", "code": "0", "success": true, "data": map[string]any{"lastPrice": 100}},
			)
		}
		if locked.Load() {
			for _, item := range maps {
				item["code"], item["success"], item["data"] = "40000", false, nil
				item["login_prompt"] = item["scope"] == "binance"
			}
		}
		decoded, _ := json.Marshal(maps)
		_ = connection.WriteJSON(map[string]any{"id": decodeCommand.ID, "result": map[string]any{"result": map[string]any{"type": "string", "value": string(decoded)}}})
	})
	server = httptest.NewServer(handler)
	defer server.Close()

	dir := t.TempDir()
	capturer := New(server.URL, dir)
	if _, err := capturer.Capture(context.Background()); !errors.Is(err, ErrLoginPrompt) || !capturer.LoginPrompt() {
		t.Fatalf("expected login prompt, got %v", err)
	}
	if _, err := capturer.Latest(); err == nil {
		t.Fatal("login rejection created a snapshot")
	}
	locked.Store(false)
	result, err := capturer.Capture(context.Background())
	if capturer.LoginPrompt() {
		t.Fatal("login prompt persisted after recovery")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Responses) != 0 || len(result.Parsed) != 6 || result.File == "" {
		t.Fatalf("result=%+v", result)
	}
	if entries, err := filepath.Glob(filepath.Join(dir, "*.json")); err != nil || len(entries) != 0 {
		t.Fatalf("committed capture left raw JSON: %v, %v", entries, err)
	}
	latest, err := New(server.URL, dir).Latest()
	if err != nil || len(latest.Parsed) != 6 || latest.File != result.File {
		t.Fatalf("latest=%+v error=%v", latest, err)
	}
	for _, scope := range []string{"binance", "aggregate"} {
		found := false
		for _, item := range latest.Parsed {
			if item.Symbol == "SOL" && item.Scope == scope && item.Success && item.CapturedAt.Equal(result.CapturedAt) {
				found = true
			}
		}
		if !found {
			t.Fatalf("scheduled SOL %s snapshot was not archived", scope)
		}
	}
	if _, ok := result.FreshBinanceMaps()["SOLUSDT"]; !ok {
		t.Fatal("scheduled SOL Binance map was not fresh")
	}
	liquidationMap, err := New(server.URL, dir).LiquidationMap("BTCUSDT", time.Hour)
	if err != nil {
		t.Fatalf("liquidation map error=%v", err)
	}
	if liquidationMap.DataSource != "coinglass_binance_liqmap" || liquidationMap.MarkPrice != 100 || liquidationMap.ATR != 0 || liquidationMap.CapturedAt == nil || len(liquidationMap.Bins) != 2 || liquidationMap.LiquidationAboveUSD != 5000 || liquidationMap.LiquidationBelowUSD != 1500 || liquidationMap.LiquidationDirection != "down" {
		t.Fatalf("liquidation map=%+v", liquidationMap)
	}
	if liquidationMap.Bins[0].Price != 90 || liquidationMap.Bins[0].LongUSD != 1500 || liquidationMap.Bins[0].ShortUSD != 0 || liquidationMap.Bins[0].LeverageUSD["10"] != 1000 || liquidationMap.Bins[0].LeverageUSD["25"] != 500 {
		t.Fatalf("lower bin=%+v", liquidationMap.Bins[0])
	}
	if liquidationMap.Bins[1].Price != 110 || liquidationMap.Bins[1].LongUSD != 0 || liquidationMap.Bins[1].ShortUSD != 5000 || liquidationMap.Bins[1].LeverageUSD["50"] != 2000 || liquidationMap.Bins[1].LeverageUSD["100"] != 3000 {
		t.Fatalf("upper bin=%+v", liquidationMap.Bins[1])
	}
	if len(liquidationMap.TopLong) != 1 || liquidationMap.TopLong[0].Price != 90 || liquidationMap.TopLong[0].AmountUSD != 1500 || len(liquidationMap.TopShort) != 1 || liquidationMap.TopShort[0].Price != 110 || liquidationMap.TopShort[0].AmountUSD != 5000 {
		t.Fatalf("top liquidations long=%+v short=%+v", liquidationMap.TopLong, liquidationMap.TopShort)
	}

	onDemand, err := New(server.URL, dir).CaptureSymbol(context.Background(), "SOLUSDT")
	if err != nil || len(onDemand.Parsed) != 2 {
		t.Fatalf("on-demand capture=%+v error=%v", onDemand, err)
	}
	latest, err = New(server.URL, dir).Latest()
	if err != nil || len(latest.Parsed) != 6 {
		t.Fatalf("merged latest=%+v error=%v", latest, err)
	}
	solMap, err := New(server.URL, dir).LiquidationMap("SOLUSDT", time.Hour)
	if err != nil || solMap.MarkPrice != 100 || len(solMap.Bins) != 2 {
		t.Fatalf("on-demand SOL map=%+v error=%v", solMap, err)
	}
}

func TestFreshBinanceMapsNeverTradesTheRetainedSnapshot(t *testing.T) {
	now := time.Now().UTC()
	old := ParsedResponse{Symbol: "ETH", Scope: "binance", Code: "0", Success: true, CapturedAt: now.Add(-time.Hour),
		Data: json.RawMessage(`{"lastPrice":100,"liqMapV2":{"90":[[0,4500,10]],"110":[[0,1500,10]]}}`)}
	freshBTC := old
	freshBTC.Symbol, freshBTC.CapturedAt = "BTC", now
	rejectedETH := old
	rejectedETH.Code, rejectedETH.Success, rejectedETH.CapturedAt = "40000", false, now
	result := Result{CapturedAt: now, Parsed: mergeParsedResponses([]ParsedResponse{old}, []ParsedResponse{freshBTC, rejectedETH}, old.CapturedAt)}
	maps := result.FreshBinanceMaps()
	if len(maps) != 1 || maps["BTCUSDT"].LiquidationDirection != "up" {
		t.Fatalf("fresh Binance maps = %+v", maps)
	}
}

func TestLiquidationMapFallsBackToRecentSuccessfulCapture(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	previousAt := now.Add(-48 * time.Hour)
	good := Result{
		CapturedAt: previousAt,
		Parsed: []ParsedResponse{{
			Symbol: "ETH", Scope: "binance", Code: "0", Success: true,
			CapturedAt: previousAt,
			Data:       json.RawMessage(`{"lastPrice":100,"liqMapV2":{"90":[[0,1500,10]],"110":[[1,5000,25]]}}`),
		}},
	}
	failed := Result{
		CapturedAt: now,
		Parsed: []ParsedResponse{{
			Symbol: "ETH", Scope: "binance", Code: "40000", Success: false,
			CapturedAt: now,
			Data:       json.RawMessage(`null`),
		}},
	}
	for path, result := range map[string]Result{
		filepath.Join(dir, capturePrefix+previousAt.Format("20060102T150405.000000000Z")+".json"): good,
		filepath.Join(dir, "latest.json"): failed,
	} {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if count, err := MigrateArchive(context.Background(), dir, dir); err != nil || count != 2 {
		t.Fatalf("migrate %d: %v", count, err)
	}
	capturer := New("", dir)
	result, err := capturer.LiquidationMap("ETHUSDT", 0)
	if err != nil {
		t.Fatalf("historical CoinGlass map error=%v", err)
	}
	if result.CapturedAt == nil || !result.CapturedAt.Equal(previousAt) || result.MarkPrice != 100 || len(result.Bins) != 2 {
		t.Fatalf("historical CoinGlass map=%+v", result)
	}
	if _, err = capturer.LiquidationMap("ETHUSDT", 2*time.Hour); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale map should remain unavailable to freshness-limited callers: %v", err)
	}
}

func TestMergeParsedResponsesKeepsLastSuccessfulMap(t *testing.T) {
	previous := ParsedResponse{
		Symbol: "ETH", Scope: "binance", Code: "0", Success: true,
		Data: json.RawMessage(`{"lastPrice":100,"liqMapV2":{"90":[[0,1500,10]]}}`),
	}
	failed := ParsedResponse{
		Symbol: "ETH", Scope: "binance", Code: "40000", Success: false,
		Data: json.RawMessage(`null`),
	}
	merged := mergeParsedResponses([]ParsedResponse{previous}, []ParsedResponse{failed}, time.Now())
	if len(merged) != 1 || merged[0].Code != "0" || !merged[0].Success {
		t.Fatalf("failed refresh replaced successful map: %+v", merged)
	}
}

func TestNormalizeCaptureSymbols(t *testing.T) {
	symbols, err := normalizeCaptureSymbols("btc", "BTCUSDT", "SOLUSDT")
	if err != nil || strings.Join(symbols, ",") != "BTC,SOL" {
		t.Fatalf("normalized symbols=%v error=%v", symbols, err)
	}
	if _, err := normalizeCaptureSymbols("SOL-USDT"); err == nil {
		t.Fatal("invalid symbol accepted")
	}
}

func TestLiquidationDirectionComparesSnapshotSides(t *testing.T) {
	tests := []struct {
		name         string
		bins         []domain.MapBin
		above, below float64
		direction    string
	}{
		{name: "up when lower side is larger", bins: []domain.MapBin{{Price: 90, TotalUSD: 700}, {Price: 110, TotalUSD: 300}}, above: 300, below: 700, direction: "up"},
		{name: "down when upper side is larger", bins: []domain.MapBin{{Price: 90, TotalUSD: 200}, {Price: 110, TotalUSD: 800}}, above: 800, below: 200, direction: "down"},
		{name: "balanced when both sides match", bins: []domain.MapBin{{Price: 90, TotalUSD: 500}, {Price: 100, TotalUSD: 999}, {Price: 110, TotalUSD: 500}}, above: 500, below: 500, direction: "balanced"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			above, below, direction := liquidationDirection(test.bins, 100)
			if above != test.above || below != test.below || direction != test.direction {
				t.Fatalf("above=%v below=%v direction=%q", above, below, direction)
			}
		})
	}
}

func TestQuantGlassBiasUsesNearbyBinancePoints(t *testing.T) {
	const instrument = `"instrument":{"exName":"Binance","baseAsset":"ETH","quoteAsset":"USDT"},`
	tests := []struct {
		name, metadata, levels string
		direction, reason      string
	}{
		{"far walls and invalid leverage ignored", instrument, `"75":[[75,100000,25]],"100":[[99,400,25],[101,1200,50],[99,5000,25.5],[100,2000,50]],"123":[[123,100000,25]]`, "down", ""},
		{"nearer price receives more weight", instrument, `"99":[[99.75,400,25]],"101":[[101.75,400,25]]`, "up", ""},
		{"weak directional difference", instrument, `"99":[[99,400,25]],"101":[[101,440,25]]`, "balanced", "weak_imbalance"},
		{"one side outside the price band", instrument, `"99":[[99,400,25]],"104":[[104,400,25]]`, "balanced", "insufficient_levels"},
		{"wrong quote asset", `"instrument":{"exName":"Binance","baseAsset":"ETH","quoteAsset":"USDC"},`, `"99":[[99,900,25]],"101":[[101,100,25]]`, "balanced", "instrument_unverified"},
		{"legacy payload", "", `"99":[[99,900,25]],"101":[[101,100,25]]`, "balanced", "instrument_unverified"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			capture := ParsedResponse{Symbol: "ETH", Scope: "binance", Code: "0", Success: true,
				Data: json.RawMessage(`{"lastPrice":100,` + test.metadata + `"liqMapV2":{` + test.levels + `}}`)}
			m, err := liquidationMapFromParsed("ETHUSDT", capture, 0)
			if err != nil {
				t.Fatal(err)
			}
			if m.QuantGlass == nil || m.QuantGlass.Direction != test.direction || m.QuantGlass.Reason != test.reason {
				t.Fatalf("bias=%+v, want %s / %s", m.QuantGlass, test.direction, test.reason)
			}
		})
	}
}

func TestStrongestLiquidationsReturnsTopThreeByAmount(t *testing.T) {
	bins := []domain.MapBin{
		{Price: 90, LongUSD: 100},
		{Price: 91, LongUSD: 400},
		{Price: 92, LongUSD: 200},
		{Price: 93, LongUSD: 300},
		{Price: 110, ShortUSD: 900},
		{Price: 111, ShortUSD: 600},
		{Price: 112, ShortUSD: 800},
		{Price: 113, ShortUSD: 700},
	}
	long := strongestLiquidations(bins, true, 3)
	short := strongestLiquidations(bins, false, 3)
	if len(long) != 3 || long[0].Price != 91 || long[1].Price != 93 || long[2].Price != 92 {
		t.Fatalf("long top three=%+v", long)
	}
	if len(short) != 3 || short[0].Price != 110 || short[1].Price != 112 || short[2].Price != 113 {
		t.Fatalf("short top three=%+v", short)
	}
}

func TestCheckBinanceCapture(t *testing.T) {
	rejected := ParsedResponse{Symbol: "BTC", Scope: "binance", Code: "40000", Data: json.RawMessage("null")}
	aggregate := ParsedResponse{Symbol: "BTC", Scope: "aggregate", Code: "0", Success: true, Data: json.RawMessage(`{"lastPrice":100}`)}
	if err := checkBinanceCapture([]ParsedResponse{aggregate, rejected}); err == nil || errors.Is(err, ErrLoginPrompt) || !strings.Contains(err.Error(), "40000") {
		t.Fatalf("rejected Binance map was reported as success: %v", err)
	}
	rejected.Code = "unexpected upstream text"
	if err := checkBinanceCapture([]ParsedResponse{rejected}); err == nil || strings.Contains(err.Error(), rejected.Code) {
		t.Fatalf("unsafe or absent error: %v", err)
	}
	valid := ParsedResponse{Symbol: "ETH", Scope: "binance", Code: "0", Success: true, Data: json.RawMessage(`{"lastPrice":100,"liqMapV2":{"99":[[99,1000,10]]}}`)}
	rejected.Code, rejected.LoginPrompt = "40000", true
	if err := checkBinanceCapture([]ParsedResponse{rejected, valid}); err != nil {
		t.Fatalf("partial capture rejected: %v", err)
	}
	valid.Data = json.RawMessage(`{"lastPrice":100,"liqMapV2":{}}`)
	if err := checkBinanceCapture([]ParsedResponse{valid}); err == nil {
		t.Fatal("empty map accepted")
	}
}
