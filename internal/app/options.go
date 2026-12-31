package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
)

type optionGammaAttempt struct {
	at    time.Time
	error string
}

func (s *Service) recordOptionGamma(ctx context.Context, symbol string, point domain.OptionGammaPoint, err error) {
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		point.ObservedAt = time.Now().UTC()
		err = s.store.SaveOptionGamma(ctx, point)
	}
	attempt := optionGammaAttempt{at: time.Now().UTC()}
	if err != nil {
		attempt.error = err.Error()
		s.health.Fail("deribit_options_"+symbol, err)
		s.log.Warn("Deribit Gamma collection failed", "symbol", symbol, "error", err)
	} else if point.State == "partial" {
		s.health.Touch("deribit_options_"+symbol, float64(point.Contracts)/float64(point.SelectedContracts))
		s.health.Fail("deribit_options_"+symbol, errors.New(point.Warning))
	} else {
		s.health.Touch("deribit_options_"+symbol, float64(point.Contracts)/float64(point.SelectedContracts))
	}
	s.dashboard.Lock()
	s.dashboard.deribitAttempts[symbol] = attempt
	if err == nil {
		s.dashboard.deribit[symbol] = point
	}
	s.dashboard.Unlock()
}

func (s *Service) deribitGammaLoop(ctx context.Context) {
	interval := time.Duration(domain.OptionGammaRefreshSeconds) * time.Second
	scheduledAt := time.Now().UTC().Truncate(interval)
	for {
		_ = s.collectDeribitGamma(ctx, scheduledAt)
		next := scheduledAt.Add(interval)
		if !next.After(time.Now().UTC()) {
			next = time.Now().UTC().Truncate(interval).Add(interval)
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			scheduledAt = next
		}
	}
}

