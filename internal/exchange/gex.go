package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const minuteMS = domain.GEXMinuteMS

type gexMark struct {
	at     int64
	weight float64
}
type gexOI struct {
	at    int64
	units float64
}
type gexTrade struct {
	Price    string `json:"p"`
	Symbol   string `json:"s"`
	Side     string `json:"S"`
	ID       int64  `json:"t"`
	Time     int64  `json:"T"`
	Quantity string `json:"q"`
	Type     string `json:"X"`
	Maker    *bool  `json:"m"`
}
type tradeKey struct {
	name string
	id   int64
}
type gexBook struct {
	symbol    string
	contracts []OptionContract
	marks     map[string][]gexMark
	oi        map[string]gexOI
	trades    map[int64][]gexTrade
	seen      map[tradeKey]int64
	previous  domain.GEXBaseline
}

func newGEXBook(symbol string, previous domain.GEXBaseline) *gexBook {
	return &gexBook{symbol: symbol, previous: previous, marks: make(map[string][]gexMark), oi: make(map[string]gexOI), trades: make(map[int64][]gexTrade), seen: make(map[tradeKey]int64)}
}
func positiveNumber(s string) (float64, bool) {
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && n >= 0 && !math.IsInf(n, 0)
}
func (b *gexBook) addMarks(data []byte) error {
	var rows []struct {
		Symbol string `json:"s"`
		Event  string `json:"e"` // distinguish event type from E (Go also matches folded field names)
		At     int64  `json:"E"`
		Gamma  string `json:"g"`
		Index  string `json:"i"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	for _, r := range rows {
		g, ok := positiveNumber(r.Gamma)
		spot, valid := positiveNumber(r.Index)
		if !valid || spot <= 0 || !ok || math.IsInf(g*spot*spot, 0) {
			continue
		}
		q := b.marks[r.Symbol]
		m := gexMark{r.At, g * spot * spot * .01}
		if len(q) == 0 || q[len(q)-1].at < r.At {
			q = append(q, m)
		} else {
			i := sort.Search(len(q), func(i int) bool { return q[i].at >= r.At })
			if q[i].at == r.At {
				continue
			}
			q = append(q, gexMark{})
			copy(q[i+1:], q[i:])
			q[i] = m
		}
		if len(q) > 100 {
			q = q[len(q)-100:]
		}
		b.marks[r.Symbol] = q
	}
	return nil
}
func (b *gexBook) addOI(data []byte) error {
	var rows []struct {
		Symbol   string `json:"s"`
		Event    string `json:"e"`
		At       int64  `json:"E"`
		Quantity string `json:"o"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	for _, r := range rows {
		if n, ok := positiveNumber(r.Quantity); ok && r.At > b.oi[r.Symbol].at {
			b.oi[r.Symbol] = gexOI{r.At, n}
		}
	}
	return nil
}

func (b *gexBook) mark(name string, at int64) (gexMark, bool) {
	q := b.marks[name]
	i := sort.Search(len(q), func(i int) bool { return q[i].at > at })
	if i == 0 || at-q[i-1].at > 5000 {
		return gexMark{}, false
	}
	return q[i-1], true
}

func (b *gexBook) addTrade(t gexTrade, closed int64) bool {
	key := tradeKey{t.Symbol, t.ID}
	start := t.Time / minuteMS * minuteMS
	if _, seen := b.seen[key]; seen {
		return false
	}
	b.seen[key] = t.Time
	if start < closed {
		return t.Type != "BLOCK"
	}
	b.trades[start] = append(b.trades[start], t)
	return false
}

func (b *gexBook) tradeFlow(m *domain.GEXMinute, connectedSince int64, contracts map[string]OptionContract) {
	if connectedSince == 0 || connectedSince > m.Start {
		m.TradeIssue = "成交订阅中断或刚启动"
	}
	var call, put float64
	var premium domain.Premium
	complete := m.TradeIssue == ""
	for _, t := range b.trades[m.Start] {
		if t.Type == "BLOCK" {
			m.Blocks++
			continue
		}
		size, ok := positiveNumber(t.Quantity)
		c, known := contracts[t.Symbol]
		price, priced := positiveNumber(t.Price)
		direction := t.Type == "MARKET" && t.Maker != nil && ((*t.Maker && t.Side == "SELL") || (!*t.Maker && t.Side == "BUY"))
		if !direction || !ok || size <= 0 || !known || !priced || price <= 0 || c.Unit <= 0 {
			complete = false
		} else {
			volume := size * c.Unit
			if *t.Maker {
				premium.Sell += price * volume
			} else {
				premium.Buy += price * volume
			}
			if c.Side == "PUT" {
				premium.Puts += volume
			} else {
				premium.Calls += volume
			}
		}
		q, matched := b.mark(t.Symbol, t.Time)
		if !ok || size == 0 || !known || !matched {
			m.TradeIssue = "成交缺少有效报价或合约"
			continue
		}
		if !direction {
			m.TradeIssue = "成交方向不明"
			continue
		}
		v := size * c.Unit * q.weight
		if *t.Maker {
			v = -v
		}
		if c.Side == "PUT" {
			put += v
		} else {
			call += v
		}
		m.Trades++
	}
	if m.TradeIssue == "" {
		m.Call = &call
		m.Put = &put
	}
	if complete {
		m.Premium = &premium
	}
	delete(b.trades, m.Start)
	for k, t := range b.seen {
		if t < m.Start-2*minuteMS {
			delete(b.seen, k)
		}
	}
}

// OI events for each expiry arrive shortly AFTER the minute boundary.
// Pair them with the last quote at or before that boundary. An unchanged
// balance is a valid zero only when the exchange sent a fresh observation.
func (b *gexBook) closeMinute(end, connectedSince int64) (domain.GEXMinute, domain.GEXBaseline) {
	m := domain.GEXMinute{Symbol: b.symbol, Start: end - minuteMS}
	meta := make(map[string]OptionContract, len(b.contracts))
	next := domain.GEXBaseline{At: end, Positions: make(map[string]domain.GEXPosition)}
	prev := b.previous
	var flow float64
	for _, c := range b.contracts {
		meta[c.Symbol] = c
		if c.Expiry <= end {
			continue
		}
		m.Expected++
		oi := b.oi[c.Symbol]
		mark, ok := b.mark(c.Symbol, end)
		if !ok || oi.at < end || oi.at >= end+minuteMS || c.Unit <= 0 {
			continue
		}
		p := domain.GEXPosition{Exposure: oi.units * c.Unit, Weight: mark.weight, Sign: 1, Expiry: c.Expiry, Observed: oi.at}
		if c.Side == "PUT" {
			p.Sign = -1
		}
		next.Positions[c.Symbol] = p
		m.Observed++
		m.OITime = max(m.OITime, oi.at)
		m.MarkTime = max(m.MarkTime, mark.at)
		next.Net += float64(p.Sign) * p.Exposure * p.Weight
		if old, exists := prev.Positions[c.Symbol]; exists {
			flow += float64(old.Sign) * old.Weight * (p.Exposure - old.Exposure)
		} else if prev.At == m.Start {
			m.Listed++
		}
	}
	b.tradeFlow(&m, connectedSince, meta)
	for name, old := range prev.Positions {
		if old.Expiry <= end {
			m.Expired++
		} else if _, ok := meta[name]; !ok && prev.At == m.Start {
			m.PositionIssue = "合约清单缺失"
		}
	}
	for k, q := range b.marks {
		if len(q) == 0 || q[len(q)-1].at < m.Start {
			delete(b.marks, k)
			delete(b.oi, k)
		}
	}
	// A newly listed strike can reach the price stream before the cached
	// contract directory. Do not publish a partial chain as a complete one.
	for name, q := range b.marks {
		if _, known := meta[name]; !known && len(q) > 0 && q[len(q)-1].at >= end-5000 {
			if expiry, err := time.Parse("060102", strings.SplitN(name+"-", "-", 3)[1]); err == nil && expiry.Add(8*time.Hour).UnixMilli() > end {
				m.PositionIssue = "等待合约清单更新"
				break
			}
		}
	}
	if m.Expected == 0 || m.Expected != m.Observed {
		m.PositionIssue = fmt.Sprintf("持仓或报价缺失 %d/%d", m.Observed, m.Expected)
	}
	if m.PositionIssue != "" {
		return m, domain.GEXBaseline{}
	}
	m.Close = &next.Net
	if prev.At == m.Start && len(prev.Positions) > 0 {
		m.Open = &prev.Net
		m.OI = &flow
	} else {
		m.PositionIssue = "等待连续快照"
	}
	b.previous = next
	return m, next
}

type gexMessage struct {
	stream    string
	data      json.RawMessage
	connected int64
}

func readGEX(ctx context.Context, path string, trade bool, send chan<- gexMessage) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, err := dial(ctx, "wss://fstream.binance.com/"+path)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if trade {
		select {
		case send <- gexMessage{connected: time.Now().UnixMilli()}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for {
		if !trade {
			_ = conn.SetReadDeadline(time.Now().Add(12 * time.Second))
		} else {
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		}
		_, p, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var envelope struct {
			Stream string
			Data   json.RawMessage
		}
		if err = json.Unmarshal(p, &envelope); err != nil || envelope.Stream == "" {
			return errors.New("unexpected option stream payload")
		}
		select {
		case send <- gexMessage{stream: envelope.Stream, data: envelope.Data}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func gexStream(ctx context.Context, path string, trade bool, send chan<- gexMessage, log *slog.Logger) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := readGEX(ctx, path, trade, send)
		if ctx.Err() != nil {
			return
		}
		if trade {
			select {
			case send <- gexMessage{}:
			case <-ctx.Done():
				return
			}
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		log.Warn("option GEX stream reconnecting", "trades", trade, "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

type GEXStore interface {
	GEXBaseline(context.Context, string) (domain.GEXBaseline, error)
	SaveGEX(context.Context, domain.GEXMinute, domain.GEXBaseline) error
	InvalidateGEXTrade(context.Context, string, int64) error
}

func gexContracts(ctx context.Context) ([]OptionContract, error) {
	cc, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return cachedBinanceOptionMeta(cc, newHTTP())
}

func startGEXMarket(parent context.Context, path string, events chan<- gexMessage, log *slog.Logger) context.CancelFunc {
	ctx, cancel := context.WithCancel(parent)
	go gexStream(ctx, path, false, events, log)
	return cancel
}

// The actor owns both books. Readers never write the database and are
// independent of browser connections and the original strategy sampler.
func RunGEX(ctx context.Context, store GEXStore, log *slog.Logger, health *HealthRegistry) {
	books := map[string]*gexBook{}
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
		prev, err := store.GEXBaseline(ctx, symbol)
		if err != nil {
			log.Warn("GEX checkpoint unavailable", "error", err)
		}
		books[symbol] = newGEXBook(symbol, prev)
	}
	events := make(chan gexMessage, 64)
	go gexStream(ctx, "public/stream?streams=btcusdt@optionTrade/ethusdt@optionTrade", true, events, log)
	metadata := make(chan []OptionContract)
	go func() {
		for ctx.Err() == nil {
			rows, err := gexContracts(ctx)
			if err != nil {
				log.Warn("GEX metadata", "error", err)
			} else {
				select {
				case metadata <- rows:
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	var connected int64
	var path string
	var stop context.CancelFunc
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	closed := time.Now().UnixMilli() / minuteMS * minuteMS
	for {
		select {
		case <-ctx.Done():
			return
		case rows := <-metadata:
			subs := map[string]bool{}
			for sym, b := range books {
				b.contracts = nil
				name := strings.ToLower(sym)
				subs[name+"@optionMarkPrice"] = true
				for _, c := range rows {
					if c.Underlying != sym || c.Status != "TRADING" || c.Expiry <= time.Now().UnixMilli() {
						continue
					}
					b.contracts = append(b.contracts, c)
					subs[name+"@optionOpenInterest@"+time.UnixMilli(c.Expiry).UTC().Format("060102")] = true
				}
				sort.Slice(b.contracts, func(i, j int) bool { return b.contracts[i].Symbol < b.contracts[j].Symbol })
			}
			var streams []string
			for n := range subs {
				streams = append(streams, n)
			}
			sort.Strings(streams)
			newPath := "market/stream?streams=" + strings.Join(streams, "/")
			if newPath != path {
				if stop != nil {
					stop()
				}
				path = newPath
				stop = startGEXMarket(ctx, path, events, log)
			}
		case ev := <-events:
			if ev.stream == "" {
				connected = ev.connected
				continue
			}
			sym, kind, _ := strings.Cut(ev.stream, "@")
			b := books[strings.ToUpper(sym)]
			if b == nil {
				continue
			}
			var err error
			switch {
			case kind == "optionTrade":
				var t gexTrade
				if err = json.Unmarshal(ev.data, &t); err != nil || t.Time <= 0 || t.ID <= 0 || t.Symbol == "" {
					connected = time.Now().UnixMilli()
					log.Warn("invalid GEX trade")
					continue
				}
				if b.addTrade(t, closed) {
					err = store.InvalidateGEXTrade(ctx, b.symbol, t.Time/minuteMS*minuteMS)
					log.Warn("late option trade", "symbol", b.symbol, "time", t.Time)
				}
			case kind == "optionMarkPrice":
				err = b.addMarks(ev.data)
			case strings.HasPrefix(kind, "optionOpenInterest@"):
				err = b.addOI(ev.data)
			}
			if err != nil {
				log.Warn("GEX event", "error", err)
			}
		case now := <-ticker.C:
			end := (now.UnixMilli() - 10000) / minuteMS * minuteMS
			if end <= closed {
				continue
			}
			for symbol, b := range books {
				m, next := b.closeMinute(end, connected)
				name := "binance_gex_" + symbol
				if err := store.SaveGEX(ctx, m, next); err != nil {
					health.Fail(name, err)
					log.Warn("GEX save failed", "error", err)
					continue
				}
				health.Touch(name, float64(m.Observed)/float64(max(1, m.Expected)))
				if m.PositionIssue != "" || m.TradeIssue != "" {
					log.Warn("GEX partial", "symbol", symbol, "position", m.PositionIssue, "trade", m.TradeIssue)
				}
			}
			closed = end
		}
	}
}
