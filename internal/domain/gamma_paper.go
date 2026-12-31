package domain

import "time"

const (
	DeribitGammaSource = "deribit"
	BinanceGEXSource   = "binance_gex"
)

// GammaObservation distinguishes a sampling slot from the time its sign was knowable.
type GammaObservation struct {
	Time, Available        time.Time
	Value                  float64
	CombinedBTC, Estimated bool
	Backfill               string // statistics only, empty for native measurements
}

// GammaPaperOrder belongs solely to the historical simulator. It has no account,
// credential, order-routing or exchange execution fields.
type GammaPaperOrder struct {
	Symbol    string    `json:"symbol"`
	Source    string    `json:"source"`
	Signal    time.Time `json:"signal"`
	Available time.Time `json:"available"`
	Estimated bool      `json:"estimated_time"`
	Gamma     float64   `json:"gamma"`
	Side      string    `json:"side"`
	Filled    time.Time `json:"filled"`
	Price     float64   `json:"price"`
}

type GammaPaperTrade struct {
	Entry     GammaPaperOrder `json:"entry"`
	ExitTime  time.Time       `json:"exit_time"`
	ExitPrice float64         `json:"exit_price"`
	NetPct    float64         `json:"net_pct"`
}

type GammaPaperResult struct {
	Symbol       string            `json:"symbol"`
	Source       string            `json:"source"`
	First        time.Time         `json:"first,omitzero"`
	Last         time.Time         `json:"last,omitzero"`
	Samples      int               `json:"samples"`
	Orders       int               `json:"orders"`
	Interrupted  int               `json:"interrupted"`
	MissingPrice int               `json:"missing_price"`
	Closed       int               `json:"closed"`
	Wins         int               `json:"wins"`
	WinPct       *float64          `json:"win_pct"`
	NetPct       *float64          `json:"net_pct"`
	DrawdownPct  *float64          `json:"drawdown_pct"`
	Open         *GammaPaperOrder  `json:"open"`
	Trades       []GammaPaperTrade `json:"trades"`
}

type GammaPaperReport struct {
	From        time.Time          `json:"from"`
	To          time.Time          `json:"to"`
	FeeBPS      float64            `json:"fee_bps"`
	SlippageBPS float64            `json:"slippage_bps"`
	Results     []GammaPaperResult `json:"results"`
}
