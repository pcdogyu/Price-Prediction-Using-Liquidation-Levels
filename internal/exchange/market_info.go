package exchange

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func number(value string) *float64 {
	v, e := strconv.ParseFloat(value, 64)
	if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}
func EstimateNetPosition(oi, ratio *float64) *float64 {
	if oi == nil || ratio == nil || *oi < 0 || *ratio <= 0 {
		return nil
	}
	v := *oi * (*ratio - 1) / (*ratio + 1)
	return &v
}

const binanceLiveMarketCacheTTL = 30 * time.Second
const binancePerSymbolMetricCacheTTL = 5 * time.Minute

type binancePerSymbolMetricCacheEntry struct {
	value     any
	fetchedAt time.Time
	loading   chan struct{}
}

type binanceOpenInterestSnapshot struct {
	OpenInterest string `json:"openInterest"`
}

type binanceRatioSnapshot struct {
	Ratio     string `json:"longShortRatio"`
	Timestamp int64  `json:"timestamp"`
}

var binancePerSymbolMetricCache = struct {
	sync.Mutex
	entries map[string]*binancePerSymbolMetricCacheEntry
}{entries: make(map[string]*binancePerSymbolMetricCacheEntry)}

func cachedBinancePerSymbolMetric[T any](ctx context.Context, key string, fetch func() (T, error)) (T, error) {
	var zero T
	for {
		now := time.Now().UTC()
		binancePerSymbolMetricCache.Lock()
		entry := binancePerSymbolMetricCache.entries[key]
		if entry != nil && now.Sub(entry.fetchedAt) < binancePerSymbolMetricCacheTTL {
			value, ok := entry.value.(T)
			binancePerSymbolMetricCache.Unlock()
			if !ok {
				return zero, fmt.Errorf("Binance metric cache type mismatch for %s", key)
			}
			return value, nil
		}
		if entry != nil && entry.loading != nil {
			loading := entry.loading
			binancePerSymbolMetricCache.Unlock()
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-loading:
				continue
			}
		}
		if entry == nil {
			entry = &binancePerSymbolMetricCacheEntry{}
			binancePerSymbolMetricCache.entries[key] = entry
		}
		entry.loading = make(chan struct{})
		loading := entry.loading
		binancePerSymbolMetricCache.Unlock()

		value, err := fetch()
		binancePerSymbolMetricCache.Lock()
		if err == nil {
			entry.value = value
			entry.fetchedAt = time.Now().UTC()
		}
		entry.loading = nil
		close(loading)
		binancePerSymbolMetricCache.Unlock()
		if err != nil {
			return zero, err
		}
		return value, nil
	}
}

type binancePremiumIndexSnapshot struct {
	Symbol  string `json:"symbol"`
	Mark    string `json:"markPrice"`
	Funding string `json:"lastFundingRate"`
	Next    int64  `json:"nextFundingTime"`
}

type binanceBookTickerSnapshot struct {
	Symbol string `json:"symbol"`
	Bid    string `json:"bidPrice"`
	Ask    string `json:"askPrice"`
}

var binanceLiveMarketCache struct {
	sync.Mutex
	premium      map[string]binancePremiumIndexSnapshot
	premiumAt    time.Time
	premiumLoad  chan struct{}
	premiumRetry time.Time
	premiumErr   error
	book         map[string]binanceBookTickerSnapshot
	bookAt       time.Time
	bookLoad     chan struct{}
	bookRetry    time.Time
	bookErr      error
}

