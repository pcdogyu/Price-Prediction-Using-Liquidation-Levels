package app

import (
	"fmt"
	"reflect"
	"testing"
)

func TestMarketPollSymbolsUsesTopTenPlusBubbleShortcuts(t *testing.T) {
	svc := &Service{candidates: make([]string, 100)}
	for index := range svc.candidates {
		svc.candidates[index] = fmt.Sprintf("RANK%02dUSDT", index+1)
	}

	got := svc.marketPollSymbols()
	want := []string{
		"RANK01USDT", "RANK02USDT", "RANK03USDT", "RANK04USDT", "RANK05USDT",
		"RANK06USDT", "RANK07USDT", "RANK08USDT", "RANK09USDT", "RANK10USDT",
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "XRPUSDT", "ZECUSDT", "BNBUSDT", "HYPEUSDT",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("market poll symbols=%v, want=%v", got, want)
	}
}

func TestMarketPollSymbolsDeduplicatesBubbleShortcuts(t *testing.T) {
	svc := &Service{candidates: []string{"btcUsdt", "ETHUSDT", "SOLUSDT", "XRPUSDT", "ZECUSDT", "BNBUSDT", "HYPEUSDT", "DOGEUSDT"}}
	got := svc.marketPollSymbols()
	want := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "XRPUSDT", "ZECUSDT", "BNBUSDT", "HYPEUSDT", "DOGEUSDT"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("market poll symbols=%v, want=%v", got, want)
	}
}
