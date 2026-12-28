package domain

import "time"

// QuantGlassProfile is the confirmed value area and point of control from one
// Binance session. Missing or stale inputs are distinguishable from zero.
type QuantGlassProfile struct {
	State        string    `json:"state"`
	SessionStart time.Time `json:"session_start,omitzero"`
	SessionEnd   time.Time `json:"session_end,omitzero"`
	DataThrough  time.Time `json:"data_through,omitzero"`
	VAL          *float64  `json:"val"`
	VAH          *float64  `json:"vah"`
	POC          *float64  `json:"poc"`
}

type QuantGlassLiquidationSide struct {
	Events30m     int64   `json:"events_30m"`
	Total30mUSD   float64 `json:"total_30m_usd"`
	Largest10mUSD float64 `json:"largest_10m_usd"`
}

func (l QuantGlassLiquidationSide) Matches() bool {
	return l.Largest10mUSD >= 200000 || l.Total30mUSD > 500000
}

// Long and Short identify the liquidated positions, not the intended order.
type QuantGlassLiquidations struct {
	At    time.Time                 `json:"at"`
	Long  QuantGlassLiquidationSide `json:"long"`
	Short QuantGlassLiquidationSide `json:"short"`
}

func (l QuantGlassLiquidations) Matches(side string) bool {
	return side == "long" && l.Long.Matches() || side == "short" && l.Short.Matches()
}