func cachedBinancePremiumIndex(ctx context.Context) (map[string]binancePremiumIndexSnapshot, error) {
	for {
		now := time.Now().UTC()
		binanceLiveMarketCache.Lock()
		if len(binanceLiveMarketCache.premium) > 0 && now.Sub(binanceLiveMarketCache.premiumAt) < binanceLiveMarketCacheTTL {
			value := cloneBinancePremiumIndex(binanceLiveMarketCache.premium)
			binanceLiveMarketCache.Unlock()
			return value, nil
		}
		if binanceLiveMarketCache.premiumLoad != nil {
			loading := binanceLiveMarketCache.premiumLoad
			binanceLiveMarketCache.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-loading:
				continue
			}
		}
		if now.Before(binanceLiveMarketCache.premiumRetry) {
			value := cloneBinancePremiumIndex(binanceLiveMarketCache.premium)
			err := binanceLiveMarketCache.premiumErr
			binanceLiveMarketCache.Unlock()
			if len(value) > 0 {
				return value, nil
			}
			return nil, err
		}
		binanceLiveMarketCache.premiumLoad = make(chan struct{})
		loading := binanceLiveMarketCache.premiumLoad
		binanceLiveMarketCache.Unlock()

		var rows []binancePremiumIndexSnapshot
		err := newHTTP().get(ctx, binanceFuturesBase+"/fapi/v1/premiumIndex", &rows)
		if err == nil && len(rows) == 0 {
			err = fmt.Errorf("Binance premiumIndex returned no rows")
		}
		binanceLiveMarketCache.Lock()
		if err == nil {
			value := make(map[string]binancePremiumIndexSnapshot, len(rows))
			for _, row := range rows {
				value[strings.ToUpper(strings.TrimSpace(row.Symbol))] = row
			}
			binanceLiveMarketCache.premium = value
			binanceLiveMarketCache.premiumAt = time.Now().UTC()
			binanceLiveMarketCache.premiumErr = nil
			binanceLiveMarketCache.premiumRetry = time.Time{}
		} else {
			binanceLiveMarketCache.premiumErr = err
			binanceLiveMarketCache.premiumRetry = time.Now().UTC().Add(5 * time.Second)
		}
		binanceLiveMarketCache.premiumLoad = nil
		close(loading)
		value := cloneBinancePremiumIndex(binanceLiveMarketCache.premium)
		binanceLiveMarketCache.Unlock()
		if len(value) > 0 {
			return value, nil
		}
		return nil, err
	}
}

func cachedBinanceBookTicker(ctx context.Context) (map[string]binanceBookTickerSnapshot, error) {
	for {
		now := time.Now().UTC()
		binanceLiveMarketCache.Lock()
		if len(binanceLiveMarketCache.book) > 0 && now.Sub(binanceLiveMarketCache.bookAt) < binanceLiveMarketCacheTTL {
			value := cloneBinanceBookTicker(binanceLiveMarketCache.book)
			binanceLiveMarketCache.Unlock()
			return value, nil
		}
		if binanceLiveMarketCache.bookLoad != nil {
			loading := binanceLiveMarketCache.bookLoad
			binanceLiveMarketCache.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-loading:
				continue
			}
		}
		if now.Before(binanceLiveMarketCache.bookRetry) {
			value := cloneBinanceBookTicker(binanceLiveMarketCache.book)
			err := binanceLiveMarketCache.bookErr
			binanceLiveMarketCache.Unlock()
			if len(value) > 0 {
				return value, nil
			}
			return nil, err
		}
		binanceLiveMarketCache.bookLoad = make(chan struct{})
		loading := binanceLiveMarketCache.bookLoad
		binanceLiveMarketCache.Unlock()

		var rows []binanceBookTickerSnapshot
		err := newHTTP().get(ctx, binanceFuturesBase+"/fapi/v1/ticker/bookTicker", &rows)
		if err == nil && len(rows) == 0 {
			err = fmt.Errorf("Binance bookTicker returned no rows")
		}
		binanceLiveMarketCache.Lock()
		if err == nil {
			value := make(map[string]binanceBookTickerSnapshot, len(rows))
			for _, row := range rows {
				value[strings.ToUpper(strings.TrimSpace(row.Symbol))] = row
			}
			binanceLiveMarketCache.book = value
			binanceLiveMarketCache.bookAt = time.Now().UTC()
			binanceLiveMarketCache.bookErr = nil
			binanceLiveMarketCache.bookRetry = time.Time{}
		} else {
			binanceLiveMarketCache.bookErr = err
			binanceLiveMarketCache.bookRetry = time.Now().UTC().Add(5 * time.Second)
		}
		binanceLiveMarketCache.bookLoad = nil
		close(loading)
		value := cloneBinanceBookTicker(binanceLiveMarketCache.book)
		binanceLiveMarketCache.Unlock()
		if len(value) > 0 {
			return value, nil
		}
		return nil, err
	}
}

func cloneBinancePremiumIndex(value map[string]binancePremiumIndexSnapshot) map[string]binancePremiumIndexSnapshot {
	clone := make(map[string]binancePremiumIndexSnapshot, len(value))
	for symbol, row := range value {
		clone[symbol] = row
	}
	return clone
}

