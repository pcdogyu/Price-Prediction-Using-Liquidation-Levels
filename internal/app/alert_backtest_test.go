package app

import (
	"math"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/valuearea"
)

func TestAggressiveDirectionReplayPairsSignalsAndRecalculatesExits(t *testing.T) {
	start := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	signal := alertBacktestEntry{symbol: "ETHUSDT", at: start, side: "short", additions: 1}
	for i := 1; i <= 16; i++ {
		signal.candles = append(signal.candles, domain.Candle{
			Time: start.Add(time.Duration(i) * time.Minute), Open: 100, Close: 100,
		})
	}
	// A long hits take profit on the first close and exits at 103. A short
	// hits stop loss on the second close and exits at 106.
	signal.candles[0].Close, signal.candles[1].Close, signal.candles[2].Close = 101.3, 103, 106
	gapped := signal
	gapped.candles = append([]domain.Candle(nil), signal.candles[:4]...)
	gapped.candles = append(gapped.candles, signal.candles[5:]...)
	params := DefaultAlertBacktestParameters()
	rows := scoreAggressiveDirections([]alertBacktestEntry{signal, gapped}, params, start, start.Add(alertBacktestWindow))
	if len(rows) != 2 || rows[0].Candidates != 2 || rows[0].Trades != 1 || rows[1].Trades != 0 {
		t.Fatalf("expected one complete 15 minute sample and no complete 1 hour sample: %+v", rows)
	}
	cost := (params.FeeBps + params.SlippageBps) / 10000
	if math.Abs(rows[0].ForwardNetPnL-(-60-2060*cost)) > 1e-9 || math.Abs(rows[0].ReverseNetPnL-(30-2030*cost)) > 1e-9 {
		t.Fatalf("expected independent exit prices and round trip costs: %+v", rows[0])
	}
}

func noCostAlertBacktestParams() AlertBacktestParameters {
	params := DefaultAlertBacktestParameters()
	params.FeeBps = 0
	params.SlippageBps = 0
	return params
}

func TestScoreAlertBacktestUsesNextCloseAndCapsAddOns(t *testing.T) {
	base := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	params := noCostAlertBacktestParams()
	params.InitialEquity = 10000
	params.Leverage = 2
	metrics := scoreAlertBacktest([]alertBacktestEntry{
		{
			at:        base,
			price:     100,
			side:      "long",
			additions: 2, // capped to one add-on
			candles: []domain.Candle{
				{Time: base.Add(5 * time.Minute), Close: 101},
				{Time: base.Add(10 * time.Minute), Close: 102}, // TP triggers
				{Time: base.Add(15 * time.Minute), Close: 103}, // next close exits
			},
		},
		{
			at:    base.Add(time.Minute),
			price: 100,
			side:  "short",
			candles: []domain.Candle{
				{Time: base.Add(6 * time.Minute), Close: 98},  // TP triggers
				{Time: base.Add(11 * time.Minute), Close: 99}, // next close exits
			},
		},
	}, params)

	if metrics.trades != 2 || metrics.additions != 1 || metrics.wins != 2 {
		t.Fatalf("unexpected trade accounting: %+v", metrics)
	}
	if metrics.finalEquity != 10140 || metrics.grossProfit != 140 || metrics.maxDrawdown != 0 {
		t.Fatalf("unexpected score: %+v", metrics)
	}
}

func TestScoreAlertBacktestStopLossAndMissingNextCandle(t *testing.T) {
	base := time.Date(2026, 10, 26, 1, 0, 0, 0, time.UTC)
	params := noCostAlertBacktestParams()
	metrics := scoreAlertBacktest([]alertBacktestEntry{
		{
			at:    base,
			price: 100,
			side:  "long",
			candles: []domain.Candle{
				{Time: base.Add(5 * time.Minute), Close: 98}, // SL triggers
				{Time: base.Add(6 * time.Minute), Close: 99}, // next close exits
			},
		},
		{
			at:    base.Add(time.Minute),
			price: 100,
			side:  "short",
			candles: []domain.Candle{
				{Time: base.Add(16 * time.Minute), Close: 90}, // no next candle
			},
		},
	}, params)
	if metrics.trades != 1 || metrics.finalEquity != 9990 || metrics.grossLoss != 10 || metrics.maxDrawdown != 0.1 {
		t.Fatalf("unexpected stop-loss/missing-candle score: %+v", metrics)
	}
}

func TestScoreAlertBacktestUsesWeightedAverageAndLeverage(t *testing.T) {
	base := time.Date(2026, 10, 26, 2, 0, 0, 0, time.UTC)
	params := noCostAlertBacktestParams()
	params.InitialEquity = 10000
	params.EntryNotionalUSD = 1000
	params.Leverage = 3
	params.MaxAddOns = 1
	metrics := scoreAlertBacktest([]alertBacktestEntry{{
		at:          base,
		price:       100,
		side:        "long",
		additions:   1,
		addOnPrices: []float64{90},
		candles: []domain.Candle{
			{Time: base.Add(15 * time.Minute), Close: 100},
			{Time: base.Add(16 * time.Minute), Close: 101},
		},
	}}, params)
	// Each order is $1,000 margin at 3x: 30 units at 100 and 33.333... at 90.
	// The quantity-weighted entry is 94.7368..., so the $101 exit earns 396.67.
	if metrics.trades != 1 || metrics.additions != 1 || metrics.finalEquity < 10396.66 || metrics.finalEquity > 10396.67 {
		t.Fatalf("unexpected weighted-average/leverage score: %+v", metrics)
	}
}

