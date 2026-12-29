package exchange

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// One collector owns this client, limiting public requests across both currencies.
type DeribitClient struct {
	HTTP         *http.Client
	BaseURL      string
	WebSocketURL string
	Spacing      time.Duration
	next         time.Time
	btc          *btcTickerStream
}

func NewDeribitClient() *DeribitClient {
	return &DeribitClient{HTTP: &http.Client{Timeout: 6 * time.Second}, BaseURL: "https://www.deribit.com/api/v2", WebSocketURL: "wss://www.deribit.com/ws/api/v2", Spacing: 500 * time.Millisecond}
}

type deribitRPC struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *DeribitClient) get(ctx context.Context, path string, params url.Values, target any) error {
	if delay := time.Until(c.next); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.next = time.Now().Add(c.Spacing)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/public/"+path+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	response, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Deribit %s HTTP %d", path, response.StatusCode)
	}
	var packet deribitRPC
	if err = json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&packet); err != nil {
		return err
	}
	if packet.Error != nil {
		return fmt.Errorf("Deribit %s: %d %s", path, packet.Error.Code, packet.Error.Message)
	}
	if len(packet.Result) == 0 || string(packet.Result) == "null" {
		return fmt.Errorf("Deribit %s: missing result", path)
	}
	return json.Unmarshal(packet.Result, target)
}

type deribitTicker struct {
	Name      string `json:"instrument_name"`
	Timestamp int64  `json:"timestamp"`
	Greeks    struct {
		Gamma *float64 `json:"gamma"`
	} `json:"greeks"`
}

// Bound each subscription and close the connection before the next batch.
// ETH's 80 contracts still fit in one request.
const deribitTickerBatchSize = 400

func (c *DeribitClient) tickerSnapshots(ctx context.Context, names []string) (map[string]deribitTicker, error) {
	if len(names) <= deribitTickerBatchSize {
		return c.tickerBatch(ctx, names)
	}
	all := make(map[string]deribitTicker, len(names))
	for batch := range slices.Chunk(names, deribitTickerBatchSize) {
		tickers, err := c.tickerBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		maps.Copy(all, tickers)
	}
	return all, nil
}

func (c *DeribitClient) tickerBatch(ctx context.Context, names []string) (map[string]deribitTicker, error) {
	tickers := make(map[string]deribitTicker, len(names))
	if len(names) == 0 {
		return tickers, nil
	}
	if c.WebSocketURL == "" {
		return tickers, fmt.Errorf("Deribit WebSocket URL is empty")
	}
	connection, _, err := websocket.DefaultDialer.DialContext(ctx, c.WebSocketURL, nil)
	if err != nil {
		return tickers, fmt.Errorf("Deribit ticker WebSocket: %w", err)
	}
	defer connection.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopClose()
	writeDeadline := time.Now().Add(10 * time.Second)
	if deadline, ok := ctx.Deadline(); ok {
		if deadline.Before(writeDeadline) {
			writeDeadline = deadline
		}
		if err = connection.SetReadDeadline(deadline); err != nil {
			return tickers, err
		}
	}
	if err = connection.SetWriteDeadline(writeDeadline); err != nil {
		return tickers, err
	}

	channels := make([]string, 0, len(names))
	expected := make(map[string]struct{}, len(names))
	for _, name := range names {
		expected[name] = struct{}{}
		channels = append(channels, "ticker."+name+".100ms")
	}
	request := struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  struct {
			Channels []string `json:"channels"`
		} `json:"params"`
	}{JSONRPC: "2.0", ID: 1, Method: "public/subscribe"}
	request.Params.Channels = channels
	if err = connection.WriteJSON(request); err != nil {
		return tickers, fmt.Errorf("Deribit ticker subscribe: %w", err)
	}

	received := make(map[string]struct{}, len(names))
	for len(received) < len(expected) {
		_, message, readErr := connection.ReadMessage()
		if readErr != nil {
			return tickers, fmt.Errorf("Deribit ticker subscription ended after %d/%d contracts: %w", len(received), len(expected), readErr)
		}
		var event struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err = json.Unmarshal(message, &event); err != nil {
			return tickers, fmt.Errorf("decode Deribit ticker notification: %w", err)
		}
		if event.Error != nil {
			return tickers, fmt.Errorf("Deribit ticker subscribe: %d %s", event.Error.Code, event.Error.Message)
		}
		if event.Method != "subscription" {
			continue
		}
		var notification struct {
			Channel string          `json:"channel"`
			Data    json.RawMessage `json:"data"`
		}
		if err = json.Unmarshal(event.Params, &notification); err != nil {
			return tickers, fmt.Errorf("decode Deribit ticker channel: %w", err)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(notification.Channel, "ticker."), ".100ms")
		if _, ok := expected[name]; !ok || name == notification.Channel {
			continue
		}
		if _, ok := received[name]; !ok {
			received[name] = struct{}{}
		}
		var ticker deribitTicker
		if err = json.Unmarshal(notification.Data, &ticker); err != nil {
			return tickers, fmt.Errorf("decode Deribit ticker %s: %w", name, err)
		}
		tickers[name] = ticker
	}
	return tickers, nil
}

func deribitOption(name, product string, now time.Time) (string, bool) {
	parts := strings.Split(name, "-")
	if len(parts) != 4 || parts[0] != product || (parts[3] != "C" && parts[3] != "P") {
		return "", false
	}
	strike, err := strconv.ParseFloat(parts[2], 64)
	if err != nil || strike <= 0 || math.IsInf(strike, 0) || math.IsNaN(strike) {
		return "", false
	}
	expiry, err := time.Parse("2Jan06", parts[1])
	if err != nil || !expiry.Add(8*time.Hour).After(now) {
		return "", false
	}
	return parts[3], true
}

