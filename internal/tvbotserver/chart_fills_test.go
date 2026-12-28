package server

import (
	"reflect"
	"testing"
)

func TestChartFillsKeepEveryExecution(t *testing.T) {
	fill := func(id, side, size string, ts int64) analysisTrade {
		return analysisTrade{Exchange: "binance", InstID: "ETHUSDT", OrdID: "one", TradeID: id, Side: side, FillSz: size, FillPx: "10", FillTS: ts, OperationSource: "auto"}
	}
	a := fill("9", "buy", "2", 1)
	a.OperationSource = "manual"
	b := fill("10", "buy", "1", 1)
	b.SourceConfirmed = true
	c := fill("11", "sell", "1", 2)
	d := fill("12", "sell", "2", 3)
	other := a
	other.APIID = "other"
	invalid := a
	invalid.FillSz = "0"
	rows := []analysisTrade{d, c, b, a, b, invalid, other, fill("13", "sell", "4", 4)}
	got, partial := chartFills(rows, "ETHUSDT", "binance", 1, 4)
	if !partial || len(got) != 5 {
		t.Fatalf("partial=%v got=%+v", partial, got)
	}
	want := []string{"close", "reduce", "open", "add", "open"}
	for i, f := range got {
		if f.Effect != want[i] {
			t.Fatalf("fill %d: %+v", i, f)
		}
	}
	if got[0].Source != "" || got[3].Source != "auto" || got[4].Source != "manual" {
		t.Fatalf("bad sources: %+v", got)
	}
	subset, _ := chartFills(rows, "ETHUSDT", "", 2, 4)
	if !reflect.DeepEqual(subset, got[:2]) {
		t.Fatalf("lost initial inventory: %+v", subset)
	}
}

func TestChartFillsReversalAndBoundary(t *testing.T) {
	rows := []analysisTrade{
		{Exchange: "binance", InstID: "ETHUSDT", TradeID: "1", Side: "SELL", FillSz: "4", FillTS: 1, FillPx: "100"},
		{Exchange: "binance", InstID: "ETHUSDT", TradeID: "2", Side: "BUY", FillSz: "6", FillTS: 2, FillPx: "98"},
		{Exchange: "binance", InstID: "ETHUSDT", TradeID: "3", Side: "sell", FillSz: "2", FillTS: 3, FillPx: "98"},
		{Exchange: "okx", InstID: "ETH-USDT-SWAP", TradeID: "1", Side: "buy", PosSide: "short", FillSz: "2", FillTS: 4, FillPx: "100"},
		{Exchange: "gate", InstID: "ETH_USDT", TradeID: "1", Side: "sell", PosSide: "short", FillSz: "2", FillTS: 5, FillPx: "100"},
	}
	got, partial := chartFills(rows, "ETHUSDT", "", 1, 6)
	if partial || len(got) != 5 || got[0].Effect != "open" || got[1].Effect != "exit" || got[2].Effect != "close" || got[3].Effect != "reverse" || got[3].Closed != "4" || got[3].Opened != "2" || got[3].Side != "short" {
		t.Fatalf("bad reversal: %+v", got)
	}
}
