package app

import (
	"context"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/alert"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/volumeprofile"
)

const (
	valueAreaProfileMaxAge = 10 * time.Minute

	// A few missing minutes are normally an internal polling gap. Repair those
	// gaps from Binance, but do not turn a mostly empty local store into a
	// per-event historical downloader.
	alertCandleRepairMinCoverage = 60
	alertCandleRepairCooldown    = 30 * time.Second
	alertCandleRepairTimeout     = 8 * time.Second
	alertCandleRepairInterval    = time.Minute
	alertCandleRepairInitialWait = 5 * time.Second
)

func (s *Service) alertCandleRepairLoop(ctx context.Context) {
	timer := time.NewTimer(alertCandleRepairInitialWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	s.repairConfiguredAlertCandles(ctx)
	ticker := time.NewTicker(alertCandleRepairInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.repairConfiguredAlertCandles(ctx)
		}
	}
}

func (s *Service) repairConfiguredAlertCandles(ctx context.Context) {
	if s.alerts == nil {
		return
	}
	cfg := s.alerts.engine.Config()
	now := time.Now().UTC()
	historyMinutes := alertMarketHistoryMinutes(cfg)
	from := now.Add(-time.Duration(historyMinutes) * time.Minute)
	to := now.Add(time.Minute)
	var checked, candidates, repairedCount int
	for _, configured := range s.backgroundSymbols() {
		if ctx.Err() != nil {
			return
		}
		symbol := strings.ToUpper(strings.TrimSpace(configured))
		if symbol == "" {
			continue
		}
		total, usable, err := s.store.BinanceCandleCoverage(ctx, symbol, from, to, cfg.VWAPRangeMinutes)
		checked++
		if err != nil || (cfg.VWAPRangeMinutes > 0 && usable >= cfg.VWAPRangeMinutes) || total < alertCandleRepairMinimum(cfg) {
			continue
		}
		// Confirm candidates through the original candle reader and range check
		// before claiming a repair, including validation of old candle rows.
		candidates++
		rows, err := s.store.CandlesRange(ctx, symbol, from, to)
		_, _, rangeReady := alert.DonchianRange(rows, cfg.VWAPRangeMinutes)
		if err != nil || rangeReady {
			continue
		}
		if !s.alertCandleRepairCandidate(symbol, rows, cfg) || !s.claimAlertCandleRepair(symbol, now) {
			continue
		}
		repaired, ok := s.repairAlertCandleWindow(ctx, symbol, now, cfg)
		if !ok {
			continue
		}
		if err := s.store.UpsertCandles(ctx, repaired); err != nil {
			s.log.Warn("store alert candle repair failed", "symbol", symbol, "error", err)
		} else {
			repairedCount++
		}
	}
	if s.log != nil {
		s.log.Info("alert candle repair scan complete", "symbols", checked, "candidates", candidates, "repaired", repairedCount, "elapsed", time.Since(now))
	}
}

// liquidationMarketContext builds the 1m market window used by the radar. The
// liquidation event price is overlaid on the current minute so a just-arrived
// cascade is evaluated against the newest price even when the minute candle is
// still being written by the regular market poller.
func (s *Service) liquidationMarketContext(ctx context.Context, event domain.LiquidationEvent, cfg alert.Config) alert.MarketContext {
	period := cfg.VWAPPeriodMinutes
	if period <= 0 {
		period = 240
	}
	historyMinutes := alertMarketHistoryMinutes(cfg)
	at := event.EventTime.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	event.EventTime = at
	from := at.Add(-time.Duration(historyMinutes) * time.Minute)
	to := at.Add(time.Minute)
	symbol := strings.ToUpper(strings.TrimSpace(event.Symbol))
	withValueArea := func(market alert.MarketContext) alert.MarketContext {
		profile, profileErr := s.currentVolumeProfile(ctx, symbol)
		if profileErr != nil || profile.State != "ok" || !volumeProfileFreshAt(profile, at) || profile.VAL == nil || profile.VAH == nil {
			return market
		}
		session, sessionErr := volumeprofile.SessionAt(at)
		if sessionErr != nil || !profile.SessionStart.Equal(session.Start) {
			return market
		}
		market.ValueAreaVAL = *profile.VAL
		market.ValueAreaVAH = *profile.VAH
		market.ValueAreaReady = true
		return market
	}
	rows, err := s.store.CandlesRange(ctx, symbol, from, to)
	if err != nil {
		return withValueArea(alert.MarketContext{Price: event.Price})
	}
	market := buildLiveLiquidationMarketContext(event, cfg, rows)
	needsRepair := s.alertCandleRepairCandidate(symbol, rows, cfg)
	if len(rows) == 0 && s.isConfiguredAlertSymbol(symbol) {
		needsRepair = true
	}
	if market.DonchianReady || !needsRepair || !s.claimAlertCandleRepair(symbol, time.Now().UTC()) {
		return withValueArea(market)
	}
	repaired, ok := s.repairAlertCandleWindow(ctx, symbol, event.EventTime, cfg)
	if !ok {
		return withValueArea(market)
	}
	if err := s.store.UpsertCandles(ctx, repaired); err != nil {
		s.log.Warn("store alert candle repair failed", "symbol", symbol, "error", err)
	}
	return withValueArea(buildLiveLiquidationMarketContext(event, cfg, repaired))
}