func cloneBinanceBookTicker(value map[string]binanceBookTickerSnapshot) map[string]binanceBookTickerSnapshot {
	clone := make(map[string]binanceBookTickerSnapshot, len(value))
	for symbol, row := range value {
		clone[symbol] = row
	}
	return clone
}

func BinanceMarketMetric(ctx context.Context, symbol string) domain.MarketMetric {
	m := domain.MarketMetric{Symbol: symbol, Time: time.Now().UTC().Truncate(time.Minute), Warnings: []string{}}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	h := newHTTP()
	premiumRows, premiumErr := cachedBinancePremiumIndex(ctx)
	if premiumErr != nil {
		m.Warnings = append(m.Warnings, premiumErr.Error())
	}
	if premium, ok := premiumRows[symbol]; ok {
		m.MarkPrice = number(premium.Mark)
		m.FundingRate = number(premium.Funding)
		if premium.Next > 0 {
			t := time.UnixMilli(premium.Next).UTC()
			m.NextFunding = &t
		}
	}
	tickerRows, tickerErr := cachedBinanceTickers(ctx)
	if tickerErr != nil {
		m.Warnings = append(m.Warnings, tickerErr.Error())
	}
	var ticker topSymbolTicker
	for _, row := range tickerRows {
		if strings.EqualFold(row.Symbol, symbol) {
			ticker = row
			break
		}
	}
	if ticker.Symbol != "" {
		m.Change24h = number(ticker.Change)
		if m.Change24h != nil {
			*m.Change24h /= 100
		}
		m.Volume24hUSD = number(ticker.Volume)
		m.High24h = number(ticker.High)
		m.Low24h = number(ticker.Low)
	}
	bookRows, bookErr := cachedBinanceBookTicker(ctx)
	if bookErr != nil {
		m.Warnings = append(m.Warnings, bookErr.Error())
	}
	if book, ok := bookRows[symbol]; ok {
		m.BestBid = number(book.Bid)
		m.BestAsk = number(book.Ask)
	}
	oi, oiErr := cachedBinancePerSymbolMetric(ctx, "openInterest:"+symbol, func() (binanceOpenInterestSnapshot, error) {
		var value binanceOpenInterestSnapshot
		err := h.get(ctx, binanceFuturesBase+"/fapi/v1/openInterest?symbol="+url.QueryEscape(symbol), &value)
		return value, err
	})
	if oiErr != nil {
		m.Warnings = append(m.Warnings, oiErr.Error())
	} else {
		m.OIQuantity = number(oi.OpenInterest)
		if m.OIQuantity != nil && m.MarkPrice != nil {
			v := *m.OIQuantity * *m.MarkPrice
			m.OIUSD = &v
		}
	}
	for _, top := range []bool{false, true} {
		path := "globalLongShortAccountRatio"
		if top {
			path = "topLongShortPositionRatio"
		}
		ratios, ratioErr := cachedBinancePerSymbolMetric(ctx, path+":"+symbol, func() ([]binanceRatioSnapshot, error) {
			var rows []binanceRatioSnapshot
			err := h.get(ctx, binanceFuturesBase+"/futures/data/"+path+"?symbol="+url.QueryEscape(symbol)+"&period=5m&limit=1", &rows)
			return rows, err
		})
		if ratioErr == nil && len(ratios) > 0 && time.Since(time.UnixMilli(ratios[0].Timestamp)) < 10*time.Minute {
			v := number(ratios[0].Ratio)
			if top {
				m.TopPositionRatio = v
			} else {
				m.AccountRatio = v
			}
		} else {
			if ratioErr != nil {
				m.Warnings = append(m.Warnings, ratioErr.Error())
			} else {
				m.Warnings = append(m.Warnings, path+": 数据缺失或超过 10 分钟")
			}
		}
	}
	m.NetPositionUSD = EstimateNetPosition(m.OIUSD, m.TopPositionRatio)
	return m
}

