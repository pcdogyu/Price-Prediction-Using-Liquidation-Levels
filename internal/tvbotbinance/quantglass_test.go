package binance

import "testing"

func TestQuantGlassHedgeCloseStaysOnOppositeSide(t *testing.T) {
	info := SymbolInfo{Symbol: "ETHUSDT", Status: "TRADING", Filters: []SymbolFilter{
		{FilterType: "LOT_SIZE", MinQty: "0.01", StepSize: "0.01"},
		{FilterType: "MIN_NOTIONAL", Notional: "5"},
	}}
	plan, err := PlanQuantGlassOrder(info, 100, 12.3, true, true, []Position{
		{Symbol: "ETHUSDT", PositionSide: "LONG", PositionAmt: "2"},
		{Symbol: "ETHUSDT", PositionSide: "SHORT", PositionAmt: "-1"},
	})
	if err != nil || !plan.Closing || plan.Request.Side != "BUY" || plan.Request.PositionSide != "SHORT" || plan.Request.ReduceOnly || plan.Request.Quantity != "0.13" {
		t.Fatalf("hedge close = %+v, %v", plan, err)
	}
}
