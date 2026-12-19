package binance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (c Client) QuantGlassMarketState(ctx context.Context, symbol string) (SymbolInfo, float64, bool, error) {
	info, err := c.SymbolInfo(ctx, symbol)
	if err != nil {
		return info, 0, false, err
	}
	body, err := c.Do(ctx, http.MethodGet, "/fapi/v1/premiumIndex", url.Values{"symbol": {symbol}}, false)
	if err != nil {
		return info, 0, false, err
	}
	var mark struct {
		MarkPrice string `json:"markPrice"`
	}
	if err := json.Unmarshal(body, &mark); err != nil {
		return info, 0, false, err
	}
	price, err := strconv.ParseFloat(mark.MarkPrice, 64)
	if err != nil || !positiveQuantGlassNumber(price) {
		return info, 0, false, errors.New("invalid Binance mark price")
	}
	body, err = c.Do(ctx, http.MethodGet, "/fapi/v1/positionSide/dual", nil, true)
	if err != nil {
		return info, 0, false, err
	}
	var mode struct {
		DualSidePosition *bool `json:"dualSidePosition"`
	}
	if err := json.Unmarshal(body, &mode); err != nil || mode.DualSidePosition == nil {
		return info, 0, false, errors.New("Binance position mode unavailable")
	}
	return info, price, *mode.DualSidePosition, nil
}

type QuantGlassOrder struct {
	Request      PlaceOrderRequest
	PositionSide string
	Closing      bool
	NotionalUSD  float64
}

// PlanQuantGlassOrder makes one market order. With an opposing position, the
// order can only reduce that position and its quantity is capped at its size.
func PlanQuantGlassOrder(info SymbolInfo, price, configuredNotional float64, hedge, upward bool, positions []Position) (QuantGlassOrder, error) {
	var plan QuantGlassOrder
	if !positiveQuantGlassNumber(price) || configuredNotional < 0 || math.IsNaN(configuredNotional) || math.IsInf(configuredNotional, 0) || info.Status != "TRADING" {
		return plan, errors.New("Binance market order sizing is unavailable")
	}
	filters, err := info.TradingFilters()
	if err != nil {
		return plan, err
	}
	minQty, err := strconv.ParseFloat(filters.MinQtyForOrderType("MARKET"), 64)
	if err != nil || !positiveQuantGlassNumber(minQty) {
		return plan, errors.New("invalid Binance minimum market quantity")
	}
	minNotional := 0.0
	for _, filter := range info.Filters {
		if filter.FilterType == "MIN_NOTIONAL" {
			minNotional, err = strconv.ParseFloat(filter.Notional, 64)
			if err != nil || !positiveQuantGlassNumber(minNotional) {
				return plan, errors.New("invalid Binance minimum notional")
			}
			break
		}
	}
	if minNotional == 0 {
		return plan, errors.New("Binance minimum notional is unavailable")
	}
	req := PlaceOrderRequest{Symbol: info.Symbol, Type: "MARKET", Side: "BUY"}
	positionSide, opposite := "LONG", "SHORT"
	opposingQuantity := 0.0
	hasSameSidePosition := false
	if !upward {
		req.Side, positionSide, opposite = "SELL", "SHORT", "LONG"
	}
	for _, position := range positions {
		if position.Symbol != info.Symbol {
			continue
		}
		qty, err := strconv.ParseFloat(position.PositionAmt, 64)
		if err != nil || math.IsNaN(qty) || math.IsInf(qty, 0) {
			return plan, errors.New("invalid Binance position quantity")
		}
		if qty == 0 {
			continue
		}
		side := strings.ToUpper(position.PositionSide)
		if hedge && side != "LONG" && side != "SHORT" || !hedge && side != "BOTH" {
			return plan, errors.New("Binance position mode changed during evaluation")
		}
		if side == "BOTH" {
			side = "LONG"
			if qty < 0 {
				side = "SHORT"
			}
		}
		if side == opposite {
			plan.Closing = true
			positionSide = opposite
			opposingQuantity = math.Abs(qty)
			break
		}
		hasSameSidePosition = side == positionSide
	}
	if !plan.Closing && hasSameSidePosition {
		return plan, errors.New("same-direction position already open")
	}
	step := filters.StepSizeForOrderType("MARKET")
	wanted := math.Max(minQty, math.Max(minNotional, configuredNotional)/price)
	quantity := formatStep(wanted, step, true)
	if plan.Closing && compareDecimal(quantity, strconv.FormatFloat(opposingQuantity, 'f', -1, 64)) > 0 {
		quantity = formatStep(opposingQuantity, step, false)
	}
	qty, err := strconv.ParseFloat(quantity, 64)
	if err != nil || !positiveQuantGlassNumber(qty) || qty < minQty {
		return plan, errors.New("quantity is below the Binance market minimum")
	}
	if max := filters.MaxQtyForOrderType("MARKET"); max != "" && compareDecimal(quantity, max) > 0 {
		return plan, fmt.Errorf("quantity exceeds Binance maximum market quantity %s", max)
	}
	req.Quantity = quantity
	if hedge {
		req.PositionSide = positionSide
	} else {
		req.ReduceOnly = plan.Closing
	}
	return QuantGlassOrder{Request: req, PositionSide: strings.ToLower(positionSide), Closing: plan.Closing, NotionalUSD: qty * price}, nil
}

func positiveQuantGlassNumber(value float64) bool {
	return value > 0 && !math.IsInf(value, 0)
}