// BinanceOpenInterestHistory fetches the latest available 5-minute OI history
// point for one symbol. The market-info collector calls it once per minute;
// Binance may return the same point until the next 5-minute bucket closes.
func BinanceOpenInterestHistory(ctx context.Context, symbol string) (domain.MarketMetric, bool, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if symbol == "" {
		return domain.MarketMetric{}, false, fmt.Errorf("symbol is required")
	}
	type historySnapshot struct {
		Timestamp int64  `json:"timestamp"`
		OIUSD     string `json:"sumOpenInterestValue"`
		Quantity  string `json:"sumOpenInterest"`
	}
	rows, err := cachedBinancePerSymbolMetric(ctx, "openInterestHist:"+symbol, func() ([]historySnapshot, error) {
		var value []historySnapshot
		endpoint := binanceFuturesBase + "/futures/data/openInterestHist?symbol=" + url.QueryEscape(symbol) + "&period=5m&limit=1"
		fetchErr := newHTTP().get(ctx, endpoint, &value)
		return value, fetchErr
	})
	if err != nil {
		return domain.MarketMetric{}, false, err
	}
	if len(rows) == 0 {
		return domain.MarketMetric{}, false, nil
	}
	return domain.MarketMetric{
		Symbol:     symbol,
		Time:       time.UnixMilli(rows[0].Timestamp).UTC(),
		OIUSD:      number(rows[0].OIUSD),
		OIQuantity: number(rows[0].Quantity),
	}, true, nil
}

