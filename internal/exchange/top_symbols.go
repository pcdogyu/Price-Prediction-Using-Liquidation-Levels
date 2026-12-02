package exchange

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// TopSymbol is one Binance USD-margined perpetual pair ranked by rolling 24 hour
// quote volume. It drives which symbols the liquidation alert engine watches.
type TopSymbol struct {
	Symbol         string    `json:"symbol"`
	BaseAsset      string    `json:"base_asset"`
	QuoteVolumeUSD float64   `json:"quote_volume_usd"`
	TradeVolume    float64   `json:"trade_volume"`
	ChangePercent  float64   `json:"change_percent"`
	LastPrice      float64   `json:"last_price"`
	Rank           int       `json:"rank"`
	RefreshedAt    time.Time `json:"refreshed_at"`
}

// ContractSymbol describes one currently tradable Binance USDⓈ-M perpetual
// contract. The bubble page uses this catalog for selection; it deliberately
// does not imply that the contract is part of the background APP_SYMBOLS
// monitoring set.
type ContractSymbol struct {
	Symbol    string `json:"symbol"`
	BaseAsset string `json:"base_asset"`
}

// AlwaysWatch stays on the alert watch list regardless of volume rank, because
// the alert thresholds are defined for BTC and ETH explicitly.
var AlwaysWatch = []string{"BTCUSDT", "ETHUSDT"}

var errNoTopSymbols = errors.New("binance returned no rankable USDT perpetual ticker")

// IsNoRankableUSDTPerpetuals reports the benign case where a tenant's
// configured symbols are all invalid, delisted, or have no positive volume.
// Network and exchange metadata failures remain hard refresh errors.
func IsNoRankableUSDTPerpetuals(err error) bool { return errors.Is(err, errNoTopSymbols) }

const (
	binanceExchangeInfoCacheTTL = 30 * time.Minute
	binanceTickerCacheTTL       = 30 * time.Second
)

var binancePublicMetadataCache struct {
	sync.Mutex
	info          topSymbolExchangeInfo
	infoAt        time.Time
	infoLoading   chan struct{}
	tickers       []topSymbolTicker
	tickersAt     time.Time
	tickerLoading chan struct{}
}

type topSymbolEntry struct {
	Symbol       string            `json:"symbol"`
	BaseAsset    string            `json:"baseAsset"`
	QuoteAsset   string            `json:"quoteAsset"`
	ContractType string            `json:"contractType"`
	Status       string            `json:"status"`
	Permission   string            `json:"permissionType"`
	Filters      []topSymbolFilter `json:"filters"`
}

type topSymbolFilter struct {
	Type string `json:"filterType"`
	Tick string `json:"tickSize"`
}

type topSymbolExchangeInfo struct {
	Symbols []topSymbolEntry `json:"symbols"`
}

type topSymbolTicker struct {
	Symbol      string `json:"symbol"`
	QuoteVolume string `json:"quoteVolume"`
	Volume      string `json:"volume"`
	LastPrice   string `json:"lastPrice"`
	Change      string `json:"priceChangePercent"`
	High        string `json:"highPrice"`
	Low         string `json:"lowPrice"`
}

// tradableUSDT returns the USDT quoted perpetual symbols Binance currently
// allows trading. Optional fields are only honored when present so delisted and
// delivery contracts drop out without a hardcoded list.
func tradableUSDT(info topSymbolExchangeInfo) map[string]string {
	out := map[string]string{}
	for _, s := range info.Symbols {
		symbol := strings.ToUpper(strings.TrimSpace(s.Symbol))
		if !strings.HasSuffix(symbol, "USDT") || !strings.EqualFold(strings.TrimSpace(s.QuoteAsset), "USDT") {
			continue
		}
		if s.ContractType != "" && !strings.EqualFold(strings.TrimSpace(s.ContractType), "PERPETUAL") {
			continue
		}
		if s.Status != "" && !strings.EqualFold(strings.TrimSpace(s.Status), "TRADING") {
			continue
		}
		if s.Permission != "" && !strings.EqualFold(strings.TrimSpace(s.Permission), "MARKET") {
			continue
		}
		out[symbol] = strings.ToUpper(s.BaseAsset)
	}
	return out
}

