package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
)

func TestQuantGlassLastFlat(t *testing.T) {
	const symbol = "ETHUSDT"
	trade := func(id int64, side, positionSide, qty string) binance.UserTrade {
		return binance.UserTrade{ID: id, Time: id * 1000, Symbol: symbol, Side: side, PositionSide: positionSide, Qty: qty}
	}
	tests := []struct {
		name      string
		hedge     bool
		positions []binance.Position
		trades    []binance.UserTrade
		want      int64
	}{
		{"single direction fully closed", false, nil, []binance.UserTrade{trade(1, "BUY", "BOTH", "1"), trade(2, "SELL", "BOTH", "1")}, 2},
		{"partial close", false, []binance.Position{{Symbol: symbol, PositionSide: "BOTH", PositionAmt: "0.5"}}, []binance.UserTrade{trade(1, "BUY", "BOTH", "1"), trade(2, "SELL", "BOTH", "0.5")}, 0},
		{"hedge one side remains", true, []binance.Position{{Symbol: symbol, PositionSide: "SHORT", PositionAmt: "-1"}}, []binance.UserTrade{trade(1, "BUY", "LONG", "1"), trade(2, "SELL", "LONG", "1")}, 0},
		{"hedge both sides closed", true, nil, []binance.UserTrade{trade(1, "BUY", "LONG", "1"), trade(2, "SELL", "SHORT", "1"), trade(3, "SELL", "LONG", "1"), trade(4, "BUY", "SHORT", "1")}, 4},
		{"reopened within cooldown", false, []binance.Position{{Symbol: symbol, PositionSide: "BOTH", PositionAmt: "-1"}}, []binance.UserTrade{trade(1, "BUY", "BOTH", "1"), trade(2, "SELL", "BOTH", "1"), trade(3, "SELL", "BOTH", "1")}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := quantGlassLastFlat(tc.positions, tc.trades, symbol, tc.hedge)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == 0 && !got.IsZero() || tc.want != 0 && !got.Equal(time.Unix(tc.want, 0)) {
				t.Fatalf("got %v, want %d", got, tc.want)
			}
		})
	}
}

func TestQuantGlassCooldownQueriesExchangeAndFailsClosed(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	positions := []binance.Position{{Symbol: "ETHUSDT", PositionSide: "BOTH", PositionAmt: "0"}}
	tradeTime := now.Add(-30 * time.Minute).UnixMilli()
	var failTrades, changed bool
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fapi/v1/userTrades":
			if failTrades {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			fmt.Fprintf(w, `[{"symbol":"ETHUSDT","id":1,"time":%d,"side":"SELL","positionSide":"BOTH","qty":"1"}]`, tradeTime)
		case "/fapi/v3/positionRisk":
			qty := "0"
			if changed {
				qty = "1"
			}
			fmt.Fprintf(w, `[{"symbol":"ETHUSDT","positionSide":"BOTH","positionAmt":%q}]`, qty)
		default:
			http.NotFound(w, r)
		}
	}))
	defer broker.Close()
	client := binance.Client{BaseURL: broker.URL, HTTPClient: broker.Client(), Credentials: binance.Credentials{APIKey: "test-key", SecretKey: "test-only"}, Now: func() time.Time { return now }}
	check := func(minutes int) error {
		closed, err := quantGlassCheckCloseCooldown(context.Background(), client, "ETHUSDT", false, positions, now, minutes)
		if err != nil {
			return err
		}
		if !closed.IsZero() && now.Before(closed.Add(time.Duration(minutes)*time.Minute)) {
			return fmt.Errorf("cooldown active")
		}
		return nil
	}
	if err := check(60); err == nil || !strings.Contains(err.Error(), "cooldown active") {
		t.Fatalf("expected cooldown, got %v", err)
	}
	if err := check(30); err != nil {
		t.Fatalf("cooldown boundary: %v", err)
	}
	failTrades = true
	if err := check(60); err == nil {
		t.Fatal("failed trade history must block entry")
	}
	failTrades = false
	changed = true
	if err := check(60); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed position must block entry: %v", err)
	}
	if err := check(0); err != nil {
		t.Fatalf("disabled cooldown: %v", err)
	}
}