func (s *Service) alertCandleRepairCandidate(symbol string, rows []domain.Candle, cfg alert.Config) bool {
	return len(rows) >= alertCandleRepairMinimum(cfg) && s.isConfiguredAlertSymbol(symbol)
}

func alertCandleRepairMinimum(cfg alert.Config) int {
	rangeMinutes := cfg.VWAPRangeMinutes
	if rangeMinutes <= 0 {
		rangeMinutes = 24 * 60
	}
	return rangeMinutes - alertCandleRepairMinCoverage
}

func (s *Service) isConfiguredAlertSymbol(symbol string) bool {
	for _, configured := range s.backgroundSymbols() {
		if strings.EqualFold(strings.TrimSpace(configured), symbol) {
			return true
		}
	}
	return false
}

func (s *Service) claimAlertCandleRepair(symbol string, now time.Time) bool {
	s.alertCandleRepairMu.Lock()
	defer s.alertCandleRepairMu.Unlock()
	if last, ok := s.alertCandleRepairAt[symbol]; ok && now.Sub(last) < alertCandleRepairCooldown {
		return false
	}
	if s.alertCandleRepairAt == nil {
		s.alertCandleRepairAt = make(map[string]time.Time)
	}
	s.alertCandleRepairAt[symbol] = now
	return true
}

func (s *Service) repairAlertCandleWindow(ctx context.Context, symbol string, at time.Time, cfg alert.Config) ([]domain.Candle, bool) {
	historyMinutes := alertMarketHistoryMinutes(cfg)
	if historyMinutes > exchange.KlinePageLimit {
		historyMinutes = exchange.KlinePageLimit
	}
	until := at.UTC().Add(time.Minute)
	if at.IsZero() {
		until = time.Now().UTC().Add(time.Minute)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, alertCandleRepairTimeout)
	defer cancel()
	rows, _, err := fetchAlertKlines(fetchCtx, symbol, "1m", historyMinutes, until)
	if err != nil || len(rows) == 0 {
		if err != nil {
			s.log.Warn("alert candle repair fetch failed", "symbol", symbol, "error", err)
		}
		return nil, false
	}
	return marketCandlesToDomain(symbol, rows), true
}

// buildLiquidationMarketContext overlays the event onto a private candle
// window, preserving the caller's data for replay and chart consumers.
func buildLiquidationMarketContext(event domain.LiquidationEvent, cfg alert.Config, rows []domain.Candle) alert.MarketContext {
	return buildLiquidationMarketContextInternal(event, cfg, rows, 0, 0, false, false, true)
}

func buildLiquidationMarketContextWithDonchian(event domain.LiquidationEvent, cfg alert.Config, rows []domain.Candle, high, low float64, rangeReady, rangeComputed bool) alert.MarketContext {
	return buildLiquidationMarketContextInternal(event, cfg, rows, high, low, rangeReady, rangeComputed, true)
}

// buildLiveLiquidationMarketContext can overlay the current candle in place
// because callers pass a fresh slice returned by the store or candle repair.
// Unlike the replay builder, the live path owns this slice, so copying the full
// history window on each radar tick only adds memory traffic and garbage.
func buildLiveLiquidationMarketContext(event domain.LiquidationEvent, cfg alert.Config, rows []domain.Candle) alert.MarketContext {
	return buildLiquidationMarketContextInternal(event, cfg, rows, 0, 0, false, false, false)
}

