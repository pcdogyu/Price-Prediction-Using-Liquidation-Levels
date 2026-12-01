package server

import (
	"context"
	"errors"
	"sync"
	"time"
)

const binancePendingOrdersCacheTTL = 15 * time.Second
const binancePendingOrdersRefreshTimeout = 20 * time.Second

type binancePendingOrderCacheItem struct {
	fetchedAt time.Time
	retryAt   time.Time
	value     pendingOrdersResponse
	loading   chan struct{}
}

var binancePendingOrderCache = struct {
	sync.Mutex
	items map[string]binancePendingOrderCacheItem
}{items: make(map[string]binancePendingOrderCacheItem)}

// cachedBinancePendingOrders coalesces the two upstream order requests and
// per-order market metadata requests. Expired successful data is returned with
// an explicit stale marker while one background refresh runs. The cache key
// includes the credential fingerprint through binanceUserStreamID.
func cachedBinancePendingOrders(ctx context.Context, key string, now time.Time, force bool, fetch func(context.Context) (pendingOrdersResponse, error)) (pendingOrdersResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		binancePendingOrderCache.Lock()
		item := binancePendingOrderCache.items[key]
		if !force && !item.fetchedAt.IsZero() && now.Sub(item.fetchedAt) < binancePendingOrdersCacheTTL {
			value := clonePendingOrdersResponse(item.value)
			binancePendingOrderCache.Unlock()
			return value, nil
		}
		if !force && !item.fetchedAt.IsZero() {
			value := stalePendingOrdersResponse(item.value, item.loading != nil, !item.retryAt.IsZero())
			if item.loading == nil && !now.Before(item.retryAt) {
				loading := make(chan struct{})
				item.loading = loading
				binancePendingOrderCache.items[key] = item
				binancePendingOrderCache.Unlock()
				go func() {
					refreshCtx, cancel := context.WithTimeout(context.Background(), binancePendingOrdersRefreshTimeout)
					defer cancel()
					refreshed, err := fetch(refreshCtx)
					finishBinancePendingOrdersRefresh(key, loading, refreshed, err)
				}()
				return value, nil
			}
			binancePendingOrderCache.Unlock()
			return value, nil
		}
		if item.loading != nil {
			loading := item.loading
			binancePendingOrderCache.Unlock()
			select {
			case <-ctx.Done():
				return pendingOrdersResponse{}, ctx.Err()
			case <-loading:
				force = false
				now = time.Now().UTC()
				continue
			}
		}
		if !item.retryAt.IsZero() && now.Before(item.retryAt) {
			binancePendingOrderCache.Unlock()
			return pendingOrdersResponse{}, errors.New("Binance pending-order data is temporarily unavailable; retry shortly")
		}
		item.loading = make(chan struct{})
		loading := item.loading
		binancePendingOrderCache.items[key] = item
		binancePendingOrderCache.Unlock()

		value, err := fetch(ctx)
		return finishBinancePendingOrdersRefresh(key, loading, value, err)
	}
}

func finishBinancePendingOrdersRefresh(key string, loading chan struct{}, value pendingOrdersResponse, fetchErr error) (pendingOrdersResponse, error) {
	binancePendingOrderCache.Lock()
	item := binancePendingOrderCache.items[key]
	if fetchErr == nil {
		value.Stale = false
		value.Warning = ""
		item.fetchedAt = time.Now().UTC()
		item.value = clonePendingOrdersResponse(value)
		item.retryAt = time.Time{}
	} else if !item.fetchedAt.IsZero() {
		value = stalePendingOrdersResponse(item.value, false, true)
		fetchErr = nil
		item.retryAt = time.Now().UTC().Add(binancePendingOrdersCacheTTL)
	} else {
		item.retryAt = time.Now().UTC().Add(binancePendingOrdersCacheTTL)
	}
	if item.loading == loading {
		close(loading)
		item.loading = nil
	}
	binancePendingOrderCache.items[key] = item
	binancePendingOrderCache.Unlock()
	return clonePendingOrdersResponse(value), fetchErr
}

func stalePendingOrdersResponse(value pendingOrdersResponse, refreshing, retrying bool) pendingOrdersResponse {
	value = clonePendingOrdersResponse(value)
	value.Stale = true
	switch {
	case refreshing:
		value.Warning = "挂单同步中，暂时显示最近成功快照"
	case retrying:
		value.Warning = "最新挂单请求失败，显示最近成功快照"
	default:
		value.Warning = "挂单快照已过期，正在后台同步"
	}
	return value
}

func clonePendingOrdersResponse(value pendingOrdersResponse) pendingOrdersResponse {
	value.Orders = append([]pendingOrderView(nil), value.Orders...)
	value.AlgoOrders = append([]pendingOrderView(nil), value.AlgoOrders...)
	value.RefreshedAt = value.RefreshedAt.UTC()
	return value
}