func TestScoreAlertBacktestUsesRequestedHoldingDeadline(t *testing.T) {
	base := time.Date(2026, 10, 26, 4, 0, 0, 0, time.UTC)
	params := noCostAlertBacktestParams()
	params.TakeProfitPct = 10
	params.StopLossPct = 10
	entry := alertBacktestEntry{
		at:    base,
		price: 100,
		side:  "long",
		candles: []domain.Candle{
			{Time: base.Add(15 * time.Minute), Close: 100},
			{Time: base.Add(time.Hour), Close: 100},
			{Time: base.Add(time.Hour + time.Minute), Close: 101},
		},
	}
	shortHolding := scoreAlertBacktestForHolding([]alertBacktestEntry{entry}, params, 15*time.Minute)
	longHolding := scoreAlertBacktestForHolding([]alertBacktestEntry{entry}, params, time.Hour)
	if shortHolding.trades != 1 || shortHolding.finalEquity != params.InitialEquity {
		t.Fatalf("15m holding should exit at the next flat candle: %+v", shortHolding)
	}
	if longHolding.trades != 1 || longHolding.finalEquity != params.InitialEquity+10 {
		t.Fatalf("1h holding should exit at the next profitable candle: %+v", longHolding)
	}
}

func TestScoreAlertBacktestSubtractsRoundTripFeesAndSlippage(t *testing.T) {
	base := time.Date(2026, 10, 26, 6, 0, 0, 0, time.UTC)
	params := DefaultAlertBacktestParameters()
	params.TakeProfitPct = 10
	params.StopLossPct = 10
	metrics := scoreAlertBacktest([]alertBacktestEntry{{
		at: base, price: 100, side: "long",
		candles: []domain.Candle{
			{Time: base.Add(15 * time.Minute), Close: 100},
			{Time: base.Add(16 * time.Minute), Close: 101},
		},
	}}, params)
	// $1,000 entry turnover and $1,010 exit turnover, each charged once per side.
	if metrics.trades != 1 || metrics.grossPnL != 10 || metrics.fees < 1.004 || metrics.fees > 1.006 || metrics.slippage < 0.401 || metrics.slippage > 0.403 || metrics.netPnL < 8.592 || metrics.netPnL > 8.594 || metrics.finalEquity < 10008.592 || metrics.finalEquity > 10008.594 {
		t.Fatalf("unexpected net cost accounting: %+v", metrics)
	}
}

func TestScoreAlertGammaBreakdownKeepsBaselineAndSplitsBySymbolAndRegime(t *testing.T) {
	base := time.Date(2026, 10, 26, 7, 0, 0, 0, time.UTC)
	params := noCostAlertBacktestParams()
	entries := []alertBacktestEntry{
		{at: base, price: 100, side: "long", symbol: "BTCUSDT", gammaAvailable: true, gammaRegime: "positive", gammaConfirmed: true, candles: []domain.Candle{{Time: base.Add(time.Minute), Close: 101}, {Time: base.Add(2 * time.Minute), Close: 102}}},
		{at: base.Add(time.Second), price: 100, side: "short", symbol: "ETHUSDT", gammaAvailable: false, candles: []domain.Candle{{Time: base.Add(time.Minute), Close: 100}, {Time: base.Add(2 * time.Minute), Close: 98}, {Time: base.Add(3 * time.Minute), Close: 97}}},
	}
	rows, coverage := scoreAlertGammaBreakdown(entries, params, time.Minute, "alert")
	if coverage != 1 {
		t.Fatalf("Gamma coverage=%d, want one covered signal", coverage)
	}
	counts := map[string]int{}
	for _, row := range rows {
		if row.Signal != "alert" {
			t.Fatalf("row lost originating signal: %+v", row)
		}
		counts[row.Scenario+"/"+row.Symbol+"/"+row.Regime] = row.Trades
	}
	if counts["baseline/BTCUSDT/positive"] != 1 || counts["baseline/ETHUSDT/unknown"] != 1 || counts["confirmed_regime/BTCUSDT/positive"] != 1 || counts["confirmed_regime/ETHUSDT/unknown"] != 0 {
		t.Fatalf("unexpected symbol/regime scenario groups: %+v", counts)
	}
}