// BinanceUSDTPerpetualSymbols returns the current exchange-wide selection
// catalog used by the bubble page. The endpoint is public and the result is
// intentionally not used to expand background streams or model training.
func BinanceUSDTPerpetualSymbols(ctx context.Context) ([]ContractSymbol, error) {
	info, err := cachedBinanceExchangeInfo(ctx)
	if err != nil {
		return nil, err
	}
	tradable := tradableUSDT(info)
	rows := make([]ContractSymbol, 0, len(tradable))
	for symbol, base := range tradable {
		rows = append(rows, ContractSymbol{Symbol: symbol, BaseAsset: base})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Symbol < rows[j].Symbol })
	if len(rows) == 0 {
		return nil, errNoTopSymbols
	}
	return rows, nil
}

// BinanceUSDTPerpetualSymbolSet returns the currently tradable Binance
// USDⓈ-M perpetual symbols without requiring a ticker volume. It is used for
// validating protected position/order exceptions.
func BinanceUSDTPerpetualSymbolSet(ctx context.Context) (map[string]struct{}, error) {
	info, err := cachedBinanceExchangeInfo(ctx)
	if err != nil {
		return nil, err
	}
	tradable := tradableUSDT(info)
	if len(tradable) == 0 {
		return nil, errNoTopSymbols
	}
	set := make(map[string]struct{}, len(tradable))
	for symbol := range tradable {
		set[symbol] = struct{}{}
	}
	return set, nil
}

// rankUSDT turns raw 24 hour tickers into ranked USDT perpetual entries. It is
// pure so the ranking rule is testable without a network call.
func rankUSDT(tickers []topSymbolTicker, tradable map[string]string, limit int, at time.Time) []TopSymbol {
	rows := make([]TopSymbol, 0, len(tickers))
	for _, t := range tickers {
		symbol := strings.ToUpper(strings.TrimSpace(t.Symbol))
		if !strings.HasSuffix(symbol, "USDT") || symbol == "USDT" {
			continue
		}
		if len(tradable) > 0 {
			if _, ok := tradable[symbol]; !ok {
				continue
			}
		}
		quote := f(t.QuoteVolume)
		if quote <= 0 {
			continue
		}
		rows = append(rows, TopSymbol{Symbol: symbol, BaseAsset: tradable[symbol], QuoteVolumeUSD: quote, TradeVolume: f(t.Volume), ChangePercent: f(t.Change), LastPrice: f(t.LastPrice)})
	}
	rows = sortTopSymbols(rows)
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	// AlwaysWatch is re-added after the cut so BTCUSDT and ETHUSDT survive a
	// volume collapse, then the list is re-ordered and re-ranked.
	rows = appendAlwaysWatch(rows, at)
	for i := range rows {
		rows[i].Rank = i + 1
		rows[i].RefreshedAt = at.UTC()
	}
	return rows
}

// appendAlwaysWatch keeps BTCUSDT and ETHUSDT present even when their 24 hour
// volume dropped out of the ranking, then restores volume order.
func appendAlwaysWatch(rows []TopSymbol, at time.Time) []TopSymbol {
	for _, required := range AlwaysWatch {
		found := false
		for _, r := range rows {
			if r.Symbol == required {
				found = true
				break
			}
		}
		if !found {
			rows = append(rows, TopSymbol{Symbol: required, BaseAsset: strings.TrimSuffix(required, "USDT"), RefreshedAt: at.UTC()})
		}
	}
	sortTopSymbols(rows)
	return rows
}

func sortTopSymbols(rows []TopSymbol) []TopSymbol {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].QuoteVolumeUSD != rows[j].QuoteVolumeUSD {
			return rows[i].QuoteVolumeUSD > rows[j].QuoteVolumeUSD
		}
		return rows[i].Symbol < rows[j].Symbol
	})
	return rows
}