func buildLiquidationMarketContextInternal(event domain.LiquidationEvent, cfg alert.Config, rows []domain.Candle, high, low float64, rangeReady, rangeComputed, copyRows bool) alert.MarketContext {
	period := cfg.VWAPPeriodMinutes
	if period <= 0 {
		period = 240
	}
	historyMinutes := alertMarketHistoryMinutes(cfg)

	price := event.Price
	at := event.EventTime.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	bucket := at.Truncate(time.Minute)
	// The replay range can contain candles after the event. Only candles up to
	// the event minute are visible to that event's decision.
	end := len(rows)
	for end > 0 && rows[end-1].Time.After(bucket) {
		end--
	}
	if end == 0 {
		return alert.MarketContext{Price: price}
	}
	if copyRows {
		rows = append([]domain.Candle(nil), rows[:end]...)
	} else {
		rows = rows[:end]
	}
	if price <= 0 {
		price = rows[len(rows)-1].Close
	}
	last := len(rows) - 1
	if rows[last].Time.Equal(bucket) {
		if price > 0 {
			rows[last].Close = price
			if rows[last].High < price {
				rows[last].High = price
			}
			if rows[last].Low <= 0 || rows[last].Low > price {
				rows[last].Low = price
			}
		}
	} else if rows[last].Time.Before(bucket) {
		rows = append(rows, domain.Candle{Exchange: "binance", Symbol: event.Symbol, Time: bucket, Open: price, High: price, Low: price, Close: price})
	}
	if len(rows) > historyMinutes {
		rows = rows[len(rows)-historyMinutes:]
	}
	if len(rows) < period {
		return alert.MarketContext{Price: price, Candles: rows}
	}
	current := rows[len(rows)-1]
	if !rangeComputed {
		high, low, rangeReady = alert.DonchianRange(rows, cfg.VWAPRangeMinutes)
	} else if rangeReady {
		// The event price can overlay the current candle or create a synthetic
		// current-minute candle when the local history has a gap. Keep the
		// rolling result exact for the common complete-window case.
		if price > high {
			high = price
		}
		if low <= 0 || price < low {
			low = price
		}
	} else {
		// Missing/invalid candles are rare, but the fallback preserves the
		// original fail-closed Donchian semantics when the rolling cache cannot
		// establish a complete window.
		high, low, rangeReady = alert.DonchianRange(rows, cfg.VWAPRangeMinutes)
	}
	vwap, sigma, z, vwapReady := alert.VWAPZScore(rows, period, price)
	return alert.MarketContext{Ready: true, Price: price, Candles: rows, VWAP: vwap, Sigma: sigma, ZScore: z, VWAPReady: vwapReady,
		CurrentCandle: current, DonchianHigh: high, DonchianLow: low, DonchianReady: rangeReady, DonchianComputed: true}
}

// buildReplayLiquidationMarketContext shares the immutable candle window among
// historical event contexts. The general builder copies and overlays each
// event's candle for live/chart semantics; retaining those copies for a large
// replay creates unnecessary allocation and garbage-collection pressure.
func buildReplayLiquidationMarketContext(event domain.LiquidationEvent, cfg alert.Config, rows []domain.Candle, high, low float64, rangeReady bool) alert.MarketContext {
	period := cfg.VWAPPeriodMinutes
	if period <= 0 {
		period = 240
	}
	if len(rows) == 0 {
		return alert.MarketContext{Price: event.Price}
	}
	bucket := event.EventTime.UTC().Truncate(time.Minute)
	end := len(rows)
	for end > 0 && rows[end-1].Time.After(bucket) {
		end--
	}
	if end == 0 {
		return alert.MarketContext{Price: event.Price}
	}
	rows = rows[:end]
	price := event.Price
	if price <= 0 {
		price = rows[len(rows)-1].Close
	}
	current := rows[len(rows)-1]
	lastClose := current.Close
	if current.Time.Equal(bucket) {
		lastClose = price
		current.Close = price
		if current.High < price {
			current.High = price
		}
		if current.Low <= 0 || current.Low > price {
			current.Low = price
		}
	} else if current.Time.Before(bucket) {
		lastClose = price
		current = domain.Candle{Exchange: "binance", Symbol: event.Symbol, Time: bucket, Open: price, High: price, Low: price, Close: price}
	}
	if len(rows) < period {
		return alert.MarketContext{Price: price, Candles: rows, CurrentCandle: current}
	}
	vwap, sigma, z, vwapReady := alert.VWAPZScoreWithLastClose(rows, period, price, lastClose)
	if rangeReady {
		if price > high {
			high = price
		}
		if low <= 0 || price < low {
			low = price
		}
	}
	return alert.MarketContext{Ready: true, Price: price, Candles: rows, VWAP: vwap, Sigma: sigma, ZScore: z, VWAPReady: vwapReady,
		CurrentCandle: current, DonchianHigh: high, DonchianLow: low, DonchianReady: rangeReady, DonchianComputed: true}
}

func alertMarketHistoryMinutes(cfg alert.Config) int {
	period := cfg.VWAPPeriodMinutes
	if period <= 0 {
		period = 240
	}
	rangeMinutes := cfg.VWAPRangeMinutes
	if rangeMinutes <= 0 {
		rangeMinutes = 24 * 60
	}
	if rangeMinutes < period {
		rangeMinutes = period
	}
	return rangeMinutes + 2
}
