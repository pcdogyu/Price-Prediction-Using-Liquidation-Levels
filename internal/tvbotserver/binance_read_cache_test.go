package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedBinancePendingOrdersCoalescesConcurrentFetches(t *testing.T) {
	key := "test-pending-cache-" + time.Now().Format("150405.000000000")
	var calls atomic.Int32
	fetch := func(context.Context) (pendingOrdersResponse, error) {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return pendingOrdersResponse{OK: true, TotalCount: 1, RefreshedAt: time.Now().UTC(), Orders: []pendingOrderView{{OrderGroup: "normal"}}}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), false, fetch)
			if err != nil || value.TotalCount != 1 || len(value.Orders) != 1 {
				t.Errorf("cached response=%+v err=%v", value, err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("fetch call count=%d, want 1", got)
	}
	if _, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), false, fetch); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fresh cache fetch call count=%d, want 1", got)
	}
	if _, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), true, fetch); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("forced fetch call count=%d, want 2", got)
	}
}

func TestCachedBinancePendingOrdersReturnsStaleSnapshotWhileRefreshing(t *testing.T) {
	key := "test-pending-stale-" + time.Now().Format("150405.000000000")
	t.Cleanup(func() {
		binancePendingOrderCache.Lock()
		delete(binancePendingOrderCache.items, key)
		binancePendingOrderCache.Unlock()
	})

	var calls atomic.Int32
	fetchStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFetch) }) }
	t.Cleanup(release)
	fetch := func(context.Context) (pendingOrdersResponse, error) {
		if calls.Add(1) == 1 {
			return pendingOrdersResponse{OK: true, TotalCount: 2, Orders: []pendingOrderView{{OrderGroup: "normal"}}}, nil
		}
		close(fetchStarted)
		<-releaseFetch
		return pendingOrdersResponse{OK: true, TotalCount: 3, Orders: []pendingOrderView{{OrderGroup: "normal"}}}, nil
	}

	initial, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), false, fetch)
	if err != nil || initial.Stale || initial.TotalCount != 2 {
		t.Fatalf("initial response=%+v err=%v", initial, err)
	}
	binancePendingOrderCache.Lock()
	item := binancePendingOrderCache.items[key]
	item.fetchedAt = time.Now().UTC().Add(-2 * binancePendingOrdersCacheTTL)
	binancePendingOrderCache.items[key] = item
	binancePendingOrderCache.Unlock()

	stale, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), false, fetch)
	if err != nil || !stale.Stale || stale.TotalCount != 2 || stale.Warning == "" {
		t.Fatalf("stale response=%+v err=%v", stale, err)
	}
	select {
	case <-fetchStarted:
	case <-time.After(time.Second):
		t.Fatal("background refresh did not start")
	}
	release()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		fresh, err := cachedBinancePendingOrders(context.Background(), key, time.Now().UTC(), false, fetch)
		if err == nil && !fresh.Stale && fresh.TotalCount == 3 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("background refresh did not replace the stale snapshot")
}
