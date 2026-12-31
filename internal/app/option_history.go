package app

import (
	"context"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// Leave time for this minute's collectors, but don't wait on a particular
// exchange: failed attempts and stale inputs also need a historical decision.
const optionRecordOffset = 50 * time.Second

func (s *Service) optionHistoryLoop(ctx context.Context) {
	next := time.Now().UTC().Truncate(time.Minute).Add(optionRecordOffset)
	for {
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		now := time.Now().UTC()
		s.recordOptionDecisions(ctx, now)
		// Never evaluate missed minutes with data acquired later.
		next = now.Truncate(time.Minute).Add(time.Minute + optionRecordOffset)
	}
}

func (s *Service) recordOptionDecisions(ctx context.Context, now time.Time) {
	for _, symbol := range s.gammaSymbols() {
		if ctx.Err() != nil {
			return
		}
		name := "option_history_" + symbol
		sampleCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := s.recordOptionDecision(sampleCtx, symbol, now)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.health.Fail(name, err)
			s.log.Warn("option decision archive failed", "symbol", symbol, "error", err)
			continue
		}
		s.health.Touch(name, 1)
	}
}

func (s *Service) recordOptionDecision(ctx context.Context, symbol string, now time.Time) error {
	item, err := s.currentOptionSeries(ctx, symbol, now)
	if err != nil {
		return err
	}
	minute := now.UTC().Truncate(time.Minute)
	d := domain.OptionDecision{
		Symbol: symbol, Minute: minute, AsOf: now.UTC(), Insights: *item.Insights,
		Action: item.Insights.Plan.Action(),
		Parameters: domain.OptionParameters{Version: 1, Lookback: optionLookback, VolumeRatio: optionVolumeRatio,
			RetestTolerance: optionRetestTolerance, RetestBars: optionRetestBars, FlipBufferPct: optionFlipBufferPct, Confirmations: optionConfirmations},
		DeribitState: item.State, Deribit: item.Latest, LastAttempt: item.LastAttempt, AttemptFailed: item.LastError != "",
	}
	// The market DB has a shorter retention window. Keep one closed OHLCV
	// observation per slot for resampling, never a still-forming candle.
	start := minute.Add(-time.Minute)
	if rows, e := s.store.CandlesRange(ctx, symbol, start, minute); e == nil && len(rows) == 1 {
		c := rows[0]
		if c.Time.Equal(start) && c.VolumeUSD > 0 && c.Low > 0 && c.Low <= min(c.Open, c.Close) && c.High >= max(c.Open, c.Close) {
			d.PreviousMinute = &domain.MarketCandle{Time: c.Time, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close,
				VolumeUSD: c.VolumeUSD, TakerBuyUSD: c.TakerBuyUSD, Complete: true, ExchangeCount: 1}
		}
	}
	d.EvaluatedAt = time.Now().UTC()
	return s.store.SaveOptionDecision(ctx, d)
}

func (s *Service) OptionHistory(ctx context.Context, symbol string, from, to time.Time) ([]domain.OptionHistoryEntry, error) {
	return s.store.OptionHistory(ctx, symbol, from, to)
}

func (s *Service) OptionChanges(ctx context.Context, symbol string, from, to time.Time) (domain.OptionChanges, error) {
	return s.store.OptionChanges(ctx, symbol, from, to)
}