// BinanceTopUSDTPerpetuals ranks Binance USDT quoted perpetuals by rolling 24
// hour quote volume and returns the top limit entries plus AlwaysWatch. Both
// endpoints are public; a failure is returned instead of falling back to a stale
// hardcoded list so the alert page can show the real data state.
func BinanceTopUSDTPerpetuals(ctx context.Context, limit int) ([]TopSymbol, error) {
	if limit <= 0 {
		limit = 50
	}
	tradable := map[string]string{}
	// exchangeInfo only refines the tradable filter, so its failure is not fatal.
	if info, err := cachedBinanceExchangeInfo(ctx); err == nil {
		tradable = tradableUSDT(info)
	}
	tickers, err := cachedBinanceTickers(ctx)
	if err != nil {
		return nil, err
	}
	rows := rankUSDT(tickers, tradable, limit, time.Now())
	if len(rows) == 0 {
		return nil, errNoTopSymbols
	}
	return rows, nil
}

// BinanceTopTurnoverUSDTPerpetuals returns the actual turnover-ranked market
// scope used to select order-eligible Binance symbols. Unlike the alert watch
// ranking, it does not append BTC/ETH outside the requested limit and excludes
// stablecoin and metal-base contracts from the order ranking. A zero limit
// returns the full eligible ranking.
func BinanceTopTurnoverUSDTPerpetuals(ctx context.Context, limit int) ([]TopSymbol, error) {
	if limit < 0 {
		return nil, errNoTopSymbols
	}
	info, err := cachedBinanceExchangeInfo(ctx)
	if err != nil {
		return nil, err
	}
	tickers, err := cachedBinanceTickers(ctx)
	if err != nil {
		return nil, err
	}
	rows := rankTurnoverUSDT(tickers, tradableUSDT(info), limit, time.Now())
	if len(rows) == 0 {
		return nil, errNoTopSymbols
	}
	return rows, nil
}

func rankTurnoverUSDT(tickers []topSymbolTicker, tradable map[string]string, limit int, at time.Time) []TopSymbol {
	all := rankUSDT(tickers, tradable, 0, at)
	rows := make([]TopSymbol, 0, len(all))
	for _, row := range all {
		if row.QuoteVolumeUSD <= 0 || excludedTurnoverRankingBase(row.BaseAsset, row.Symbol) {
			continue
		}
		rows = append(rows, row)
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	for i := range rows {
		rows[i].Rank = i + 1
		rows[i].RefreshedAt = at.UTC()
	}
	return rows
}

func excludedTurnoverRankingBase(base, symbol string) bool {
	base = strings.ToUpper(strings.TrimSpace(base))
	if base == "" {
		base = strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(symbol)), "USDT")
	}
	switch base {
	case "BUSD", "DAI", "FDUSD", "FRAX", "PYUSD", "RLUSD", "TUSD", "USD1", "USDC", "USDD", "USDE", "USDP", "USDS", "USDT", "PAXG":
		return true
	default:
		return strings.HasPrefix(base, "XAU") || strings.HasPrefix(base, "XAG")
	}
}

