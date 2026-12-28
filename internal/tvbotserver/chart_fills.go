package server

import (
	"crypto/sha256"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

// One point per exchange execution, even if an order filled in several parts.
type chartFill struct {
	ID        string `json:"id"`
	Exchange  string `json:"exchange"`
	Symbol    string `json:"symbol"`
	TradeID   string `json:"trade_id"`
	OrderID   string `json:"order_id"`
	Time      int64  `json:"time"`
	Price     string `json:"price"`
	Quantity  string `json:"quantity"`
	Action    string `json:"action"`
	Side      string `json:"side"`
	Effect    string `json:"effect"`
	Source    string `json:"source"`
	Operation string `json:"operation,omitempty"`
	Closed    string `json:"closed,omitempty"`
	Opened    string `json:"opened,omitempty"`
}

func (s *Server) handleChartFills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method_not_allowed", "only GET is allowed")
		return
	}
	q := r.URL.Query()
	symbol := strings.ToUpper(strings.TrimSpace(q.Get("symbol")))
	exchange := normalizeAnalysisExchange(q.Get("exchange"))
	if !analysisBinanceSymbolSupported(symbol) || (exchange == "" && q.Get("exchange") != "") {
		writeError(w, 400, "invalid_filter", "invalid symbol or exchange")
		return
	}
	resp, err := s.loadAnalysisTradeSnapshot(r.Context(), r)
	if err != nil {
		writeError(w, 502, "analysis_failed", "成交记录暂不可用")
		return
	}
	now := s.now().UTC()
	since := analysisPNLSince(now, resp.PNLMinutes).UnixMilli()
	until := now.UnixMilli() + 1
	if before, err := strconv.ParseInt(q.Get("before_ms"), 10, 64); err == nil && before > 0 && before < until {
		until = before
	}
	fills, invalid := chartFills(resp.RawTrades, symbol, exchange, since, until)
	// Chart rows are compact. A single response avoids repeatedly decoding the
	// entire account-wide trade projection for typical 90-day windows.
	page := positiveIntQuery(r, "page", 1)
	size := min(positiveIntQuery(r, "page_size", 500), 5000)
	total := len(fills)
	pages := (total + size - 1) / size
	start := total
	if page <= pages {
		start = (page - 1) * size
	}
	syncing, partial := resp.Cache.Stale, invalid || analysisSourceHasError(analysisSourceStatus{Fills: resp.Source.Fills, Gate: resp.Source.Gate})
	if resp.BinanceAPIID != "" && (exchange == "" || exchange == "binance") {
		state := globalBinanceAnalysisFillSyncManager.status(binanceAnalysisFillSyncKey(s.Orders, resp.BinanceAPIID, resp.Env)).State
		syncing = syncing || state == "syncing"
		// A concurrent 30-day refresh may have taken the account's shared sync
		// slot. Never report full coverage for an older window in that case.
		coverage, found, err := s.Orders.LoadBinanceAnalysisFillSyncState(resp.BinanceAPIID, symbol)
		gap := err != nil || !found || coverage.CoveredSinceMS > since
		partial = partial || (gap && !syncing) || (state == "failed" && coverage.LastSyncedMS < now.Add(-analysisCacheTTL).UnixMilli())
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"fills": fills[start:min(start+size, total)], "total": total, "total_pages": pages,
		"since_ms": since, "until_ms": until, "syncing": syncing, "partial": partial,
	})
}

var chartSymbolCleaner = strings.NewReplacer("-", "", "_", "", "/", "")

