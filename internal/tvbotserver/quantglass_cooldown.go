package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	binance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
)

// quantGlassLastFlat reconstructs recent positions backwards from a current
// exchange snapshot. A full page is rejected: its history may be incomplete.
func quantGlassLastFlat(positions []binance.Position, trades []binance.UserTrade, symbol string, hedge bool) (time.Time, error) {
	if len(trades) >= 1000 {
		return time.Time{}, errors.New("Binance trade history is incomplete")
	}
	amounts := map[string]float64{"BOTH": 0, "LONG": 0, "SHORT": 0}
	for _, p := range positions {
		if p.Symbol != symbol {
			continue
		}
		side := strings.ToUpper(p.PositionSide)
		if hedge && side != "LONG" && side != "SHORT" || !hedge && side != "BOTH" {
			return time.Time{}, errors.New("position mode mismatch")
		}
		n, err := strconv.ParseFloat(p.PositionAmt, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return time.Time{}, errors.New("invalid position quantity")
		}
		amounts[side] += n
	}
	flat := func() bool {
		return math.Abs(amounts["BOTH"]) < 1e-9 && math.Abs(amounts["LONG"]) < 1e-9 && math.Abs(amounts["SHORT"]) < 1e-9
	}
	sort.Slice(trades, func(i, j int) bool {
		if trades[i].Time == trades[j].Time {
			return trades[i].ID > trades[j].ID
		}
		return trades[i].Time > trades[j].Time
	})
	for _, trade := range trades {
		side := strings.ToUpper(trade.PositionSide)
		if trade.Symbol != symbol || trade.Time <= 0 || hedge && side != "LONG" && side != "SHORT" || !hedge && side != "BOTH" {
			return time.Time{}, errors.New("invalid or incompatible trade history")
		}
		qty, err := strconv.ParseFloat(trade.Qty, 64)
		if err != nil || qty <= 0 || math.IsNaN(qty) || math.IsInf(qty, 0) {
			return time.Time{}, errors.New("invalid trade quantity")
		}
		delta := qty
		switch strings.ToUpper(trade.Side) {
		case "BUY":
		case "SELL":
			delta = -qty
		default:
			return time.Time{}, errors.New("invalid trade side")
		}
		afterFlat := flat()
		after := amounts[side]
		amounts[side] -= delta
		if afterFlat && !flat() {
			return time.UnixMilli(trade.Time).UTC(), nil
		}
		// A one-way order may reverse directly across zero. Treat it as a
		// close for the purpose of cooling down subsequent entries.
		if side == "BOTH" && after*amounts[side] < 0 {
			return time.UnixMilli(trade.Time).UTC(), nil
		}
	}
	return time.Time{}, nil
}

func quantGlassCheckCloseCooldown(ctx context.Context, client binance.Client, symbol string, hedge bool, positions []binance.Position, now time.Time, minutes int) (time.Time, error) {
	if minutes <= 0 {
		return time.Time{}, nil
	}
	trades, err := client.UserTrades(ctx, symbol, now.Add(-time.Duration(minutes)*time.Minute), now, 1000)
	if err != nil {
		return time.Time{}, fmt.Errorf("could not read Binance trade history: %w", err)
	}
	current, err := client.Positions(ctx, symbol)
	if err != nil {
		return time.Time{}, fmt.Errorf("could not recheck Binance position: %w", err)
	}
	positionKey := func(ps []binance.Position) (string, error) {
		var parts []string
		for _, p := range ps {
			if p.Symbol == symbol {
				n, e := strconv.ParseFloat(p.PositionAmt, 64)
				if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
					return "", errors.New("invalid position")
				}
				if n != 0 {
					parts = append(parts, fmt.Sprintf("%s:%g", p.PositionSide, n))
				}
			}
		}
		sort.Strings(parts)
		return strings.Join(parts, ","), nil
	}
	a, err := positionKey(positions)
	if err != nil {
		return time.Time{}, err
	}
	b, err := positionKey(current)
	if err != nil {
		return time.Time{}, err
	}
	if a != b {
		return time.Time{}, errors.New("Binance position changed during cooldown check")
	}
	closed, err := quantGlassLastFlat(current, trades, symbol, hedge)
	if err != nil {
		return time.Time{}, err
	}
	return closed, nil
}