// BinanceTopConfiguredUSDTPerpetuals ranks only the supplied Binance USDT
// perpetual symbols by the current public 24 hour quote volume. It shares the
// exchange-info and ticker caches with the normal alert ranking, but never
// adds AlwaysWatch symbols on behalf of a tenant whose configuration omitted
// them.
func BinanceTopConfiguredUSDTPerpetuals(ctx context.Context, configured []string, limit int) ([]TopSymbol, error) {
	if limit <= 0 {
		limit = 50
	}
	allowed := make(map[string]struct{}, len(configured))
	for _, raw := range configured {
		symbol := strings.ToUpper(strings.TrimSpace(raw))
		if symbol != "" {
			allowed[symbol] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil, errNoTopSymbols
	}
	info, err := cachedBinanceExchangeInfo(ctx)
	if err != nil {
		return nil, err
	}
	tradable := tradableUSDT(info)
	tickers, err := cachedBinanceTickers(ctx)
	if err != nil {
		return nil, err
	}
	all := rankUSDT(tickers, tradable, 0, time.Now())
	rows := rankConfiguredUSDT(all, allowed, limit)
	if len(rows) == 0 {
		return nil, errNoTopSymbols
	}
	return rows, nil
}

func rankConfiguredUSDT(all []TopSymbol, allowed map[string]struct{}, limit int) []TopSymbol {
	rows := make([]TopSymbol, 0, len(all))
	for _, row := range all {
		if _, ok := allowed[row.Symbol]; !ok {
			continue
		}
		rows = append(rows, row)
	}
	if len(rows) > limit {
		rows = rows[:limit]
	}
	for i := range rows {
		rows[i].Rank = i + 1
	}
	return rows
}

func cachedBinanceExchangeInfo(ctx context.Context) (topSymbolExchangeInfo, error) {
	for {
		binancePublicMetadataCache.Lock()
		if time.Since(binancePublicMetadataCache.infoAt) < binanceExchangeInfoCacheTTL && len(binancePublicMetadataCache.info.Symbols) > 0 {
			value := binancePublicMetadataCache.info
			binancePublicMetadataCache.Unlock()
			return value, nil
		}
		if binancePublicMetadataCache.infoLoading != nil {
			loading := binancePublicMetadataCache.infoLoading
			binancePublicMetadataCache.Unlock()
			select {
			case <-ctx.Done():
				return topSymbolExchangeInfo{}, ctx.Err()
			case <-loading:
				continue
			}
		}
		binancePublicMetadataCache.infoLoading = make(chan struct{})
		loading := binancePublicMetadataCache.infoLoading
		binancePublicMetadataCache.Unlock()

		var value topSymbolExchangeInfo
		err := newHTTP().get(ctx, binanceFuturesBase+"/fapi/v1/exchangeInfo", &value)
		binancePublicMetadataCache.Lock()
		if err == nil {
			binancePublicMetadataCache.info = value
			binancePublicMetadataCache.infoAt = time.Now().UTC()
		}
		close(loading)
		binancePublicMetadataCache.infoLoading = nil
		binancePublicMetadataCache.Unlock()
		return value, err
	}
}

func binanceSymbolTickSize(ctx context.Context, symbol string) (float64, error) {
	info, err := cachedBinanceExchangeInfo(ctx)
	if err != nil {
		return 0, err
	}
	for _, entry := range info.Symbols {
		if !strings.EqualFold(entry.Symbol, symbol) {
			continue
		}
		for _, filter := range entry.Filters {
			if filter.Type == "PRICE_FILTER" {
				if tick := f(filter.Tick); tick > 0 {
					return tick, nil
				}
			}
		}
		break
	}
	return 0, fmt.Errorf("no price tick for %s", symbol)
}

func cachedBinanceTickers(ctx context.Context) ([]topSymbolTicker, error) {
	for {
		binancePublicMetadataCache.Lock()
		if time.Since(binancePublicMetadataCache.tickersAt) < binanceTickerCacheTTL && len(binancePublicMetadataCache.tickers) > 0 {
			value := append([]topSymbolTicker(nil), binancePublicMetadataCache.tickers...)
			binancePublicMetadataCache.Unlock()
			return value, nil
		}
		if binancePublicMetadataCache.tickerLoading != nil {
			loading := binancePublicMetadataCache.tickerLoading
			binancePublicMetadataCache.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-loading:
				continue
			}
		}
		binancePublicMetadataCache.tickerLoading = make(chan struct{})
		loading := binancePublicMetadataCache.tickerLoading
		binancePublicMetadataCache.Unlock()

		var value []topSymbolTicker
		err := newHTTP().get(ctx, binanceFuturesBase+"/fapi/v1/ticker/24hr", &value)
		binancePublicMetadataCache.Lock()
		if err == nil {
			binancePublicMetadataCache.tickers = append([]topSymbolTicker(nil), value...)
			binancePublicMetadataCache.tickersAt = time.Now().UTC()
		}
		close(loading)
		binancePublicMetadataCache.tickerLoading = nil
		binancePublicMetadataCache.Unlock()
		return value, err
	}
}

// TopSymbolNames returns the symbol list of a ranked set.
func TopSymbolNames(rows []TopSymbol) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Symbol)
	}
	return out
}
