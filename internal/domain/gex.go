package domain

// GEXMinute covers [Start, Start+60000). Monetary values are dollars per
// 1% move of the index. Nil distinguishes missing observations from zero.
type GEXMinute struct {
	Premium                                             *Premium
	Symbol                                              string
	Start                                               int64
	Open, Close, OI, Call, Put                          *float64
	Expected, Observed, Trades, Blocks, Expired, Listed int
	OITime, MarkTime                                    int64
	PositionIssue, TradeIssue                           string
}

// Premium describes a complete minute of non-block option trades.
type Premium struct {
	Buy, Sell, Calls, Puts float64
}

type GEXPosition struct {
	Exposure, Weight float64 // underlying quantity, dollars per underlying unit
	Sign             int
	Expiry, Observed int64
}
type GEXBaseline struct {
	At        int64
	Net       float64
	Positions map[string]GEXPosition
}

const GEXMinuteMS int64 = 60000