type deribitSummary struct {
	Name string  `json:"instrument_name"`
	OI   float64 `json:"open_interest"`
}

func (c *DeribitClient) optionSummaries(ctx context.Context, currency, product string, now time.Time) ([]deribitSummary, error) {
	var summaries []deribitSummary
	if err := c.get(ctx, "get_book_summary_by_currency", url.Values{"currency": {currency}, "kind": {"option"}}, &summaries); err != nil {
		return nil, err
	}
	selected := summaries[:0]
	seen := map[string]bool{}
	found := false
	for _, summary := range summaries {
		if _, valid := deribitOption(summary.Name, product, now); !valid {
			continue
		}
		found = true
		if seen[summary.Name] || summary.OI <= 0 || math.IsNaN(summary.OI) || math.IsInf(summary.OI, 0) {
			continue
		}
		seen[summary.Name] = true
		selected = append(selected, summary)
	}
	if !found && currency != "ETH" {
		return nil, fmt.Errorf("Deribit missing %s option chain", product)
	}
	return selected, nil
}

func (c *DeribitClient) Gamma(ctx context.Context, currency string, now time.Time) (domain.OptionGammaPoint, error) {
	p := domain.OptionGammaPoint{Symbol: currency + "USDT", Underlying: currency, Source: "deribit", State: "ok"}
	if currency != "BTC" && currency != "ETH" {
		return p, fmt.Errorf("unsupported Deribit currency")
	}
	if currency == "BTC" {
		// Leave time for ETH in the same minute even if a BTC batch stalls.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
	}
	selected, err := c.optionSummaries(ctx, currency, currency, now)
	if err != nil {
		return p, err
	}
	if currency == "BTC" {
		// USDC summaries contain many underlyings. Keep the exact BTC_USDC
		// product and retain both listings of the same strike and expiry.
		linear, err := c.optionSummaries(ctx, "USDC", "BTC_USDC", now)
		if err != nil {
			return p, err
		}
		p.InverseContracts, p.USDCContracts = len(selected), len(linear)
		selected = append(selected, linear...)
	}
	p.EligibleContracts = len(selected)
	if currency == "ETH" {
		sort.Slice(selected, func(i, j int) bool {
			if selected[i].OI == selected[j].OI {
				return selected[i].Name < selected[j].Name
			}
			return selected[i].OI > selected[j].OI
		})
		if len(selected) > 80 {
			selected = selected[:80]
		}
	}
	p.SelectedContracts = len(selected)
	names := make([]string, 0, len(selected))
	for _, summary := range selected {
		names = append(names, summary.Name)
	}
	var tickers map[string]deribitTicker
	var lastError error
	if currency == "BTC" && c.btc != nil {
		tickers = c.btc.snapshots(ctx, names)
	}
	if tickers == nil && ctx.Err() == nil {
		tickers, lastError = c.tickerSnapshots(ctx, names)
	}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	for _, summary := range selected {
		ticker, ok := tickers[summary.Name]
		if !ok {
			if lastError == nil {
				lastError = fmt.Errorf("missing ticker snapshot: %s", summary.Name)
			}
			continue
		}
		at := time.UnixMilli(ticker.Timestamp).UTC()
		product, _, _ := strings.Cut(summary.Name, "-")
		side, valid := deribitOption(ticker.Name, product, time.Now().UTC())
		if !valid || ticker.Name != summary.Name || ticker.Greeks.Gamma == nil || *ticker.Greeks.Gamma < 0 || math.IsNaN(*ticker.Greeks.Gamma) || math.IsInf(*ticker.Greeks.Gamma, 0) || ticker.Timestamp <= 0 || at.After(time.Now().Add(time.Minute)) || time.Since(at) > 2*time.Minute {
			lastError = fmt.Errorf("invalid or stale Gamma: %s", summary.Name)
			continue
		}
		if side == "C" {
			p.CallGamma += *ticker.Greeks.Gamma
		} else {
			p.PutGamma += *ticker.Greeks.Gamma
		}
		p.Contracts++
		if p.SourceFrom.IsZero() || at.Before(p.SourceFrom) {
			p.SourceFrom = at
		}
		if at.After(p.SourceTo) {
			p.SourceTo = at
		}
	}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	// Alerts consume this value. Never replace a full BTC point with a
	// different subset just because a batch or a Greek was missing.
	if currency == "BTC" && p.Contracts != p.SelectedContracts {
		return p, fmt.Errorf("incomplete Deribit BTC Gamma (%d/%d): %v", p.Contracts, p.SelectedContracts, lastError)
	}
	if p.CallGamma+p.PutGamma <= 0 || math.IsInf(p.CallGamma+p.PutGamma, 0) {
		if lastError == nil {
			lastError = fmt.Errorf("no active contracts with positive Gamma")
		}
		return p, fmt.Errorf("no usable Deribit Gamma (%d/%d): %v", p.Contracts, p.SelectedContracts, lastError)
	}
	value := (p.CallGamma - p.PutGamma) / (p.CallGamma + p.PutGamma)
	p.Gamma = &value
	p.Time = time.Now().UTC()
	if p.Contracts != p.SelectedContracts {
		p.State = "partial"
		p.Warning = fmt.Sprintf("合约采集不完整：%d/%d；%v", p.Contracts, p.SelectedContracts, lastError)
	}
	return p, nil
}
