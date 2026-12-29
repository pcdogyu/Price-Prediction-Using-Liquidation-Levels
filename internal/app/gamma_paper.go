package app

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"sync/atomic"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

const (
	paperFeeBPS      = 5.
	paperSlippageBPS = 2.
	paperWindow      = domain.OptionGammaMaxHours * time.Hour
)

type gammaPaperCache struct {
	atomic.Pointer[domain.GammaPaperReport]
}

// One book per pair AND source. No connection to the live trading engine.
type paperBook struct {
	symbol, source string
	last           domain.GammaObservation
	lastSign       int
	lastNonzero    time.Time
	times          []int64
	events         []paperEvent
}

type paperEvent struct {
	at           time.Time
	prior        time.Time
	fill         *domain.GammaPaperOrder // nil marks a break in coverage
	missingPrice bool
}

func (b *paperBook) continuous(p domain.GammaObservation) bool {
	if b.last.Time.IsZero() {
		return false
	}
	delta := p.Time.Sub(b.last.Time)
	if b.source == domain.BinanceGEXSource {
		return delta <= domain.GammaFlipSnapshotMaxAge
	}
	if b.last.CombinedBTC != p.CombinedBTC {
		return false
	}
	// Old archives have measured half-hour slots. A gap between minute
	// samples isn't a valid half-hour observation.
	legacy := b.last.Estimated && p.Estimated && delta == 30*time.Minute && p.Time.Equal(p.Time.Truncate(30*time.Minute))
	return delta <= 2*time.Minute || legacy
}

type paperFill func(context.Context, domain.GammaPaperOrder) (domain.GammaPaperOrder, error)

// Return false for a pending fill. The next pass retries the original slot,
// never substituting an earlier or later candle.
func (b *paperBook) accept(ctx context.Context, p domain.GammaObservation, now time.Time, fill paperFill) (bool, error) {
	if !p.Time.After(b.last.Time) {
		return true, nil
	}
	if p.Available.After(now) {
		return false, nil
	}
	if !b.continuous(p) {
		if !b.last.Time.IsZero() {
			b.events = append(b.events, paperEvent{at: p.Time})
		}
		b.lastSign = 0
	}
	sign := 0
	if p.Value > 0 {
		sign = 1
	} else if p.Value < 0 {
		sign = -1
	}
	if sign != 0 && b.lastSign*sign < 0 {
		side := "long"
		if sign < 0 {
			side = "short"
		}
		at := p.Available.UTC().Truncate(time.Minute).Add(time.Minute)
		if at.After(now) {
			return false, nil
		}
		order, err := fill(ctx, domain.GammaPaperOrder{Symbol: b.symbol, Source: b.source, Signal: p.Time, Available: p.Available, Estimated: p.Estimated, Gamma: p.Value, Side: side, Filled: at})
		ev := paperEvent{at: p.Time, prior: b.lastNonzero}
		if errors.Is(err, sql.ErrNoRows) {
			if now.Sub(at) < 2*time.Minute {
				return false, nil
			}
			ev.missingPrice = true
		} else if err != nil {
			return false, err
		} else {
			ev.fill = &order
		}
		b.events = append(b.events, ev)
	}
	// A genuine zero is neutral. Retain the last strict sign until the
	// next non-zero measurement; zero touches never submit an order.
	if sign != 0 {
		b.lastSign = sign
		b.lastNonzero = p.Time
	}
	b.last = p
	b.times = append(b.times, p.Time.UnixMilli())
	return true, nil
}

func (b *paperBook) update(ctx context.Context, st *store.Store, from, now time.Time) error {
	b.times = b.times[sort.Search(len(b.times), func(i int) bool { return b.times[i] >= from.UnixMilli() }):]
	b.events = b.events[sort.Search(len(b.events), func(i int) bool { return !b.events[i].at.Before(from) }):]
	if !b.last.Time.IsZero() && b.last.Time.Before(from) {
		b.last = domain.GammaObservation{}
		b.lastSign = 0
	}
	if !b.last.Time.IsZero() {
		from = b.last.Time.Add(time.Millisecond)
	}
	for from.Before(now) {
		end := from.Add(48 * time.Hour)
		if end.After(now) {
			end = now
		}
		points, err := st.GammaObservations(ctx, b.symbol, b.source, from, end)
		if err != nil {
			return err
		}
		for _, p := range points {
			if ok, err := b.accept(ctx, p, now, st.GammaPaperFill); err != nil || !ok {
				return err
			}
		}
		from = end
	}
	return nil
}

func (b *paperBook) result(from time.Time) domain.GammaPaperResult {
	r := domain.GammaPaperResult{Symbol: b.symbol, Source: b.source, Samples: len(b.times), Trades: []domain.GammaPaperTrade{}}
	if len(b.times) > 0 {
		r.First = time.UnixMilli(b.times[0]).UTC()
		r.Last = b.last.Time
	}
	equity, peak, dd := 1., 1., 0.
	for _, e := range b.events {
		if e.fill == nil {
			if e.missingPrice {
				r.MissingPrice++
			}
			if r.Open != nil {
				r.Interrupted++
				r.Open = nil
			}
			continue
		}
		if e.prior.Before(from) {
			continue
		}
		o := e.fill
		r.Orders++
		if r.Open != nil {
			ratio := o.Price / r.Open.Price
			gross := ratio - 1
			if r.Open.Side == "short" {
				gross = -gross
			}
			net := gross - (1+ratio)*(paperFeeBPS+paperSlippageBPS)/10000
			r.Closed++
			if net > 0 {
				r.Wins++
			}
			equity *= max(0., 1+net)
			peak = max(peak, equity)
			dd = max(dd, 1-equity/peak)
			r.Trades = append(r.Trades, domain.GammaPaperTrade{Entry: *r.Open, ExitTime: o.Filled, ExitPrice: o.Price, NetPct: net * 100})
		}
		r.Open = o
	}
	if r.Closed > 0 {
		win, pnl, draw := float64(r.Wins)*100/float64(r.Closed), (equity-1)*100, dd*100
		r.WinPct, r.NetPct, r.DrawdownPct = &win, &pnl, &draw
	}
	return r
}

// Reconstruct once on startup, then consume only new samples. Published
// reports are immutable so HTTP requests never wait on historical scans.
func (s *Service) gammaPaperLoop(ctx context.Context) {
	var books []*paperBook
	for _, source := range []string{domain.DeribitGammaSource, domain.BinanceGEXSource} {
		for _, symbol := range s.gammaSymbols() {
			books = append(books, &paperBook{source: source, symbol: symbol})
		}
	}
	for ctx.Err() == nil {
		now := time.Now().UTC()
		report := &domain.GammaPaperReport{From: now.Add(-paperWindow), To: now, FeeBPS: paperFeeBPS, SlippageBPS: paperSlippageBPS}
		for _, book := range books {
			if err := book.update(ctx, s.store, report.From, now); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.health.Fail("gamma_paper", err)
				s.log.Warn("gamma paper replay failed", "symbol", book.symbol, "source", book.source, "error", err)
				break
			}
			report.Results = append(report.Results, book.result(report.From))
		}
		if len(report.Results) == len(books) {
			s.gammaPaper.Store(report)
			s.health.Touch("gamma_paper", 1)
		}
		next := time.Now().UTC().Truncate(time.Minute).Add(time.Minute + 5*time.Second)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Service) GammaPaperReport() *domain.GammaPaperReport { return s.gammaPaper.Load() }
