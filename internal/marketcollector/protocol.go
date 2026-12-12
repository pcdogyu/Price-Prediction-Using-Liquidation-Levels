package marketcollector

import (
	"sort"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const (
	requestSubscribe = "subscribe"
	eventLiquidation = "liquidation"
	eventAggregate   = "aggregate_trade"
	eventBook        = "book"
)

// Subscription describes the live feeds a consumer needs. The collector owns
// exchange connections; consumers only change this small local subscription.
type Subscription struct {
	Liquidations     bool     `json:"liquidations"`
	AggregateSymbols []string `json:"aggregate_symbols"`
	DepthSymbols     []string `json:"depth_symbols"`
	CompactTrades    bool     `json:"compact_aggregate_trades,omitempty"`
}

type request struct {
	Type         string       `json:"type"`
	Subscription Subscription `json:"subscription"`
}

type Event struct {
	Type           string                   `json:"type"`
	Symbol         string                   `json:"symbol,omitempty"`
	Liquidation    *domain.LiquidationEvent `json:"liquidation,omitempty"`
	AggregateTrade *domain.AggregateTrade   `json:"aggregate_trade,omitempty"`
	Book           *domain.BookSnapshot     `json:"book,omitempty"`
}

// Compact trades are opt-in on the local socket. Millisecond timestamps match
// the live Binance feed. Liquidations and depth retain the standard envelope.
type compactTrade struct {
	ID          int64   `json:"i"`
	TradeSymbol string  `json:"s"`
	TimeMS      int64   `json:"t"`
	Price       float64 `json:"p"`
	Quantity    float64 `json:"q"`
	BuyerMaker  bool    `json:"m,omitempty"`
}

type collectorMessage struct {
	Event
	compactTrade
}

func compactAggregate(event Event) (compactTrade, bool) {
	trade := event.AggregateTrade
	if event.Type != eventAggregate || trade == nil || trade.ID <= 0 || trade.Symbol == "" || trade.Symbol != event.Symbol ||
		trade.Time.Location() != time.UTC || trade.Time.UnixMilli() <= 0 || trade.Time.Nanosecond()%int(time.Millisecond) != 0 {
		return compactTrade{}, false
	}
	return compactTrade{
		ID: trade.ID, TradeSymbol: trade.Symbol, TimeMS: trade.Time.UnixMilli(),
		Price: trade.Price, Quantity: trade.Quantity, BuyerMaker: trade.BuyerIsMaker,
	}, true
}

func (m *collectorMessage) event() Event {
	if m.Type != "" || m.ID <= 0 || m.TradeSymbol == "" || m.TimeMS <= 0 {
		return m.Event
	}
	return Event{Type: eventAggregate, Symbol: m.TradeSymbol, AggregateTrade: &domain.AggregateTrade{
		ID: m.ID, Symbol: m.TradeSymbol, Time: time.UnixMilli(m.TimeMS).UTC(),
		Price: m.Price, Quantity: m.Quantity, BuyerIsMaker: m.BuyerMaker,
	}}
}

func (s Subscription) normalized() Subscription {
	return Subscription{
		Liquidations:     s.Liquidations,
		AggregateSymbols: normalizeSymbols(s.AggregateSymbols),
		DepthSymbols:     normalizeSymbols(s.DepthSymbols),
		CompactTrades:    s.CompactTrades,
	}
}

func normalizeSymbols(symbols []string) []string {
	seen := make(map[string]struct{}, len(symbols))
	out := make([]string, 0, len(symbols))
	for _, raw := range symbols {
		symbol := strings.ToUpper(strings.TrimSpace(raw))
		if symbol == "" || symbol == "USDT" || !strings.HasSuffix(symbol, "USDT") {
			continue
		}
		valid := true
		for _, r := range symbol {
			if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
				valid = false
				break
			}
		}
		if valid {
			if _, ok := seen[symbol]; !ok {
				seen[symbol] = struct{}{}
				out = append(out, symbol)
			}
		}
	}
	sort.Strings(out)
	return out
}

func containsSymbol(symbol string, symbols []string) bool {
	for _, candidate := range symbols {
		if candidate == symbol {
			return true
		}
	}
	return false
}