func chartFills(raw []analysisTrade, symbol, exchange string, since, until int64) ([]chartFill, bool) {
	rows := make([]analysisTrade, 0)
	for _, t := range raw {
		if t.FillTS >= until || exchange != "" && normalizeAnalysisExchange(t.Exchange) != exchange {
			continue
		}
		inst := strings.TrimSuffix(strings.ToUpper(t.InstID), "-SWAP")
		if chartSymbolCleaner.Replace(inst) == symbol {
			rows = append(rows, t)
		}
	}
	// Numeric IDs must stay in execution order across digit boundaries.
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.FillTS != b.FillTS {
			return a.FillTS < b.FillTS
		}
		if a.Exchange != b.Exchange {
			return a.Exchange < b.Exchange
		}
		if a.APIID != b.APIID {
			return a.APIID < b.APIID
		}
		if len(a.TradeID) != len(b.TradeID) {
			return len(a.TradeID) < len(b.TradeID)
		}
		return a.TradeID < b.TradeID
	})
	out := make([]chartFill, 0, len(rows))
	positions := map[string]float64{}
	seen := map[string]bool{}
	missing := map[string]int{}
	invalid := false
	for _, t := range rows {
		qty, ok := parsePositiveFloat(t.FillSz)
		price, valid := parsePositiveFloat(t.FillPx)
		if !ok || !valid || t.FillTS <= 0 || math.IsNaN(qty+price) || math.IsInf(qty+price, 0) {
			invalid = true
			continue
		}
		key := analysisPositionBookKey(t.Exchange, t.APIID, t.InstID, "")
		id := key + t.TradeID
		if t.TradeID == "" {
			id = fmt.Sprintf("%s|%s|%d|%s|%s|%s", key, t.OrdID, t.FillTS, t.Side, t.FillPx, t.FillSz)
			missing[id]++
			id += fmt.Sprintf("|%d", missing[id])
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		f := chartFill{
			ID:       fmt.Sprintf("%x", sha256.Sum256([]byte(id))),
			Exchange: t.Exchange, Symbol: symbol, TradeID: t.TradeID, OrderID: t.OrdID,
			Time: t.FillTS, Price: t.FillPx, Quantity: t.FillSz,
			Action: strings.ToLower(t.Side), Operation: t.Operation,
		}
		if t.SourceConfirmed || t.OperationSource == "manual" || t.OperationSource == "monitor" {
			f.Source = t.OperationSource
		}
		f.classify(t, qty, key, positions)
		if t.FillTS >= since {
			out = append(out, f)
		}
	}
	// Most recent page first. The client pins the upper bound while paging.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, invalid
}

func (f *chartFill) classify(t analysisTrade, qty float64, key string, positions map[string]float64) {
	openSide, closeSide := analysisOpeningSideFromTradeSide(t.Side), analysisClosingSideFromTradeSide(t.Side)
	if openSide == "" {
		f.Effect = "unknown"
		return
	}
	f.Side = normalizeAnalysisPositionSide(t.PosSide)
	effect := normalizeAnalysisPositionEffect(t.PositionEffect)
	net := f.Side == "" && effect == ""
	if f.Side == "" {
		pnl, _ := parseAnyFloat(t.FillPnl)
		f.Side = openSide
		if effect == "close" || net && (positions[key+closeSide] > positionEntrySizeEpsilon || pnl != 0) {
			f.Side = closeSide
		}
	}
	book := key + f.Side
	prior := positions[book]
	if effect == "open" || effect != "close" && f.Side == openSide {
		f.Effect = "open"
		if prior > positionEntrySizeEpsilon {
			f.Effect = "add"
		}
		positions[book] += qty
		return
	}
	positions[book] = math.Max(0, prior-qty)
	switch {
	case prior-qty > positionEntrySizeEpsilon:
		f.Effect = "reduce"
	case math.Abs(prior-qty) <= positionEntrySizeEpsilon:
		f.Effect = "close"
	case net && prior > positionEntrySizeEpsilon:
		f.Effect = "reverse"
		f.Closed = trading.NormalizeFloat(prior)
		f.Opened = trading.NormalizeFloat(qty - prior)
		positions[key+openSide] += qty - prior
	default:
		// A close without sufficient opening history might be a partial reduction.
		f.Effect = "exit"
	}
}