func (s *Service) collectDeribitGamma(ctx context.Context, scheduledAt time.Time) error {
	return s.withTaskRun(ctx, "deribit-gamma", func() error {
		client := exchange.NewDeribitClient()
		started := time.Now()
		success, failed := 0, 0
		for _, currency := range []string{"BTC", "ETH"} {
			cc, cancel := context.WithTimeout(ctx, 75*time.Second)
			point, err := client.Gamma(cc, currency, scheduledAt)
			cancel()
			if err == nil {
				// The source timestamps remain in SourceFrom/SourceTo. Time identifies
				// this service's aligned one-minute sampling slot.
				point.Time = scheduledAt
			}
			s.recordOptionGamma(ctx, currency+"USDT", point, err)
			if err != nil || point.State == "partial" || point.State == "unavailable" {
				failed++
			} else {
				success++
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if failed > 0 {
			s.log.Warn("Deribit Gamma collection cycle complete", "symbols", success+failed, "success", success, "failed", failed, "elapsed", time.Since(started))
			return fmt.Errorf("Deribit Gamma collection failed for %d of %d symbols", failed, success+failed)
		}
		s.log.Info("Deribit Gamma collection cycle complete", "symbols", success+failed, "success", success, "failed", failed, "elapsed", time.Since(started))
		return nil
	})
}

func (s *Service) Options(ctx context.Context, hours int) (domain.OptionsView, error) {
	view, err := s.OptionsMetadata(ctx, hours)
	if err != nil {
		return view, err
	}
	for i := range view.Series {
		item := &view.Series[i]
		item.Points, err = s.store.OptionGammaHistory(ctx, item.Symbol, view.From, view.To)
		if err != nil {
			return view, err
		}
	}
	return view, nil
}

// OptionsMetadata fixes a single time window and current state for both symbols.
// Long chart requests read the series separately so they never need to hold a
// year of detailed contract data in memory.
func (s *Service) OptionsMetadata(ctx context.Context, hours int) (domain.OptionsView, error) {
	if hours < 1 || hours > domain.OptionGammaMaxHours {
		return domain.OptionsView{}, fmt.Errorf("hours must be between 1 and %d", domain.OptionGammaMaxHours)
	}
	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(domain.OptionGammaMaxHours) * time.Hour)
	view := domain.OptionsView{Source: "deribit", Method: domain.DeribitGammaMethod, From: now.Add(-time.Duration(hours) * time.Hour), To: now, Hours: hours, RefreshSeconds: domain.OptionGammaRefreshSeconds, RetentionDays: domain.OptionGammaRetentionDays, DenseHours: domain.OptionGammaDenseHours, ArchiveMinutes: domain.OptionGammaArchiveMinutes, Series: []domain.OptionGammaSeries{}}
	var err error
	view.AvailableFrom, err = s.store.OptionGammaAvailableFrom(ctx, cutoff)
	if err != nil {
		return view, err
	}
	for _, symbol := range []string{"BTCUSDT", "ETHUSDT"} {
		item, err := s.currentOptionSeries(ctx, symbol, now)
		if err != nil {
			return view, err
		}
		view.Series = append(view.Series, item)
	}
	return view, nil
}

// Keep the minute recorder and all chart windows on the same evaluation path.
func (s *Service) currentOptionSeries(ctx context.Context, symbol string, now time.Time) (domain.OptionGammaSeries, error) {
	cutoff := now.Add(-time.Duration(domain.OptionGammaMaxHours) * time.Hour)
	item := domain.OptionGammaSeries{Symbol: symbol, Underlying: strings.TrimSuffix(symbol, "USDT"), State: "unavailable"}
	s.dashboard.RLock()
	point, hasPoint := s.dashboard.deribit[symbol]
	attempt, hasAttempt := s.dashboard.deribitAttempts[symbol]
	s.dashboard.RUnlock()
	if !hasPoint {
		var err error
		point, err = s.store.LatestOptionGamma(ctx, symbol)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return item, err
		}
		hasPoint = err == nil
	}
	if hasAttempt {
		item.LastAttempt = &attempt.at
		item.LastError = attempt.error
	}
	if hasPoint && !point.Time.Before(cutoff) {
		item.Latest = &point
		item.State = point.State
		if now.Sub(point.Time) > domain.OptionGammaStaleAfter {
			item.State = "stale"
		} else if item.LastError != "" {
			item.State = "partial"
		}
	}
	item.Insights = s.optionInsights(ctx, symbol, now)
	setup := s.optionPriceSetup(ctx, symbol, now)
	item.Insights.Plan = evaluateOptionPlan(now, item.Insights, item.State, item.Latest, setup)
	return item, nil
}

// WalkBTCOpens reads price independently of Gamma so a missing observation
// doesn't erase a candle. Each pair is [UTC milliseconds, Binance minute open].
func (s *Service) WalkBTCOpens(ctx context.Context, from, to time.Time, yield func([][2]float64) error) error {
	for from.Before(to) {
		end := from.Add(48 * time.Hour)
		if end.After(to) {
			end = to
		}
		candles, err := s.store.CandlesRange(ctx, "BTCUSDT", from, end)
		if err != nil {
			return err
		}
		opens := make([][2]float64, 0, len(candles))
		for _, c := range candles {
			if c.Open > 0 {
				opens = append(opens, [2]float64{float64(c.Time.UnixMilli()), c.Open})
			}
		}
		if len(opens) > 0 {
			if err := yield(opens); err != nil {
				return err
			}
		}
		from = end
	}
	return nil
}

// Each SQLite read ends before the batch is sent to the client. A slow
// download must not pin the options database WAL for the whole request.
func (s *Service) WalkOptionGamma(ctx context.Context, symbol string, from, to time.Time, yield func([]domain.OptionGammaPoint) error) error {
	for from.Before(to) {
		end := from.Add(48 * time.Hour)
		if end.After(to) {
			end = to
		}
		points, err := s.store.OptionGammaHistory(ctx, symbol, from, end)
		if err != nil {
			return err
		}
		if len(points) > 0 {
			if err = yield(points); err != nil {
				return err
			}
		}
		from = end
	}
	return nil
}
