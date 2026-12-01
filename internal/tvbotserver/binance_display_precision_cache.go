package server

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	binanceDisplayPrecisionCacheTTL       = 6 * time.Hour
	binanceDisplayPrecisionRetryDelay     = time.Minute
	binanceDisplayPrecisionColdFetchLimit = 300 * time.Millisecond
	binanceDisplayPrecisionRefreshTimeout = 10 * time.Second
)

type binanceDisplayPrecisionCacheEntry struct {
	mu        sync.Mutex
	values    map[string]symbolDisplayPrecision
	fetchedAt time.Time
	retryAt   time.Time
	loading   chan struct{}
}

var binanceDisplayPrecisionCache sync.Map

func cachedBinanceDisplayPrecisions(
	ctx context.Context,
	key string,
	now time.Time,
	fetch func(context.Context) (map[string]symbolDisplayPrecision, error),
) map[string]symbolDisplayPrecision {
	if key == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loaded, _ := binanceDisplayPrecisionCache.LoadOrStore(key, &binanceDisplayPrecisionCacheEntry{})
	entry := loaded.(*binanceDisplayPrecisionCacheEntry)
	now = now.UTC()

	entry.mu.Lock()
	if !entry.fetchedAt.IsZero() {
		age := now.Sub(entry.fetchedAt)
		if age >= 0 && age < binanceDisplayPrecisionCacheTTL {
			values := cloneBinanceDisplayPrecisions(entry.values)
			entry.mu.Unlock()
			return values
		}
	}
	if len(entry.values) > 0 {
		values := cloneBinanceDisplayPrecisions(entry.values)
		if entry.loading == nil && !now.Before(entry.retryAt) {
			loading := make(chan struct{})
			entry.loading = loading
			go func() {
				refreshCtx, cancel := context.WithTimeout(context.Background(), binanceDisplayPrecisionRefreshTimeout)
				defer cancel()
				fetchAndStoreBinanceDisplayPrecisions(entry, loading, refreshCtx, fetch)
			}()
		}
		entry.mu.Unlock()
		return values
	}
	if now.Before(entry.retryAt) {
		entry.mu.Unlock()
		return nil
	}
	if entry.loading != nil {
		entry.mu.Unlock()
		return nil
	}
	loading := make(chan struct{})
	entry.loading = loading
	entry.mu.Unlock()

	fastCtx, cancel := context.WithTimeout(ctx, binanceDisplayPrecisionColdFetchLimit)
	values, err := fetchAndStoreBinanceDisplayPrecisions(entry, loading, fastCtx, fetch)
	cancel()
	if err == nil || ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
		return values
	}

	// Precision only affects presentation. If the public metadata endpoint is
	// slow, return positions with the UI fallback precision and warm the cache
	// outside the request instead of making the page wait for ExchangeInfo.
	entry.mu.Lock()
	if len(entry.values) == 0 && entry.loading == nil {
		entry.retryAt = time.Time{}
		backgroundLoading := make(chan struct{})
		entry.loading = backgroundLoading
		go func() {
			refreshCtx, cancel := context.WithTimeout(context.Background(), binanceDisplayPrecisionRefreshTimeout)
			defer cancel()
			fetchAndStoreBinanceDisplayPrecisions(entry, backgroundLoading, refreshCtx, fetch)
		}()
	}
	entry.mu.Unlock()
	return values
}

func fetchAndStoreBinanceDisplayPrecisions(
	entry *binanceDisplayPrecisionCacheEntry,
	loading chan struct{},
	ctx context.Context,
	fetch func(context.Context) (map[string]symbolDisplayPrecision, error),
) (map[string]symbolDisplayPrecision, error) {
	values, err := fetch(ctx)
	completedAt := time.Now().UTC()
	entry.mu.Lock()
	if err == nil && len(values) > 0 {
		entry.values = cloneBinanceDisplayPrecisions(values)
		entry.fetchedAt = completedAt
		entry.retryAt = time.Time{}
	} else {
		entry.retryAt = completedAt.Add(binanceDisplayPrecisionRetryDelay)
	}
	if entry.loading == loading {
		close(loading)
		entry.loading = nil
	}
	cached := cloneBinanceDisplayPrecisions(entry.values)
	entry.mu.Unlock()
	return cached, err
}

func cloneBinanceDisplayPrecisions(values map[string]symbolDisplayPrecision) map[string]symbolDisplayPrecision {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]symbolDisplayPrecision, len(values))
	for symbol, precision := range values {
		precision.PricePrecision = cloneIntPtr(precision.PricePrecision)
		precision.QuantityPrecision = cloneIntPtr(precision.QuantityPrecision)
		cloned[symbol] = precision
	}
	return cloned
}
