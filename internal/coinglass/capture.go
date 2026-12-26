package coinglass

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/engine"
)

const mapURL = "https://www.coinglass.com/pro/futures/LiquidationMap"

var (
	ErrLoginPrompt = errors.New("CoinGlass 返回 40000，服务器页面提示登录解锁。请主管理员在气泡图中点击「登录 CoinGlass」，完成登录后重新抓取")
	ErrBusy        = errors.New("a CoinGlass capture is already running")
	requestTimout  = 45 * time.Second
)

type Capturer struct {
	debugURL            string
	dir                 string
	client              *http.Client
	mu                  sync.Mutex
	loginPrompt         atomic.Bool
	latestMu            sync.Mutex
	latestInfo          os.FileInfo
	latestResult        Result
	latestArchiveName   string
	latestArchiveCount  int
	latestArchiveResult Result
}

type Response struct {
	URL    string          `json:"url"`
	Status int             `json:"status"`
	Bytes  int             `json:"bytes"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type Result struct {
	CapturedAt time.Time        `json:"captured_at"`
	PageURL    string           `json:"page_url"`
	File       string           `json:"file"`
	Responses  []Response       `json:"responses,omitempty"`
	Parsed     []ParsedResponse `json:"parsed"`
}

type ParsedResponse struct {
	Symbol      string          `json:"symbol"`
	Scope       string          `json:"scope"`
	LoginPrompt bool            `json:"login_prompt,omitempty"`
	Code        string          `json:"code"`
	Success     bool            `json:"success"`
	Bytes       int             `json:"bytes"`
	CapturedAt  time.Time       `json:"captured_at,omitempty"`
	Data        json.RawMessage `json:"data"`
}

type target struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpMessage struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func New(debugURL, dir string) *Capturer {
	return &Capturer{
		debugURL: strings.TrimRight(debugURL, "/"),
		dir:      dir,
		client:   &http.Client{Timeout: 5 * time.Second},
	}
}

// LoginPrompt reports the last map response, not a check of any user
// credentials. Only a new capture can confirm that the maps are available.
func (c *Capturer) LoginPrompt() bool {
	return c.loginPrompt.Load()
}

func (c *Capturer) Capture(ctx context.Context) (Result, error) {
	return c.capture(ctx, "BTCUSDT", "ETHUSDT", "SOLUSDT")
}

// FreshBinanceMaps exposes only maps returned by this capture. The dashboard
// cache can still show a previous successful map when a symbol fails.
func (r Result) FreshBinanceMaps() map[string]engine.MapResult {
	maps := make(map[string]engine.MapResult)
	for _, item := range r.Parsed {
		if item.Scope != "binance" || r.CapturedAt.IsZero() || !item.CapturedAt.Equal(r.CapturedAt) {
			continue
		}
		symbol := item.Symbol + "USDT"
		if m, err := liquidationMapFromParsed(symbol, item, 0); err == nil && len(m.Bins) > 0 {
			maps[symbol] = m
		}
	}
	return maps
}

// CaptureSymbol refreshes one Binance perpetual pair on demand. Scheduled
// captures keep BTC, ETH, and SOL data warm, while other dashboard pairs are
// fetched when a user opens them.
func (c *Capturer) CaptureSymbol(ctx context.Context, symbol string) (Result, error) {
	return c.capture(ctx, symbol)
}

func (c *Capturer) capture(ctx context.Context, rawSymbols ...string) (Result, error) {
	if !c.mu.TryLock() {
		return Result{}, ErrBusy
	}
	defer c.mu.Unlock()
	symbols, err := normalizeCaptureSymbols(rawSymbols...)
	if err != nil {
		return Result{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, requestTimout)
	defer cancel()
	page, err := c.page(ctx)
	if err != nil {
		return Result{}, err
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, page.WebSocketDebuggerURL, nil)
	if err != nil {
		return Result{}, fmt.Errorf("connect to Chrome page: %w", err)
	}
	defer conn.Close()
	conn.SetReadLimit(64 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(requestTimout))

	result := Result{CapturedAt: time.Now().UTC(), PageURL: page.URL}
	result.Parsed, err = decodeMapResponses(conn, 1, symbols)
	if err != nil {
		return Result{}, err
	}
	for index := range result.Parsed {
		result.Parsed[index].CapturedAt = result.CapturedAt
	}
	// A successful browser evaluation may contain only upstream errors.
	// Do not archive a new timestamp with nothing but retained old maps.
	err = checkBinanceCapture(result.Parsed)
	c.loginPrompt.Store(errors.Is(err, ErrLoginPrompt))
	if err != nil {
		return Result{}, err
	}
	result.File, err = c.save(ctx, result)
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func checkBinanceCapture(items []ParsedResponse) error {
	code := ""
	loginPrompt := false
	for _, item := range items {
		if item.Scope != "binance" {
			continue
		}
		if parsedMapSucceeded(item) {
			return nil
		}
		if item.Code == "40000" && item.LoginPrompt {
			loginPrompt = true
		}
		// Never include upstream response bodies or arbitrary error text.
		if code == "" {
			if _, err := strconv.ParseUint(item.Code, 10, 32); err == nil && item.Code != "0" && len(item.Code) <= 10 {
				code = " (code " + item.Code + ")"
			} else if item.Code == "request_failed" {
				code = " (request failed)"
			}
		}
	}
	if loginPrompt {
		return ErrLoginPrompt
	}
	return fmt.Errorf("CoinGlass returned no usable Binance liquidation maps%s", code)
}

const capturePrefix = "coinglass-"

// isCaptureName matches only the timestamped captures, never latest.json.
func isCaptureName(name string) bool {
	return len(name) > len(capturePrefix)+len(".json") && strings.HasPrefix(name, capturePrefix) && strings.HasSuffix(name, ".json")
}

func (c *Capturer) Latest() (Result, error) {
	result, err := c.latestCapture()
	if err != nil {
		return Result{}, err
	}
	result.Responses = slices.Clone(result.Responses)
	for i := range result.Responses {
		result.Responses[i].Body = slices.Clone(result.Responses[i].Body)
	}
	result.Parsed = slices.Clone(result.Parsed)
	for i := range result.Parsed {
		result.Parsed[i].Data = slices.Clone(result.Parsed[i].Data)
	}
	return result, nil
}

// The decoded capture is read-only. Opening before checking identity keeps the
// metadata and data tied to the same version across an atomic replacement.
func (c *Capturer) latestCapture() (Result, error) {
	c.latestMu.Lock()
	defer c.latestMu.Unlock()

	result, err := c.latestArchivedCapture()
	if err == nil || (!errors.Is(err, os.ErrNotExist) && !errors.Is(err, sql.ErrNoRows)) {
		return result, err
	}
	return c.legacyLatestCapture()
}

func (c *Capturer) legacyLatestCapture() (Result, error) {
	file, err := os.Open(filepath.Join(c.dir, "latest.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Result{}, errors.New("no CoinGlass capture is available yet")
		}
		return Result{}, fmt.Errorf("read latest CoinGlass capture: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Result{}, fmt.Errorf("stat latest CoinGlass capture: %w", err)
	}
	if c.latestInfo != nil && os.SameFile(c.latestInfo, info) &&
		c.latestInfo.Size() == info.Size() && c.latestInfo.ModTime().Equal(info.ModTime()) {
		return c.latestResult, nil
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return Result{}, fmt.Errorf("read latest CoinGlass capture: %w", err)
	}
	var result Result
	if err = json.Unmarshal(data, &result); err != nil {
		return Result{}, fmt.Errorf("decode latest CoinGlass capture: %w", err)
	}
	c.latestInfo, c.latestResult = info, result
	return result, nil
}

func (c *Capturer) LiquidationMap(symbol string, maxAge time.Duration) (engine.MapResult, error) {
	symbol = strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(symbol)), "USDT")
	latest, latestErr := c.latestCapture()
	if latestErr == nil {
		for _, item := range latest.Parsed {
			if !strings.EqualFold(item.Symbol, symbol) || item.Scope != "binance" || !parsedMapSucceeded(item) {
				continue
			}
			if item.CapturedAt.IsZero() {
				// Captures written before per-symbol timestamps were introduced remain
				// readable and use the capture-level timestamp as a compatibility path.
				item.CapturedAt = latest.CapturedAt
			}
			if result, err := liquidationMapFromParsed(symbol, item, maxAge); err == nil {
				return result, nil
			} else {
				latestErr = err
			}
		}
	}

	if item, ok, err := c.latestHistoricalMap(symbol); err != nil {
		if latestErr == nil {
			latestErr = err
		}
	} else if ok {
		if result, mapErr := liquidationMapFromParsed(symbol, item, maxAge); mapErr == nil {
			return result, nil
		} else if latestErr == nil {
			latestErr = mapErr
		}
	}
	if latestErr != nil {
		return engine.MapResult{}, latestErr
	}
	return engine.MapResult{}, fmt.Errorf("CoinGlass Binance map for %s is unavailable", symbol)
}

func liquidationMapFromParsed(symbol string, selected ParsedResponse, maxAge time.Duration) (engine.MapResult, error) {
	if selected.Code != "0" || !selected.Success {
		return engine.MapResult{}, fmt.Errorf("CoinGlass Binance map for %s is unavailable", symbol)
	}
	capturedAt := selected.CapturedAt
	if maxAge > 0 && (capturedAt.IsZero() || time.Since(capturedAt) > maxAge) {
		return engine.MapResult{}, fmt.Errorf("latest CoinGlass capture is stale: %s", capturedAt.Format(time.RFC3339))
	}
	var data struct {
		LastPrice  float64            `json:"lastPrice"`
		LiqMapV2   map[string][][]any `json:"liqMapV2"`
		Instrument struct {
			Exchange string `json:"exName"`
			Base     string `json:"baseAsset"`
			Quote    string `json:"quoteAsset"`
		} `json:"instrument"`
	}
	if err := json.Unmarshal(selected.Data, &data); err != nil {
		return engine.MapResult{}, fmt.Errorf("decode CoinGlass %s liquidation map: %w", symbol, err)
	}
	if data.LastPrice <= 0 || len(data.LiqMapV2) == 0 {
		return engine.MapResult{}, fmt.Errorf("CoinGlass %s liquidation map is empty", symbol)
	}
	const rangeFraction = 0.02
	priceBand := data.LastPrice * rangeFraction
	bias := engine.CoinGlassBias{RangeFraction: rangeFraction, Direction: "balanced"}
	// Older captures may lack instrument metadata. Keep them readable in the
	// chart, but require a confirmed Binance USDT pair for an order signal.
	base := strings.TrimSuffix(strings.ToUpper(symbol), "USDT")
	confirmedPair := strings.EqualFold(data.Instrument.Exchange, "Binance") &&
		strings.EqualFold(data.Instrument.Base, base) && strings.EqualFold(data.Instrument.Quote, "USDT")
	bins := make([]domain.MapBin, 0, len(data.LiqMapV2))
	for _, priceText := range slices.Sorted(maps.Keys(data.LiqMapV2)) {
		price, parseErr := strconv.ParseFloat(priceText, 64)
		if parseErr != nil || !positiveFinite(price) {
			continue
		}
		bin := domain.MapBin{Price: price, LeverageUSD: make(map[string]float64)}
		for _, row := range data.LiqMapV2[priceText] {
			amount, leverage := liquidationRowStrength(row)
			if amount == 0 {
				continue
			}
			bin.TotalUSD += amount
			bin.LeverageUSD[strconv.Itoa(leverage)] += amount
			pointPrice, _ := row[0].(float64)
			distance := pointPrice - data.LastPrice
			if confirmedPair && positiveFinite(pointPrice) && distance != 0 && math.Abs(distance) < priceBand {
				// Weight the individual liquidation price, which can differ from the chart bucket.
				strength := amount * (1 - math.Abs(distance)/priceBand)
				if distance > 0 {
					bias.Above += strength
				} else {
					bias.Below += strength
				}
			}
		}
		if bin.TotalUSD <= 0 {
			continue
		}
		if price < data.LastPrice {
			bin.LongUSD = bin.TotalUSD
		} else {
			bin.ShortUSD = bin.TotalUSD
		}
		bins = append(bins, bin)
	}
	if len(bins) == 0 {
		return engine.MapResult{}, fmt.Errorf("CoinGlass %s liquidation map has no supported leverage rows", symbol)
	}
	sort.Slice(bins, func(i, j int) bool { return bins[i].Price < bins[j].Price })
	widths := make([]float64, 0, len(bins)-1)
	for index := 1; index < len(bins); index++ {
		if difference := bins[index].Price - bins[index-1].Price; difference > 0 {
			widths = append(widths, difference)
		}
	}
	binWidth := data.LastPrice * .0005
	if len(widths) > 0 {
		sort.Float64s(widths)
		binWidth = widths[len(widths)/2]
	}
	aboveUSD, belowUSD, direction := liquidationDirection(bins, data.LastPrice)
	const minimumImbalance = 0.15
	switch {
	case !confirmedPair:
		bias.Reason = "instrument_unverified"
	case !positiveFinite(bias.Above) || !positiveFinite(bias.Below) || !positiveFinite(bias.Above+bias.Below):
		bias.Reason = "insufficient_levels"
	default:
		bias.Imbalance = (bias.Below - bias.Above) / (bias.Above + bias.Below)
		// Preserve the strategy's contrarian direction and require a material imbalance.
		switch {
		case bias.Imbalance >= minimumImbalance:
			bias.Direction = "up"
		case bias.Imbalance <= -minimumImbalance:
			bias.Direction = "down"
		default:
			bias.Reason = "weak_imbalance"
		}
	}
	return engine.MapResult{
		DataSource:           "coinglass_binance_liqmap",
		Leverages:            []float64{10, 25, 50, 100},
		Bins:                 bins,
		MarkPrice:            data.LastPrice,
		BinWidth:             binWidth,
		CapturedAt:           &capturedAt,
		TopLong:              strongestLiquidations(bins, true, 3),
		TopShort:             strongestLiquidations(bins, false, 3),
		LiquidationAboveUSD:  aboveUSD,
		LiquidationBelowUSD:  belowUSD,
		LiquidationDirection: direction,
		QuantGlass:           &bias,
	}, nil
}

func parsedMapSucceeded(item ParsedResponse) bool {
	if item.Code != "0" || !item.Success {
		return false
	}
	var data struct {
		LastPrice float64            `json:"lastPrice"`
		LiqMapV2  map[string][][]any `json:"liqMapV2"`
	}
	if json.Unmarshal(item.Data, &data) != nil || data.LastPrice <= 0 {
		return false
	}
	for price, rows := range data.LiqMapV2 {
		if parsedPrice, err := strconv.ParseFloat(price, 64); err != nil || !positiveFinite(parsedPrice) {
			continue
		}
		for _, row := range rows {
			if amount, _ := liquidationRowStrength(row); amount > 0 {
				return true
			}
		}
	}
	return false
}

func liquidationRowStrength(row []any) (float64, int) {
	if len(row) < 3 {
		return 0, 0
	}
	amount, _ := row[1].(float64)
	leverage, _ := row[2].(float64)
	if positiveFinite(amount) {
		switch leverage {
		case 10, 25, 50, 100:
			return amount, int(leverage)
		}
	}
	return 0, 0
}

func positiveFinite(value float64) bool {
	return value > 0 && !math.IsInf(value, 0)
}

func liquidationDirection(bins []domain.MapBin, markPrice float64) (aboveUSD, belowUSD float64, direction string) {
	for _, bin := range bins {
		if bin.Price > markPrice {
			aboveUSD += bin.TotalUSD
		} else if bin.Price < markPrice {
			belowUSD += bin.TotalUSD
		}
	}
	switch {
	case belowUSD > aboveUSD:
		direction = "up"
	case aboveUSD > belowUSD:
		direction = "down"
	default:
		direction = "balanced"
	}
	return
}

func strongestLiquidations(bins []domain.MapBin, long bool, limit int) []domain.LiquidationPeak {
	peaks := make([]domain.LiquidationPeak, 0, len(bins))
	for _, bin := range bins {
		amount := bin.ShortUSD
		if long {
			amount = bin.LongUSD
		}
		if amount > 0 {
			peaks = append(peaks, domain.LiquidationPeak{Price: bin.Price, AmountUSD: amount})
		}
	}
	sort.Slice(peaks, func(i, j int) bool {
		if peaks[i].AmountUSD == peaks[j].AmountUSD {
			return peaks[i].Price < peaks[j].Price
		}
		return peaks[i].AmountUSD > peaks[j].AmountUSD
	})
	if len(peaks) > limit {
		peaks = peaks[:limit]
	}
	return peaks
}

func normalizeCaptureSymbols(rawSymbols ...string) ([]string, error) {
	if len(rawSymbols) == 0 {
		return nil, errors.New("at least one CoinGlass symbol is required")
	}
	seen := make(map[string]struct{}, len(rawSymbols))
	symbols := make([]string, 0, len(rawSymbols))
	for _, raw := range rawSymbols {
		raw = strings.ToUpper(strings.TrimSpace(raw))
		raw = strings.TrimSuffix(raw, "USDT")
		if raw == "" {
			return nil, errors.New("CoinGlass symbol is empty")
		}
		for _, r := range raw {
			if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
				return nil, fmt.Errorf("invalid CoinGlass symbol %q", raw)
			}
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		seen[raw] = struct{}{}
		symbols = append(symbols, raw)
	}
	return symbols, nil
}

func mergeParsedResponses(previous, current []ParsedResponse, capturedAt time.Time) []ParsedResponse {
	merged := make([]ParsedResponse, 0, len(previous)+len(current))
	positions := make(map[string]int, len(previous)+len(current))
	for _, item := range previous {
		if item.CapturedAt.IsZero() {
			item.CapturedAt = capturedAt
		}
		key := strings.ToUpper(item.Symbol) + "|" + strings.ToLower(item.Scope)
		positions[key] = len(merged)
		merged = append(merged, item)
	}
	for _, item := range current {
		key := strings.ToUpper(item.Symbol) + "|" + strings.ToLower(item.Scope)
		if index, ok := positions[key]; ok {
			if !parsedResponseSucceeded(item) && parsedResponseSucceeded(merged[index]) {
				continue
			}
			merged[index] = item
			continue
		}
		positions[key] = len(merged)
		merged = append(merged, item)
	}
	return merged
}

func parsedResponseSucceeded(item ParsedResponse) bool {
	if item.Code != "0" || !item.Success {
		return false
	}
	if item.Scope == "binance" {
		return parsedMapSucceeded(item)
	}
	return string(item.Data) != "null" && json.Valid(item.Data)
}

func decodeMapResponses(conn *websocket.Conn, id int, symbols []string) ([]ParsedResponse, error) {
	symbolJSON, err := json.Marshal(symbols)
	if err != nil {
		return nil, fmt.Errorf("encode CoinGlass symbols: %w", err)
	}
	expression := fmt.Sprintf(`(async()=>{
		let requireModule;
		window.webpackChunk_N_E.push([[Date.now()],{},value=>{requireModule=value}]);
		if(!requireModule) throw new Error('CoinGlass webpack runtime is unavailable');
		let binanceMap, aggregateMap;
		for(const id of Object.keys(requireModule.m||{})){
			const source=String(requireModule.m[id]);
			if(!source.includes('/api/index/5/liqMap')&&!source.includes('/api/index/2/exLiqMap')) continue;
			let candidate;
			try { candidate=requireModule(id); } catch (_) { continue; }
			for(const key of Object.keys(candidate||{})){
				const value=candidate[key];
				if(typeof value!=='function') continue;
				const text=String(value);
				if(text.includes('/api/index/5/liqMap')) binanceMap=value;
				if(text.includes('/api/index/2/exLiqMap')) aggregateMap=value;
			}
		}
		if(typeof binanceMap!=='function'||typeof aggregateMap!=='function') throw new Error('CoinGlass liquidation map API module unavailable');
		const common={merge:true,interval:1,limit:1500};
		const symbols=%s;
		const jobs=symbols.flatMap(symbol=>[
			[symbol,'binance',()=>binanceMap({...common,symbol:'Binance_'+symbol+'USDT'})],
			[symbol,'aggregate',()=>aggregateMap({...common,symbol})]
		]);
		const values=await Promise.all(jobs.map(async([symbol,scope,fetchMap])=>{
			try {
				const value=await fetchMap();
				return {symbol,scope,code:String(value?.code??''),success:Boolean(value?.success),data:value?.data??null};
			} catch {
				return {symbol,scope,code:'request_failed',success:false,data:null};
			}
		}));
		// The numeric code alone is ambiguous. Only relay a boolean hint,
		// never page text, account details or upstream messages.
		if(values.some(v=>v.scope==='binance' && v.code==='40000') &&
			/log\s*in to unlock|sign\s*in to unlock|登录(?:后)?解锁|登入(?:後)?解鎖/i.test(document.body?.innerText||'')){
			for(const v of values) if(v.scope==='binance' && v.code==='40000') v.login_prompt=true;
		}
		return JSON.stringify(values);
	})()`, string(symbolJSON))
	if err := writeCommand(conn, id, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true, "timeout": 40000}); err != nil {
		return nil, err
	}
	for {
		var message cdpMessage
		if err := conn.ReadJSON(&message); err != nil {
			return nil, fmt.Errorf("wait for decoded CoinGlass data: %w", err)
		}
		if message.ID != id {
			continue
		}
		if message.Error != nil {
			return nil, fmt.Errorf("decode CoinGlass data in browser: %s", message.Error.Message)
		}
		var evaluation struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
			Exception *struct {
				Text string `json:"text"`
			} `json:"exceptionDetails"`
		}
		if err := json.Unmarshal(message.Result, &evaluation); err != nil {
			return nil, fmt.Errorf("decode Chrome evaluation result: %w", err)
		}
		if evaluation.Exception != nil {
			return nil, fmt.Errorf("CoinGlass parser failed: %s", evaluation.Exception.Text)
		}
		var encoded string
		if err := json.Unmarshal(evaluation.Result.Value, &encoded); err != nil {
			return nil, fmt.Errorf("decode CoinGlass evaluation value: %w", err)
		}
		var parsed []ParsedResponse
		if err := json.Unmarshal([]byte(encoded), &parsed); err != nil {
			return nil, fmt.Errorf("decode structured CoinGlass JSON: %w", err)
		}
		expected := len(symbols) * 2
		if len(parsed) != expected {
			return nil, fmt.Errorf("expected %d parsed CoinGlass maps, got %d", expected, len(parsed))
		}
		for index := range parsed {
			parsed[index].Bytes = len(parsed[index].Data)
			if !json.Valid(parsed[index].Data) {
				return nil, fmt.Errorf("parsed CoinGlass %s/%s data is not JSON", parsed[index].Symbol, parsed[index].Scope)
			}
		}
		return parsed, nil
	}
}

func (c *Capturer) page(ctx context.Context) (target, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.debugURL+"/json/list", nil)
	if err != nil {
		return target{}, err
	}
	response, err := c.client.Do(req)
	if err != nil {
		return target{}, fmt.Errorf("query Chrome pages: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return target{}, fmt.Errorf("query Chrome pages: HTTP %d", response.StatusCode)
	}
	var pages []target
	if err = json.NewDecoder(response.Body).Decode(&pages); err != nil {
		return target{}, fmt.Errorf("decode Chrome pages: %w", err)
	}
	for _, page := range pages {
		if page.Type == "page" && strings.Contains(page.URL, "coinglass.com") && page.WebSocketDebuggerURL != "" {
			return page, nil
		}
	}
	return target{}, errors.New("no CoinGlass page is open in the persistent browser")
}

func (c *Capturer) save(ctx context.Context, result Result) (string, error) {
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return "", fmt.Errorf("create capture directory: %w", err)
	}
	if previous, err := c.latestCapture(); err == nil {
		result.Parsed = mergeParsedResponses(previous.Parsed, result.Parsed, previous.CapturedAt)
	}
	cutoff := result.CapturedAt.Add(-domain.CoinGlassCaptureRetention)
	result.Parsed = slices.DeleteFunc(result.Parsed, func(item ParsedResponse) bool {
		return !item.CapturedAt.IsZero() && item.CapturedAt.Before(cutoff)
	})
	name := captureFilename(result.CapturedAt)
	path := filepath.Join(c.dir, name)
	archivePath := filepath.Join(c.dir, archiveName)
	result.File = archivePath
	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("encode capture: %w", err)
	}
	// Stage a retryable file. A failed or interrupted SQLite write leaves it
	// available for maintenance; a committed capture needs no raw file.
	if err := atomicWrite(path, data); err != nil {
		return "", fmt.Errorf("stage CoinGlass capture: %w", err)
	}
	archiveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	db, err := openArchive(c.dir)
	if err != nil {
		return "", fmt.Errorf("open CoinGlass archive: %w", err)
	}
	defer db.Close()
	if _, err := archiveCapture(archiveCtx, db, name, result); err != nil {
		return "", fmt.Errorf("save CoinGlass archive: %w", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("remove committed CoinGlass JSON: %w", err)
	}
	return archivePath, nil
}

func atomicWrite(path string, data []byte) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func writeCommand(conn *websocket.Conn, id int, method string, params any) error {
	if err := conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return fmt.Errorf("send Chrome command %s: %w", method, err)
	}
	return nil
}