func BinanceMetricHistory(ctx context.Context, symbol string, from, until time.Time, sink func(context.Context, domain.MarketMetric) error) (int, error) {
	h := newHTTP()
	until = until.UTC().Truncate(5 * time.Minute)
	from = from.UTC().Truncate(5 * time.Minute)
	// The historical endpoint rejects timestamps even slightly older than 30
	// days. Leave an hour of margin for request time and server clock skew.
	retentionFloor := until.Add(-30 * 24 * time.Hour).Add(time.Hour)
	if from.Before(retentionFloor) {
		from = retentionFloor.Truncate(5 * time.Minute)
	}
	if !from.Before(until) {
		return 0, nil
	}
	rowsWritten := 0
	for _, kind := range []string{"openInterestHist", "globalLongShortAccountRatio", "topLongShortPositionRatio"} {
		for start := from; start.Before(until); {
			end := start.Add(499 * 5 * time.Minute)
			if end.After(until) {
				end = until
			}
			var rows []struct {
				Time     int64  `json:"timestamp"`
				OI       string `json:"sumOpenInterestValue"`
				Quantity string `json:"sumOpenInterest"`
				Ratio    string `json:"longShortRatio"`
			}
			url := fmt.Sprintf("https://fapi.binance.com/futures/data/%s?symbol=%s&period=5m&limit=500&startTime=%d&endTime=%d", kind, symbol, start.UnixMilli(), end.UnixMilli())
			if err := h.get(ctx, url, &rows); err != nil {
				return rowsWritten, err
			}
			if len(rows) == 0 {
				break
			}
			for _, r := range rows {
				m := domain.MarketMetric{Symbol: symbol, Time: time.UnixMilli(r.Time).UTC()}
				switch kind {
				case "openInterestHist":
					m.OIUSD = number(r.OI)
					m.OIQuantity = number(r.Quantity)
				case "globalLongShortAccountRatio":
					m.AccountRatio = number(r.Ratio)
				case "topLongShortPositionRatio":
					m.TopPositionRatio = number(r.Ratio)
				}
				if sink != nil {
					if err := sink(ctx, m); err != nil {
						return rowsWritten, err
					}
				}
				rowsWritten++
			}
			next := time.UnixMilli(rows[len(rows)-1].Time).UTC().Add(time.Millisecond)
			if !next.After(start) {
				break
			}
			start = next
			select {
			case <-ctx.Done():
				return rowsWritten, ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	return rowsWritten, nil
}

type OptionContract struct {
	Symbol     string  `json:"symbol"`
	Underlying string  `json:"underlying"`
	Side       string  `json:"side"`
	Strike     string  `json:"strikePrice"`
	Unit       float64 `json:"unit"`
	Expiry     int64   `json:"expiryDate"`
	Status     string  `json:"status"`
}
type OptionExposure struct {
	Contract     OptionContract
	Gamma        float64
	Delta        *float64
	OI           float64
	IV           *float64
	InterestRate *float64
}

type binanceOptionMark struct {
	Symbol       string `json:"symbol"`
	Delta        string `json:"delta"`
	Gamma        string `json:"gamma"`
	IV           string `json:"markIV"`
	InterestRate string `json:"riskFreeInterest"`
}

var binanceGammaMetadataCache struct {
	sync.Mutex
	meta         []OptionContract
	metaAt       time.Time
	metaLoading  chan struct{}
	marks        []binanceOptionMark
	marksAt      time.Time
	marksLoading chan struct{}
}

const binanceGammaMetadataCacheTTL = 5 * time.Minute

func BuildGamma(symbol string, spot float64, rows []OptionExposure, at time.Time) domain.GammaView {
	g := domain.GammaView{Symbol: symbol, State: "ok", Time: at, SpotPrice: spot, Levels: []domain.GammaLevel{}, Expiries: []domain.GammaExpiry{}, Warnings: []string{}, Method: "Binance Options Gamma × OI × 合约单位 × 标的指数价格² × 1%；CALL 正、PUT 负。公开期权链估算，不代表做市商真实净仓。"}
	levels := map[float64]domain.GammaLevel{}
	byExpiry := map[string]map[float64]domain.GammaLevel{}
	expiries := map[string]domain.GammaExpiry{}
	for _, r := range rows {
		strike := f(r.Contract.Strike)
		if strike <= 0 || r.Contract.Unit <= 0 || r.Gamma < 0 || r.OI < 0 {
			continue
		}
		v := r.Gamma * r.OI * r.Contract.Unit * spot * spot * .01
		sign := 1.
		if r.Contract.Side == "PUT" {
			sign = -1
		}
		l := levels[strike]
		l.Strike = strike
		if sign > 0 {
			l.CallOI += r.OI * r.Contract.Unit
		} else {
			l.PutOI += r.OI * r.Contract.Unit
		}
		l.NetGEXUSD += v * sign
		l.AbsoluteGEXUSD += v
		levels[strike] = l
		exp := time.UnixMilli(r.Contract.Expiry).UTC().Format("2006-01-02")
		if byExpiry[exp] == nil {
			byExpiry[exp] = map[float64]domain.GammaLevel{}
		}
		pos := byExpiry[exp][strike]
		if sign > 0 {
			pos.CallOI += r.OI * r.Contract.Unit
		} else {
			pos.PutOI += r.OI * r.Contract.Unit
		}
		byExpiry[exp][strike] = pos
		e := expiries[exp]
		e.Expiry = exp
		e.Contracts++
		e.NetGEXUSD += v * sign
		expiries[exp] = e
		g.Contracts++
		g.NetGEXUSD += v * sign
		g.AbsoluteGEXUSD += v
	}
	g.MaxPain = map[string]float64{}
	for exp, positions := range byExpiry {
		if price := maxPainStrike(positions); price > 0 {
			g.MaxPain[exp] = price
		}
	}
	maxExposure := 0.
	for _, l := range levels {
		g.Levels = append(g.Levels, l)
		if l.AbsoluteGEXUSD > maxExposure || (l.AbsoluteGEXUSD == maxExposure && g.GammaWall != nil && l.Strike < *g.GammaWall) {
			v := l.Strike
			g.GammaWall = &v
			maxExposure = l.AbsoluteGEXUSD
		}
	}
	for _, e := range expiries {
		g.Expiries = append(g.Expiries, e)
	}
	sort.Slice(g.Levels, func(i, j int) bool { return g.Levels[i].Strike < g.Levels[j].Strike })
	sort.Slice(g.Expiries, func(i, j int) bool { return g.Expiries[i].Expiry < g.Expiries[j].Expiry })
	g.DeltaExposure = buildDeltaExposure(rows, spot, len(rows))
	if g.Contracts == 0 {
		g.State = "unavailable"
	}
	buildGammaFlip(&g, rows, at)
	g.ATMIV24h = atmIV24h(spot, rows, at)
	return g
}

// The convex payout slope starts at -total puts and rises by put+call
// interest at each strike. The first non-negative slope minimizes payout.
func maxPainStrike(levels map[float64]domain.GammaLevel) float64 {
	var strikes []float64
	for k := range levels {
		strikes = append(strikes, k)
	}
	sort.Float64s(strikes)
	var puts, total, seen float64
	for _, k := range strikes {
		l := levels[k]
		puts += l.PutOI
		total += l.CallOI + l.PutOI
	}
	if total == 0 {
		return 0
	}
	for _, k := range strikes {
		l := levels[k]
		seen += l.CallOI + l.PutOI
		if seen+1e-12*total >= puts {
			return k
		}
	}
	return 0
}

const deltaExposureMethod = "DEX = Σ(期权 Delta × OI × 合约单位 × 标的指数价格)。正值表示期权链净正 Delta，做市商短期权代理下对应买入标的；负值对应卖出。公开 OI 不含持仓方向，因此仅作方向性对冲敞口估算，不代表做市商真实净仓。"

func buildDeltaExposure(rows []OptionExposure, spot float64, expected int) domain.DeltaExposureView {
	d := domain.DeltaExposureView{State: "unavailable", ExpectedContracts: expected, Method: deltaExposureMethod, Warnings: []string{}}
	if !finite(spot) || spot <= 0 {
		d.Warnings = append(d.Warnings, "标的指数价格不可用")
		return d
	}
	for _, row := range rows {
		strike := f(row.Contract.Strike)
		if row.Delta == nil || !finite(*row.Delta) || !finite(row.OI) || row.OI < 0 || !finite(row.Contract.Unit) || row.Contract.Unit <= 0 || strike <= 0 {
			continue
		}
		value := *row.Delta * row.OI * row.Contract.Unit * spot
		if !finite(value) {
			continue
		}
		d.NetUSD += value
		d.GrossUSD += math.Abs(value)
		d.Contracts++
	}
	d.HedgeUSD = math.Abs(d.NetUSD)
	switch {
	case d.NetUSD > 0:
		d.HedgeSide = "buy"
	case d.NetUSD < 0:
		d.HedgeSide = "sell"
	default:
		d.HedgeSide = "neutral"
	}
	switch {
	case d.Contracts == 0:
		d.State = "unavailable"
	case expected > 0 && d.Contracts < expected:
		d.State = "partial"
		d.Warnings = append(d.Warnings, fmt.Sprintf("DEX 数据覆盖不足：%d/%d 个合约", d.Contracts, expected))
	default:
		d.State = "ok"
	}
	return d
}

func BinanceGamma(ctx context.Context, symbol string) (domain.GammaView, error) {
	h := newHTTP()
	at := time.Now().UTC()
	meta, err := cachedBinanceOptionMeta(ctx, h)
	if err != nil {
		return domain.GammaView{}, err
	}
	contracts := []OptionContract{}
	expirations := map[string]bool{}
	for _, c := range meta {
		if c.Underlying == symbol && c.Status == "TRADING" && c.Expiry > at.UnixMilli() {
			contracts = append(contracts, c)
			expirations[time.UnixMilli(c.Expiry).UTC().Format("060102")] = true
		}
	}
	var index struct {
		Price string `json:"indexPrice"`
	}
	if err := h.get(ctx, "https://eapi.binance.com/eapi/v1/index?underlying="+symbol, &index); err != nil {
		return domain.GammaView{}, err
	}
	spot := f(index.Price)
	if spot <= 0 {
		return domain.GammaView{}, fmt.Errorf("invalid option index for %s", symbol)
	}
	marks, err := cachedBinanceOptionMarks(ctx, h)
	if err != nil {
		return domain.GammaView{}, err
	}
	gammas := map[string]float64{}
	deltas := map[string]*float64{}
	ivs := map[string]*float64{}
	rates := map[string]*float64{}
	for _, m := range marks {
		deltas[m.Symbol] = number(m.Delta)
		if v := number(m.Gamma); v != nil {
			gammas[m.Symbol] = *v
		}
		ivs[m.Symbol] = number(m.IV)
		rates[m.Symbol] = number(m.InterestRate)
	}
	oi := map[string]float64{}
	warnings := []string{}
	for exp := range expirations {
		var rows []struct {
			Symbol string `json:"symbol"`
			OI     string `json:"sumOpenInterest"`
			Time   string `json:"timestamp"`
		}
		url := "https://eapi.binance.com/eapi/v1/openInterest?underlyingAsset=" + strings.TrimSuffix(symbol, "USDT") + "&expiration=" + exp
		if err := h.get(ctx, url, &rows); err != nil {
			warnings = append(warnings, "到期日 "+exp+" 持仓量不可用")
			continue
		}
		for _, r := range rows {
			if v := number(r.OI); v != nil {
				stamp, _ := strconv.ParseInt(r.Time, 10, 64)
				if stamp > 0 && at.Sub(time.UnixMilli(stamp)) < 15*time.Minute {
					oi[r.Symbol] = *v
				}
			}
		}
	}
	rows := []OptionExposure{}
	for _, c := range contracts {
		gamma, gm := gammas[c.Symbol]
		quantity, ok := oi[c.Symbol]
		if gm && ok {
			rows = append(rows, OptionExposure{Contract: c, Gamma: gamma, Delta: deltas[c.Symbol], OI: quantity, IV: ivs[c.Symbol], InterestRate: rates[c.Symbol]})
		}
	}
	g := BuildGamma(symbol, spot, rows, at)
	g.ExpectedContracts = len(contracts)
	g.DeltaExposure = buildDeltaExposure(rows, spot, len(contracts))
	g.Warnings = warnings
	if len(rows) < len(contracts) {
		g.Warnings = append(g.Warnings, fmt.Sprintf("期权链不完整：%d/%d 个合约", len(rows), len(contracts)))
		if g.Contracts > 0 {
			g.State = "partial"
		}
		if g.FlipState == "ok" {
			g.FlipState = "partial"
		}
	}
	return g, nil
}

func cachedBinanceOptionMeta(ctx context.Context, h httpClient) ([]OptionContract, error) {
	for {
		binanceGammaMetadataCache.Lock()
		if time.Since(binanceGammaMetadataCache.metaAt) < binanceGammaMetadataCacheTTL && len(binanceGammaMetadataCache.meta) > 0 {
			value := append([]OptionContract(nil), binanceGammaMetadataCache.meta...)
			binanceGammaMetadataCache.Unlock()
			return value, nil
		}
		if binanceGammaMetadataCache.metaLoading != nil {
			loading := binanceGammaMetadataCache.metaLoading
			binanceGammaMetadataCache.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-loading:
				continue
			}
		}
		binanceGammaMetadataCache.metaLoading = make(chan struct{})
		loading := binanceGammaMetadataCache.metaLoading
		binanceGammaMetadataCache.Unlock()
		var response struct {
			Symbols []OptionContract `json:"optionSymbols"`
		}
		err := h.get(ctx, "https://eapi.binance.com/eapi/v1/exchangeInfo", &response)
		binanceGammaMetadataCache.Lock()
		if err == nil {
			binanceGammaMetadataCache.meta = append([]OptionContract(nil), response.Symbols...)
			binanceGammaMetadataCache.metaAt = time.Now().UTC()
		}
		close(loading)
		binanceGammaMetadataCache.metaLoading = nil
		binanceGammaMetadataCache.Unlock()
		return response.Symbols, err
	}
}

func cachedBinanceOptionMarks(ctx context.Context, h httpClient) ([]binanceOptionMark, error) {
	for {
		binanceGammaMetadataCache.Lock()
		if time.Since(binanceGammaMetadataCache.marksAt) < binanceGammaMetadataCacheTTL && len(binanceGammaMetadataCache.marks) > 0 {
			value := append([]binanceOptionMark(nil), binanceGammaMetadataCache.marks...)
			binanceGammaMetadataCache.Unlock()
			return value, nil
		}
		if binanceGammaMetadataCache.marksLoading != nil {
			loading := binanceGammaMetadataCache.marksLoading
			binanceGammaMetadataCache.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-loading:
				continue
			}
		}
		binanceGammaMetadataCache.marksLoading = make(chan struct{})
		loading := binanceGammaMetadataCache.marksLoading
		binanceGammaMetadataCache.Unlock()
		var response []binanceOptionMark
		err := h.get(ctx, "https://eapi.binance.com/eapi/v1/mark", &response)
		binanceGammaMetadataCache.Lock()
		if err == nil {
			binanceGammaMetadataCache.marks = append([]binanceOptionMark(nil), response...)
			binanceGammaMetadataCache.marksAt = time.Now().UTC()
		}
		close(loading)
		binanceGammaMetadataCache.marksLoading = nil
		binanceGammaMetadataCache.Unlock()
		return response, err
	}
}
