package domain

import "time"

// OptionChainSnapshot retains the inputs used by the options page without
// duplicating individual strikes or changing the compact alert history.
type OptionChainSnapshot struct {
	GammaFlipSnapshot
	ObservedAt time.Time     `json:"observed_at"`
	GammaWall  *float64      `json:"gamma_wall"`
	ATMIV24h   *float64      `json:"atm_iv_24h"`
	Expiries   []GammaExpiry `json:"expiries"`
}

type OptionParameters struct {
	Version         int     `json:"version"`
	Lookback        int     `json:"lookback"`
	VolumeRatio     float64 `json:"volume_ratio"`
	RetestTolerance float64 `json:"retest_tolerance"`
	RetestBars      int     `json:"retest_bars"`
	FlipBufferPct   float64 `json:"flip_buffer_pct"`
	Confirmations   int     `json:"confirmations"`
}

// Minute is an index, not the time at which the decision became available.
// Use EvaluatedAt for replay and retain wait decisions even when inputs fail.
type OptionDecision struct {
	Symbol         string            `json:"symbol"`
	Minute         time.Time         `json:"minute"`
	AsOf           time.Time         `json:"as_of"`
	EvaluatedAt    time.Time         `json:"evaluated_at"`
	Action         string            `json:"action"`
	Parameters     OptionParameters  `json:"parameters"`
	Insights       OptionInsights    `json:"insights"`
	DeribitState   string            `json:"deribit_state"`
	Deribit        *OptionGammaPoint `json:"deribit"`
	LastAttempt    *time.Time        `json:"last_attempt,omitempty"`
	AttemptFailed  bool              `json:"attempt_failed"`
	PreviousMinute *MarketCandle     `json:"previous_minute"`
}

func (p OptionPlan) Action() string {
	if p.State == "confirmed" && p.Price.State == "held" && p.Price.VolumeOK && p.Deribit == "aligned" && p.Price.Level > 0 {
		switch p.Price.Direction {
		case "up":
			return "long"
		case "down":
			return "short"
		}
	}
	return "wait"
}

type OptionHistoryEntry struct {
	OptionDecision
	Chain *OptionChainSnapshot `json:"chain"`
}

// A blank Previous marks a baseline, never an inferred transition.
type OptionChange struct {
	EvaluatedAt time.Time `json:"evaluated_at"`
	Previous    string    `json:"previous,omitempty"`
	Action      string    `json:"action"`
	State       string    `json:"state"`
	Deribit     string    `json:"deribit"`
	GapMinutes  int64     `json:"gap_minutes,omitempty"`
}

type OptionChanges struct {
	LastAction string         `json:"last_action,omitempty"`
	FirstAt    time.Time      `json:"first_at,omitzero"`
	LastAt     time.Time      `json:"last_at,omitzero"`
	Events     []OptionChange `json:"events"`
}
