package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedBinanceDisplayPrecisionsWarmsWithoutBlockingFirstRead(t *testing.T) {
	key := "test-display-precision-" + time.Now().Format("150405.000000000")
	defer binanceDisplayPrecisionCache.Delete(key)
	fetchStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFetch) }) }
	t.Cleanup(release)
	var calls atomic.Int32
	fetch := func(ctx context.Context) (map[string]symbolDisplayPrecision, error) {
		if calls.Add(1) == 1 {
			close(fetchStarted)
			select {
			case <-releaseFetch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			<-releaseFetch
		}
		return map[string]symbolDisplayPrecision{"BTCUSDT": {}}, nil
	}

	startedAt := time.Now()
	first := cachedBinanceDisplayPrecisions(context.Background(), key, startedAt, fetch)
	if len(first) != 0 {
		t.Fatalf("cold read should return without waiting for metadata, got %d symbols", len(first))
	}
	if elapsed := time.Since(startedAt); elapsed > 500*time.Millisecond {
		t.Fatalf("cold read blocked for %s", elapsed)
	}
	select {
	case <-fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("background metadata fetch did not start")
	}
	release()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		cached := cachedBinanceDisplayPrecisions(context.Background(), key, time.Now().UTC(), fetch)
		if _, ok := cached["BTCUSDT"]; ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background metadata fetch did not populate the cache")
}
