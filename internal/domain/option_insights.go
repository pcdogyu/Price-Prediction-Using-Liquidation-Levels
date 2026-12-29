package domain

import "time"

type GEXSample struct {
	Time time.Time `json:"time"`
	Net  float64   `json:"net"`
}

type OptionInsights struct {
	Plan       OptionPlan `json:"plan"`
	Mark       *float64   `json:"mark"`
	MarkTime   time.Time  `json:"mark_time"`
	State      string     `json:"state"`
	ChainTime  time.Time  `json:"chain_time"`
	Net        *float64   `json:"net"`
	Flip       *float64   `json:"flip"`
	Wall       *float64   `json:"wall"`
	IV         *float64   `json:"iv"`
	NextExpiry time.Time  `json:"next_expiry"`
	Expiring   *float64   `json:"expiring"`
	Projected  *float64   `json:"projected"`
	Settlement time.Time  `json:"settlement"`
	Before     *GEXSample `json:"before"`
	After      *GEXSample `json:"after"`
	Crossing   *GEXSample `json:"crossing"`
	Confirmed  bool       `json:"confirmed"`
	HistoryOK  bool       `json:"history_ok"`
}
