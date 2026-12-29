package domain

import "time"

// OptionPlan separates price action from the current cross-venue risk checks.
// A confirmed GEX regime alone is never a directional trade signal.
type OptionPlan struct {
	State   string           `json:"state"`
	Deribit string           `json:"deribit"`
	Price   OptionPriceSetup `json:"price"`
}

type OptionPriceSetup struct {
	State       string    `json:"state"`
	ClosedAt    time.Time `json:"closed_at,omitzero"`
	Close       float64   `json:"close,omitempty"`
	Lower       float64   `json:"lower,omitempty"`
	Upper       float64   `json:"upper,omitempty"`
	Direction   string    `json:"direction,omitempty"`
	Level       float64   `json:"level,omitempty"`
	BreakAt     time.Time `json:"break_at,omitzero"`
	BreakClose  float64   `json:"break_close,omitempty"`
	VolumeRatio float64   `json:"volume_ratio,omitempty"`
	VolumeOK    bool      `json:"volume_ok"`
	RetestAt    time.Time `json:"retest_at,omitzero"`
	ExpiresAt   time.Time `json:"expires_at,omitzero"`
}