func TestBacktestEventsThroughRejectsFutureSignals(t *testing.T) {
	base := time.Date(2026, 10, 26, 5, 0, 0, 0, time.UTC)
	events := backtestEventsThrough([]domain.LiquidationEvent{
		{Symbol: "BTCUSDT", EventTime: base.Add(-time.Minute)},
		{Symbol: "BTCUSDT", EventTime: base},
		{Symbol: "BTCUSDT", EventTime: base.Add(time.Minute)},
	}, base)
	if len(events) != 2 || !events[1].EventTime.Equal(base) {
		t.Fatalf("future events must not enter the report replay: %+v", events)
	}
}

func TestValueAreaBacktestUsesGammaAndRearmsAfterCloseOnlyCrossing(t *testing.T) {
	base := time.Date(2026, 10, 26, 3, 0, 0, 0, time.UTC)
	val, vah := 100.0, 110.0
	snapshots := []domain.VolumeProfileSnapshot{{
		Symbol: "BTCUSDT", Time: base.Add(-time.Minute), SessionStart: base.Truncate(24 * time.Hour),
		VAL: val, VAH: vah, Complete: true,
	}}
	negative, positive := -0.5, 0.5
	gamma := []domain.OptionGammaPoint{
		{Symbol: "BTCUSDT", Time: base.Add(-time.Minute), Gamma: &negative, State: "ok"},
		{Symbol: "BTCUSDT", Time: base.Add(2 * time.Minute), Gamma: &positive, State: "ok"},
	}
	candles := []domain.Candle{
		{Time: base, Close: 105},
		{Time: base.Add(time.Minute), Close: 99},      // Gamma < 0: close-only.
		{Time: base.Add(2 * time.Minute), Close: 105}, // Re-arm inside the value area.
		{Time: base.Add(3 * time.Minute), Close: 111}, // Gamma > 0: open short.
	}
	signals := valueAreaBacktestSignals("BTCUSDT", candles, snapshots, gamma, base, base.Add(3*time.Minute))
	if len(signals) != 2 || signals[0].PositionEffect != "close" || signals[1].PositionEffect != "open" || signals[1].Side != "short" {
		t.Fatalf("unexpected value-area backtest signals: %+v", signals)
	}
}

func TestValueAreaBacktestAdaptiveModeRequiresTradesForNegativeGamma(t *testing.T) {
	base := time.Date(2026, 10, 26, 4, 0, 0, 0, time.UTC)
	val, vah := 100.0, 110.0
	snapshots := []domain.VolumeProfileSnapshot{{
		Symbol: "BTCUSDT", Time: base.Add(-time.Minute), SessionStart: base.Truncate(24 * time.Hour),
		VAL: val, VAH: vah, Complete: true,
	}}

	positive := 0.5
	positiveSignals := valueAreaBacktestSignalsWithMode(
		"BTCUSDT",
		[]domain.Candle{{Time: base, Close: 111}, {Time: base.Add(time.Minute), Close: 110}},
		snapshots,
		[]domain.OptionGammaPoint{{Symbol: "BTCUSDT", Time: base.Add(-time.Minute), Gamma: &positive, State: "ok"}},
		base, base.Add(time.Minute), nil, valuearea.StrategyModeAdaptive,
	)
	if len(positiveSignals) != 1 || positiveSignals[0].Side != "short" || positiveSignals[0].Boundary != "vah" || positiveSignals[0].PositionEffect != "open" {
		t.Fatalf("positive adaptive backtest signals = %+v", positiveSignals)
	}

	negative := -0.5
	negativeSignals := valueAreaBacktestSignalsWithMode(
		"BTCUSDT",
		[]domain.Candle{{Time: base, Close: 105}, {Time: base.Add(time.Minute), Close: 111}},
		snapshots,
		[]domain.OptionGammaPoint{{Symbol: "BTCUSDT", Time: base.Add(-time.Minute), Gamma: &negative, State: "ok"}},
		base, base.Add(time.Minute), nil, valuearea.StrategyModeAdaptive,
	)
	if len(negativeSignals) != 0 {
		t.Fatalf("candle closes cannot confirm a negative Gamma crossing: %+v", negativeSignals)
	}
}

func TestValueAreaBacktestDiscardsSnapshotAtSessionReset(t *testing.T) {
	reset := time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC)
	snapshots := []domain.VolumeProfileSnapshot{
		{Symbol: "BTCUSDT", Time: reset.Add(-time.Minute), SessionStart: reset.Truncate(24 * time.Hour), VAL: 100, VAH: 110, Complete: true},
		{Symbol: "BTCUSDT", Time: reset.Add(time.Minute), SessionStart: reset, VAL: 101, VAH: 109, Complete: true},
	}
	candles := []domain.Candle{
		{Time: reset.Add(-time.Minute), Close: 105},
		{Time: reset, Close: 111},
		{Time: reset.Add(time.Minute), Close: 105},
		{Time: reset.Add(2 * time.Minute), Close: 111},
	}
	signals := valueAreaBacktestSignalsWithWindow("BTCUSDT", candles, snapshots, nil, candles[0].Time, candles[3].Time, nil)
	if len(signals) != 1 || !signals[0].CreatedAt.Equal(candles[3].Time) || signals[0].Side != "short" {
		t.Fatalf("expected only a crossing against the new session: %+v", signals)
	}
}
