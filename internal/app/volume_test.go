package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/volumeprofile"
)

func TestVolumeBootstrapSymbolsUsesBoundedConfiguredSet(t *testing.T) {
	svc := &Service{cfg: config.Config{BootstrapSymbols: []string{" btcusdt ", "ETHUSDT", "BTCUSDT", "SOLUSDT", ""}}}
	got := svc.volumeBootstrapSymbols()
	want := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
	if len(got) != len(want) {
		t.Fatalf("volume bootstrap symbols=%v, want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("volume bootstrap symbols=%v, want=%v", got, want)
		}
	}
}

func TestVolumeBootstrapSymbolsFallsBackToBTCAndETH(t *testing.T) {
	svc := &Service{}
	got := svc.volumeBootstrapSymbols()
	want := []string{"BTCUSDT", "ETHUSDT"}
	if len(got) != len(want) {
		t.Fatalf("volume bootstrap fallback=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("volume bootstrap fallback=%v, want=%v", got, want)
		}
	}
}

func TestVolumeBackfillTimeoutDelayExponentialAndBounded(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: time.Minute},
		{attempt: 1, want: time.Minute},
		{attempt: 2, want: 2 * time.Minute},
		{attempt: 3, want: 2 * time.Minute},
		{attempt: 4, want: 2 * time.Minute},
		{attempt: 5, want: 2 * time.Minute},
		{attempt: 20, want: 2 * time.Minute},
	}
	for _, tt := range tests {
		if got := volumeBackfillTimeoutDelay(tt.attempt); got != tt.want {
			t.Errorf("volumeBackfillTimeoutDelay(%d) = %s, want %s", tt.attempt, got, tt.want)
		}
	}
}

func TestVolumeBackfillTaskTimeoutIsFiveMinutes(t *testing.T) {
	if volumeBackfillTaskTimeout != 5*time.Minute {
		t.Fatalf("volume backfill timeout=%s, want 5m", volumeBackfillTaskTimeout)
	}
}

func TestScheduleVolumeBackfillRetryWaitsBeforeEnqueue(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-backfill-delay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := &Service{
		store:               st,
		volumeContext:       ctx,
		volumePending:       make(map[string]struct{}),
		volumeBackfillQueue: make(chan string, 1),
	}
	const delay = 50 * time.Millisecond
	svc.scheduleVolumeBackfillRetry(ctx, "BNBUSDT", delay)

	select {
	case symbol := <-svc.volumeBackfillQueue:
		t.Fatalf("retry was enqueued before delay elapsed: %s", symbol)
	case <-time.After(delay / 2):
	}
	select {
	case symbol := <-svc.volumeBackfillQueue:
		if symbol != "BNBUSDT" {
			t.Fatalf("retry symbol=%q, want BNBUSDT", symbol)
		}
	case <-time.After(time.Second):
		t.Fatal("retry was not enqueued after delay")
	}
}

func TestScheduleVolumeBackfillRetryUsesPriorityQueue(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-backfill-priority.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := &Service{
		store:               st,
		volumeContext:       ctx,
		volumeBackfillQueue: make(chan string, 1),
		volumePriorityQueue: make(chan string, 1),
	}
	svc.scheduleVolumeBackfillRetry(ctx, "SOLUSDT", 10*time.Millisecond)

	select {
	case symbol := <-svc.volumePriorityQueue:
		if symbol != "SOLUSDT" {
			t.Fatalf("priority retry symbol=%q, want SOLUSDT", symbol)
		}
	case <-time.After(time.Second):
		t.Fatal("timed-out volume replay was not queued for priority retry")
	}
	if len(svc.volumeBackfillQueue) != 0 {
		t.Fatalf("priority retry also entered background queue: %d", len(svc.volumeBackfillQueue))
	}
}

func TestVolumeProfileSymbolsIncludesActiveAlertCandidates(t *testing.T) {
	svc := &Service{
		cfg:        config.Config{BootstrapSymbols: []string{"BTCUSDT", "SOLUSDT"}},
		candidates: []string{"ETHUSDT", "BTCUSDT", ""},
	}
	got := svc.volumeProfileSymbols()
	want := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
	if len(got) != len(want) {
		t.Fatalf("volume profile symbols=%v, want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("volume profile symbols=%v, want=%v", got, want)
		}
	}
}

func TestQuantGlassVolumeSnapshotSchedule(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "minute-volume.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := &Service{
		store: st, volumeContext: ctx,
		cfg:                 config.Config{BootstrapSymbols: []string{"BTCUSDT", "ETHUSDT"}},
		candidates:          []string{"ETHUSDT", "DOGEUSDT"},
		volumeBackfillQueue: make(chan string, 8), volumePriorityQueue: make(chan string, 8),
	}
	selected := []string{"ETHUSDT", "SOLUSDT"}
	var readErr error
	svc.SetQuantGlassVolumeSymbolsProvider(func(context.Context) ([]string, error) {
		return selected, readErr
	})
	// SOL is outside both bootstrap and the watch list. It must still receive
	// live trades and join the backfill queue before its first minute tick.
	configured := svc.refreshQuantGlassVolumeSymbols(ctx, nil)
	if !svc.volumeRequestedSymbol("SOLUSDT") || !slices.Contains(svc.collectorAggregateSymbols(), "SOLUSDT") || len(svc.volumePriorityQueue) != 2 {
		t.Fatal("missing QuantGlass registration or priority backfill")
	}
	start := time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)
	counts := map[string]int{}
	for i := 1; i <= 10; i++ {
		configured = svc.refreshQuantGlassVolumeSymbols(ctx, configured)
		for _, symbol := range svc.volumeSnapshotSymbols(start.Add(time.Duration(i)*time.Minute), configured) {
			counts[symbol]++
		}
	}
	if len(counts) != 4 || counts["BTCUSDT"] != 2 || counts["DOGEUSDT"] != 2 || counts["ETHUSDT"] != 10 || counts["SOLUSDT"] != 10 {
		t.Fatalf("unexpected snapshot counts: %v", counts)
	}
	if len(svc.volumePriorityQueue) != 2 {
		t.Fatalf("duplicate backfill registration: %d", len(svc.volumePriorityQueue))
	}
	selected, readErr = nil, errors.New("tenant temporarily unavailable")
	configured = svc.refreshQuantGlassVolumeSymbols(ctx, configured)
	if !slices.Equal(configured, []string{"ETHUSDT", "SOLUSDT"}) {
		t.Fatalf("lost configured pairs on read failure: %v", configured)
	}
	selected, readErr = []string{"BTCUSDT"}, nil
	configured = svc.refreshQuantGlassVolumeSymbols(ctx, configured)
	if got := svc.volumeSnapshotSymbols(start.Add(time.Minute), configured); !slices.Equal(got, selected) {
		t.Fatalf("changed pair did not take effect: %v", got)
	}
	selected = nil
	configured = svc.refreshQuantGlassVolumeSymbols(ctx, configured)
	if got := svc.volumeSnapshotSymbols(start.Add(time.Minute), configured); len(got) != 0 {
		t.Fatalf("ordinary pairs received a minute tick: %v", got)
	}
}

func TestCurrentVolumeSnapshotUsesLastSourceTradeAndSkipsStaleProfile(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-snapshot-asof.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, tc := range []struct {
		name string
		age  time.Duration
		want int
	}{
		{name: "fresh", age: 5 * time.Second, want: 1},
		{name: "stale", age: valueAreaProfileMaxAge + time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			symbol := "BTCUSDT"
			if tc.name == "stale" {
				symbol = "ETHUSDT"
			}
			tradeTime := now.Add(-tc.age)
			if tc.want > 0 && tradeTime.Before(session.Start) {
				tradeTime = session.Start
			}
			if err := st.ApplyAggregateTrades(ctx, symbol, session.Start, []domain.AggregateTrade{{
				ID: int64(tc.age.Seconds()), Symbol: symbol, Time: tradeTime, Price: 100, Quantity: 2, PriceText: "100",
			}}, true); err != nil {
				t.Fatal(err)
			}
			svc := &Service{
				store: st, cfg: config.Config{BootstrapSymbols: []string{symbol}},
				volumeRequested: map[string]struct{}{symbol: {}},
			}
			profile, profileErr := svc.VolumeProfile(ctx, symbol)
			if profileErr != nil {
				t.Fatal(profileErr)
			}
			if tc.want > 0 && (profile.State != "ok" || !volumeProfileFreshAt(profile, now)) {
				t.Fatalf("profile=%+v err=%v fresh=%v", profile, profileErr, volumeProfileFreshAt(profile, now))
			}
			svc.saveCurrentVolumeSnapshots(ctx, []string{symbol})
			rows, err := st.VolumeProfileSnapshots(ctx, symbol, session.Start, now.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != tc.want {
				t.Fatalf("snapshots=%d, want=%d: %+v", len(rows), tc.want, rows)
			}
			if tc.want > 0 && !rows[0].Time.Equal(tradeTime.Truncate(time.Millisecond)) {
				t.Fatalf("snapshot time=%s, want last source trade %s", rows[0].Time, tradeTime)
			}
			if tc.want > 0 && (rows[0].POC == nil || *rows[0].POC != 100 || rows[0].VAL != *profile.VAL || rows[0].VAH != *profile.VAH) {
				t.Fatalf("saved volume profile does not match measured levels: %+v", rows[0])
			}
		})
	}
}

func TestAggregateTradeGap(t *testing.T) {
	tests := []struct {
		name   string
		lastID int64
		ids    []int64
		want   bool
	}{
		{name: "contiguous", lastID: 9, ids: []int64{10, 11, 12}},
		{name: "duplicates", lastID: 10, ids: []int64{10, 11, 11, 12}},
		{name: "first gap", lastID: 9, ids: []int64{11, 12}, want: true},
		{name: "internal gap", lastID: 9, ids: []int64{10, 12}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := make([]domain.AggregateTrade, len(tt.ids))
			for i, id := range tt.ids {
				rows[i].ID = id
			}
			if got := aggregateTradeGap(rows, tt.lastID); got != tt.want {
				t.Fatalf("aggregateTradeGap() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFirstAggregateTradeUsesWideSubHourWindow(t *testing.T) {
	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })

	start := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	target := start.Add(2 * time.Hour)
	calls := 0
	fetchAggregateTrades = func(_ context.Context, symbol string, fromID int64, windowStart, windowEnd time.Time) ([]domain.AggregateTrade, error) {
		calls++
		if symbol != "BTCUSDT" || fromID != 0 {
			t.Fatalf("unexpected request symbol=%s fromID=%d", symbol, fromID)
		}
		if windowEnd.Sub(windowStart) != time.Hour-time.Millisecond {
			t.Fatalf("first search window=%s, want %s", windowEnd.Sub(windowStart), time.Hour-time.Millisecond)
		}
		return []domain.AggregateTrade{{ID: 123, Time: start.Add(30 * time.Minute)}}, nil
	}

	id, err := (&Service{}).firstAggregateTrade(context.Background(), "BTCUSDT", start, target)
	if err != nil {
		t.Fatal(err)
	}
	if id != 123 || calls != 1 {
		t.Fatalf("first trade id=%d calls=%d, want id=123 from one wide-window request", id, calls)
	}
}

func TestFirstAggregateTradeIncludesExactOneHourBoundary(t *testing.T) {
	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })

	start := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	target := start.Add(time.Hour)
	calls := 0
	fetchAggregateTrades = func(_ context.Context, _ string, fromID int64, windowStart, windowEnd time.Time) ([]domain.AggregateTrade, error) {
		calls++
		if fromID != 0 || windowEnd.Sub(windowStart) >= time.Hour {
			t.Fatalf("invalid boundary request fromID=%d range=%s", fromID, windowEnd.Sub(windowStart))
		}
		if calls == 1 {
			return nil, nil
		}
		if !windowStart.Equal(target) || !windowEnd.Equal(target) {
			t.Fatalf("second search window=%s..%s, want the exact target timestamp", windowStart, windowEnd)
		}
		return []domain.AggregateTrade{{ID: 456, Time: target}}, nil
	}

	id, err := (&Service{}).firstAggregateTrade(context.Background(), "BTCUSDT", start, target)
	if err != nil {
		t.Fatal(err)
	}
	if id != 456 || calls != 2 {
		t.Fatalf("first trade id=%d calls=%d, want id=456 after two windows", id, calls)
	}
}

func TestEnsureVolumeProfileDeduplicatesPendingRequest(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-ensure.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	svc := &Service{
		store:               st,
		volumeContext:       context.Background(),
		volumeRequested:     make(map[string]struct{}),
		volumeStreamSymbols: make(map[string]struct{}),
		volumePending:       make(map[string]struct{}),
		volumeBackfillError: make(map[string]string),
		volumeBackfillQueue: make(chan string, 4),
	}
	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", false); err != nil {
		t.Fatal(err)
	}
	if got := len(svc.volumeBackfillQueue); got != 1 {
		t.Fatalf("queued backfills=%d, want one", got)
	}
	if got := <-svc.volumeBackfillQueue; got != "SOLUSDT" {
		t.Fatalf("queued symbol=%s, want SOLUSDT", got)
	}
}

func TestEnsureVolumeProfileRetriesAfterBackoffAndForceBypassesIt(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-retry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	svc := &Service{
		store:                 st,
		volumeContext:         context.Background(),
		volumeRequested:       make(map[string]struct{}),
		volumeStreamSymbols:   make(map[string]struct{}),
		volumePending:         make(map[string]struct{}),
		volumeBackfillError:   map[string]string{"SOLUSDT": "temporary exchange error"},
		volumeBackfillRetryAt: map[string]time.Time{"SOLUSDT": time.Now().Add(time.Minute)},
		volumeBackfillQueue:   make(chan string, 4),
	}

	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", false); err != nil {
		t.Fatal(err)
	}
	if got := len(svc.volumeBackfillQueue); got != 0 {
		t.Fatalf("queued backfills during retry cooldown=%d, want 0", got)
	}

	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", true); err != nil {
		t.Fatal(err)
	}
	if got := len(svc.volumeBackfillQueue); got != 1 {
		t.Fatalf("forced retries=%d, want 1", got)
	}
	if got := <-svc.volumeBackfillQueue; got != "SOLUSDT" {
		t.Fatalf("queued symbol=%s, want SOLUSDT", got)
	}

	delete(svc.volumePending, "SOLUSDT")
	svc.volumeBackfillError["SOLUSDT"] = "temporary exchange error"
	svc.volumeBackfillRetryAt["SOLUSDT"] = time.Now().Add(-time.Second)
	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", false); err != nil {
		t.Fatal(err)
	}
	if got := len(svc.volumeBackfillQueue); got != 1 {
		t.Fatalf("automatic retries after cooldown=%d, want 1", got)
	}
}

func TestApplyLiveAggregateTradesQueuesBackfillWithoutBlocking(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-live-queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })
	called := false
	fetchAggregateTrades = func(context.Context, string, int64, time.Time, time.Time) ([]domain.AggregateTrade, error) {
		called = true
		return nil, errors.New("live path must not synchronously fetch history")
	}

	svc := &Service{
		store:               st,
		volumeContext:       context.Background(),
		volumeRequested:     map[string]struct{}{"SOLUSDT": {}},
		volumeStreamSymbols: make(map[string]struct{}),
		volumePending:       make(map[string]struct{}),
		volumeBackfillError: make(map[string]string),
		volumeBackfillQueue: make(chan string, 4),
	}
	trade := domain.AggregateTrade{ID: 100, Symbol: "SOLUSDT", Time: time.Now().UTC(), Price: 100, Quantity: 1}
	if err := svc.applyLiveAggregateTrades(context.Background(), []domain.AggregateTrade{trade}); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("live consumer fetched history synchronously")
	}
	if got := len(svc.volumeBackfillQueue); got != 1 {
		t.Fatalf("queued backfills=%d, want 1", got)
	}
	if got := <-svc.volumeBackfillQueue; got != "SOLUSDT" {
		t.Fatalf("queued symbol=%s, want SOLUSDT", got)
	}
}

func TestEnsureVolumeProfileForceQueuesCompletedSession(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-force.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVolumeProfileComplete(context.Background(), "SOLUSDT", session.Start, true); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store:               st,
		volumeContext:       context.Background(),
		volumeRequested:     make(map[string]struct{}),
		volumeStreamSymbols: make(map[string]struct{}),
		volumePending:       make(map[string]struct{}),
		volumeBackfillError: make(map[string]string),
		volumeBackfillQueue: make(chan string, 4),
	}

	if err := svc.EnsureVolumeProfile(context.Background(), "SOLUSDT", true); err != nil {
		t.Fatal(err)
	}
	if got := len(svc.volumeBackfillQueue); got != 1 {
		t.Fatalf("forced completed-session backfills=%d, want 1", got)
	}
	if got := <-svc.volumeBackfillQueue; got != "SOLUSDT" {
		t.Fatalf("queued symbol=%s, want SOLUSDT", got)
	}
}

func TestCurrentVolumeProfileQueuesRefreshForCompletedUnavailableSession(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-refresh-complete.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVolumeProfileComplete(context.Background(), "SOLUSDT", session.Start, true); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store:                 st,
		volumeContext:         context.Background(),
		volumeRequested:       map[string]struct{}{"SOLUSDT": {}},
		volumePending:         make(map[string]struct{}),
		volumeBackfillError:   make(map[string]string),
		volumeBackfillRetryAt: make(map[string]time.Time),
		volumeBackfillQueue:   make(chan string, 4),
	}
	profile, err := svc.currentVolumeProfile(context.Background(), "SOLUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if profile.State == "ok" || len(svc.volumeBackfillQueue) != 1 {
		t.Fatalf("unavailable completed profile should queue one refresh: profile=%+v queued=%d", profile, len(svc.volumeBackfillQueue))
	}
	if symbol := <-svc.volumeBackfillQueue; symbol != "SOLUSDT" {
		t.Fatalf("queued symbol=%q, want SOLUSDT", symbol)
	}

	// Simulate the worker finishing. Repeated stale reads should honor the
	// cooldown rather than immediately replaying the same session again.
	delete(svc.volumePending, "SOLUSDT")
	if err := svc.enqueueVolumeProfileBackfill(context.Background(), "SOLUSDT", true, false); err != nil {
		t.Fatal(err)
	}
	if len(svc.volumeBackfillQueue) != 0 {
		t.Fatalf("refresh queued during cooldown: %d", len(svc.volumeBackfillQueue))
	}
	svc.volumeBackfillRetryAt["SOLUSDT"] = time.Now().Add(-time.Second)
	if err := svc.enqueueVolumeProfileBackfill(context.Background(), "SOLUSDT", true, false); err != nil {
		t.Fatal(err)
	}
	if len(svc.volumeBackfillQueue) != 1 {
		t.Fatalf("refresh after cooldown queued=%d, want one", len(svc.volumeBackfillQueue))
	}
}

func TestIncompleteVolumeBackfillIsRequeuedAfterPendingClears(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-incomplete-requeue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVolumeProfileComplete(context.Background(), "SOLUSDT", session.Start, false); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store:               st,
		volumeContext:       context.Background(),
		volumeRequested:     make(map[string]struct{}),
		volumeStreamSymbols: make(map[string]struct{}),
		volumePending:       make(map[string]struct{}),
		volumeBackfillError: make(map[string]string),
		volumeBackfillQueue: make(chan string, 1),
	}
	svc.requeueIncompleteVolumeProfile(context.Background(), "SOLUSDT")
	if len(svc.volumeBackfillQueue) != 1 {
		t.Fatalf("queued incomplete backfill=%d, want one", len(svc.volumeBackfillQueue))
	}
	if symbol := <-svc.volumeBackfillQueue; symbol != "SOLUSDT" {
		t.Fatalf("queued symbol=%q, want SOLUSDT", symbol)
	}
}

func TestVolumeBackfillWorkersRunDistinctSymbolsAndYieldSharedGate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-worker-pool.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	tradeTime := time.Now().UTC().Add(-time.Second)
	for _, symbol := range []string{"BNBUSDT", "SOLUSDT"} {
		if err := st.ApplyAggregateTrades(ctx, symbol, session.Start, []domain.AggregateTrade{{
			ID: 100, Symbol: symbol, Time: tradeTime, Price: 100, Quantity: 1, PriceText: "100",
		}}, false); err != nil {
			t.Fatal(err)
		}
	}

	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })
	var mu sync.Mutex
	active, maximum := 0, 0
	perSymbolActive := make(map[string]int)
	perSymbolMax := make(map[string]int)
	started := make(chan string, 4)
	releaseFetch := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseFetch) })
	fetchAggregateTrades = func(callCtx context.Context, symbol string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		mu.Lock()
		active++
		perSymbolActive[symbol]++
		if active > maximum {
			maximum = active
		}
		if perSymbolActive[symbol] > perSymbolMax[symbol] {
			perSymbolMax[symbol] = perSymbolActive[symbol]
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			active--
			perSymbolActive[symbol]--
			mu.Unlock()
		}()
		started <- symbol
		select {
		case <-callCtx.Done():
			return nil, callCtx.Err()
		case <-releaseFetch:
			return []domain.AggregateTrade{{
				ID: fromID, Symbol: symbol, Time: tradeTime, Price: 101, Quantity: 1, PriceText: "101",
			}}, nil
		}
	}

	workerCtx, cancel := context.WithCancel(ctx)
	svc := &Service{
		cfg:                   config.Config{VolumeBackfillWorkers: 2},
		store:                 st,
		log:                   slog.New(slog.NewTextHandler(io.Discard, nil)),
		backfillGate:          make(chan struct{}, 1),
		volumeLiveReady:       make(chan struct{}),
		volumeContext:         workerCtx,
		volumeStreamSymbols:   map[string]struct{}{"BNBUSDT": {}, "SOLUSDT": {}},
		volumePending:         map[string]struct{}{"BNBUSDT": {}, "SOLUSDT": {}},
		volumePriorityPending: map[string]struct{}{"BNBUSDT": {}, "SOLUSDT": {}},
		volumeBackfillError:   make(map[string]string),
		volumeBackfillRetryAt: make(map[string]time.Time),
		volumeBackfillQueue:   make(chan string, 4),
		volumePriorityQueue:   make(chan string, 4),
	}
	close(svc.volumeLiveReady)
	svc.volumePriorityQueue <- "BNBUSDT"
	svc.volumePriorityQueue <- "BNBUSDT" // a duplicate queue entry must not run concurrently
	svc.volumePriorityQueue <- "SOLUSDT"
	var workers sync.WaitGroup
	for i := 0; i < svc.volumeBackfillWorkerCount(); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			svc.volumeBackfillLoop(workerCtx)
		}()
	}

	seen := make(map[string]bool)
	for range 2 {
		select {
		case symbol := <-started:
			seen[symbol] = true
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("two distinct symbols did not reach Binance concurrently")
		}
	}
	if !seen["BNBUSDT"] || !seen["SOLUSDT"] {
		cancel()
		t.Fatalf("concurrent requests were for the wrong symbols: %v", seen)
	}
	gateCtx, gateCancel := context.WithTimeout(workerCtx, 200*time.Millisecond)
	releaseGate, ok := svc.beginBackfill(gateCtx)
	gateCancel()
	if !ok {
		cancel()
		t.Fatal("network waits held the shared backfill gate")
	}
	releaseGate()
	releaseOnce.Do(func() { close(releaseFetch) })

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_, _, bnbComplete, bnbErr := st.VolumeProfileCursor(ctx, "BNBUSDT", session.Start)
		_, _, solComplete, solErr := st.VolumeProfileCursor(ctx, "SOLUSDT", session.Start)
		if bnbErr != nil || solErr != nil {
			cancel()
			t.Fatalf("cursor read errors: BNB=%v SOL=%v", bnbErr, solErr)
		}
		if bnbComplete && solComplete {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, _, bnbComplete, _ := st.VolumeProfileCursor(ctx, "BNBUSDT", session.Start)
	_, _, solComplete, _ := st.VolumeProfileCursor(ctx, "SOLUSDT", session.Start)
	cancel()
	workers.Wait()
	if !bnbComplete || !solComplete {
		t.Fatalf("profiles did not complete: BNB=%v SOL=%v", bnbComplete, solComplete)
	}
	mu.Lock()
	defer mu.Unlock()
	if maximum != 2 {
		t.Fatalf("maximum concurrent requests=%d, want 2", maximum)
	}
	if perSymbolMax["BNBUSDT"] != 1 {
		t.Fatalf("BNB concurrent requests=%d, want 1", perSymbolMax["BNBUSDT"])
	}
}

func TestTimedOutVolumeSessionResumesFromDurablePageCursor(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-cursor-resume.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	tradeTime := time.Now().UTC().Add(-time.Second)
	if err := st.ApplyAggregateTrades(ctx, "BNBUSDT", session.Start, []domain.AggregateTrade{{
		ID: 100, Symbol: "BNBUSDT", Time: tradeTime, Price: 100, Quantity: 1, PriceText: "100",
	}}, false); err != nil {
		t.Fatal(err)
	}
	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })
	secondPage := make(chan struct{})
	var secondOnce sync.Once
	fetchAggregateTrades = func(callCtx context.Context, symbol string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		if fromID == 101 {
			rows := make([]domain.AggregateTrade, 1000)
			for i := range rows {
				rows[i] = domain.AggregateTrade{ID: fromID + int64(i), Symbol: symbol, Time: tradeTime, Price: 100, Quantity: 1, PriceText: "100"}
			}
			return rows, nil
		}
		secondOnce.Do(func() { close(secondPage) })
		<-callCtx.Done()
		return nil, callCtx.Err()
	}

	workCtx, cancel := context.WithCancel(ctx)
	svc := &Service{store: st, backfillGate: make(chan struct{}, 1), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	result := make(chan error, 1)
	go func() { result <- svc.syncVolumeSession(workCtx, "BNBUSDT", time.Now().UTC()) }()
	select {
	case <-secondPage:
		cancel()
	case <-time.After(4 * time.Second):
		cancel()
		t.Fatal("replay did not advance to its second page")
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("timed out session error=%v, want context cancellation", err)
	}
	lastID, _, complete, err := st.VolumeProfileCursor(ctx, "BNBUSDT", session.Start)
	if err != nil || lastID != 1100 || complete {
		t.Fatalf("partial cursor id=%d complete=%v err=%v, want id=1100 incomplete", lastID, complete, err)
	}

	fetchAggregateTrades = func(_ context.Context, symbol string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		return []domain.AggregateTrade{{ID: fromID, Symbol: symbol, Time: tradeTime, Price: 101, Quantity: 1, PriceText: "101"}}, nil
	}
	if err := svc.syncVolumeSession(ctx, "BNBUSDT", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	lastID, _, complete, err = st.VolumeProfileCursor(ctx, "BNBUSDT", session.Start)
	if err != nil || lastID != 1101 || !complete {
		t.Fatalf("resumed cursor id=%d complete=%v err=%v, want id=1101 complete", lastID, complete, err)
	}
	levels, _, _, _, err := st.VolumeProfileLevels(ctx, "BNBUSDT", session.Start)
	if err != nil {
		t.Fatal(err)
	}
	var total float64
	for _, level := range levels {
		total += level.VolumeUSD
	}
	if total != 100201 {
		t.Fatalf("replayed volume=%v, want 100201 without duplicate page writes", total)
	}
}

func TestVolumeReplayYieldsWithSavedCursorAndFollowsLiveTrades(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-replay-slice.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const symbol = "BTCUSDT"
	target := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	session, err := volumeprofile.SessionAt(target)
	if err != nil {
		t.Fatal(err)
	}
	trade := func(id int64, at time.Time) domain.AggregateTrade {
		return domain.AggregateTrade{ID: id, Symbol: symbol, Time: at, Price: 100, Quantity: 1, PriceText: "100"}
	}
	if err := st.ApplyAggregateTrades(ctx, symbol, session.Start, []domain.AggregateTrade{trade(1, target)}, false); err != nil {
		t.Fatal(err)
	}
	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })
	fetchAggregateTrades = func(_ context.Context, _ string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		rows := make([]domain.AggregateTrade, 1000)
		for i := range rows {
			rows[i] = trade(fromID+int64(i), target.Add(time.Second))
		}
		return rows, nil
	}
	svc := &Service{store: st, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := svc.syncVolumeSessionExclusive(ctx, symbol, target); !errors.Is(err, errVolumeReplayYield) {
		t.Fatalf("replay error=%v, want yield", err)
	}
	wantID := int64(1 + volumeReplayPagesPerTurn*1000)
	if id, _, complete, err := st.VolumeProfileCursor(ctx, symbol, session.Start); id != wantID || complete || err != nil {
		t.Fatalf("yielded cursor=%d complete=%v err=%v", id, complete, err)
	}
	fetchAggregateTrades = func(_ context.Context, _ string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		if fromID != wantID+1 {
			t.Fatalf("resumed from %d, want %d", fromID, wantID+1)
		}
		return []domain.AggregateTrade{trade(fromID, target.Add(2*time.Second))}, nil
	}
	if err := svc.syncVolumeSessionExclusive(ctx, symbol, target); err != nil {
		t.Fatal(err)
	}
	if id, _, complete, err := st.VolumeProfileCursor(ctx, symbol, session.Start); id != wantID+1 || !complete || err != nil {
		t.Fatalf("completed cursor=%d complete=%v err=%v", id, complete, err)
	}
}

func TestNightlyRankedBackfillQueuesIncompleteVolumeProfiles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "nightly-volume-queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	session, err := volumeprofile.SessionAt(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetVolumeProfileComplete(ctx, "BNBUSDT", session.Start, false); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		store:                 st,
		volumeContext:         ctx,
		volumeBackfillQueue:   make(chan string, 2),
		volumePriorityQueue:   make(chan string, 2),
		volumeRequested:       make(map[string]struct{}),
		volumePending:         make(map[string]struct{}),
		volumePriorityPending: make(map[string]struct{}),
		volumeBackfillError:   make(map[string]string),
		volumeBackfillRetryAt: make(map[string]time.Time),
		candidateSnapshot: domain.BackgroundSymbolSnapshot{
			VolumeBackfillSymbols: []string{"BNBUSDT"},
		},
	}
	svc.enqueueNightlyVolumeBackfills()
	select {
	case symbol := <-svc.volumeBackfillQueue:
		if symbol != "BNBUSDT" {
			t.Fatalf("nightly queued symbol=%q, want BNBUSDT", symbol)
		}
	case <-time.After(time.Second):
		t.Fatal("nightly pass did not queue the incomplete BNB profile")
	}
}

func TestOnDemandVolumeBackfillGeneratesProfile(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-on-demand.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	originalFetch := fetchAggregateTrades
	t.Cleanup(func() { fetchAggregateTrades = originalFetch })
	tradeTime := time.Now().UTC().Add(-2 * time.Second)
	fetchAggregateTrades = func(_ context.Context, symbol string, fromID int64, _, _ time.Time) ([]domain.AggregateTrade, error) {
		if fromID == 0 {
			return []domain.AggregateTrade{{ID: 100, Symbol: symbol, Time: tradeTime, Price: 100, Quantity: 2, PriceText: "100"}}, nil
		}
		return []domain.AggregateTrade{
			{ID: 100, Symbol: symbol, Time: tradeTime, Price: 100, Quantity: 2, PriceText: "100"},
			{ID: 101, Symbol: symbol, Time: tradeTime.Add(time.Second), Price: 101, Quantity: 3, PriceText: "101"},
		}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := &Service{
		store:               st,
		log:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
		backfillGate:        make(chan struct{}, 1),
		volumeContext:       ctx,
		volumeRequested:     make(map[string]struct{}),
		volumeStreamSymbols: make(map[string]struct{}),
		volumePending:       make(map[string]struct{}),
		volumeBackfillError: make(map[string]string),
		volumeBackfillQueue: make(chan string, 4),
		volumeLiveReady:     make(chan struct{}),
	}
	close(svc.volumeLiveReady)
	go svc.volumeBackfillLoop(ctx)

	if err := svc.EnsureVolumeProfile(ctx, "SOLUSDT", false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		profile, profileErr := svc.VolumeProfile(ctx, "SOLUSDT")
		if profileErr != nil {
			t.Fatal(profileErr)
		}
		if profile.State == "ok" {
			if len(profile.Bins) != 24 || profile.VAL == nil || profile.VAH == nil || profile.TotalVolumeUSD <= 0 {
				t.Fatalf("profile=%+v", profile)
			}
			svc.volumeMu.Lock()
			_, found := svc.volumeStreamSymbols["SOLUSDT"]
			svc.volumeMu.Unlock()
			if !found {
				t.Fatal("on-demand symbol was not added to the volume stream")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("on-demand volume profile did not complete")
}

func TestUnmonitoredLiquidationDoesNotQueueVolumeReplay(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "unmonitored.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := &Service{store: st, candidates: []string{"BTCUSDT"}, volumeContext: context.Background(), volumeBackfillQueue: make(chan string, 2)}
	profile, err := svc.currentVolumeProfile(context.Background(), "BNBUSDT")
	if err != nil || profile.State != "unavailable" || len(svc.volumeBackfillQueue) != 0 || svc.volumeRequestedSymbol("BNBUSDT") {
		t.Fatalf("profile=%+v err=%v queued=%d", profile, err, len(svc.volumeBackfillQueue))
	}
}

func TestFullVolumeQueueDoesNotDropOtherLiveSymbols(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "full-queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	session, err := volumeprofile.SessionAt(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyAggregateTrades(ctx, "ZZZUSDT", session.Start, []domain.AggregateTrade{{ID: 1, Symbol: "ZZZUSDT", Time: now.Add(-time.Second), Price: 100, Quantity: 1, PriceText: "100"}}, true); err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: st, volumeContext: ctx, volumeRequested: map[string]struct{}{"AAAUSDT": {}, "ZZZUSDT": {}}, volumeBackfillQueue: make(chan string, 1)}
	svc.volumeBackfillQueue <- "OTHERUSDT"
	err = svc.applyLiveAggregateTrades(ctx, []domain.AggregateTrade{{ID: 1, Symbol: "AAAUSDT", Time: now, Price: 1, Quantity: 1}, {ID: 2, Symbol: "ZZZUSDT", Time: now, Price: 101, Quantity: 1, PriceText: "101"}})
	if err != nil {
		t.Fatal(err)
	}
	id, _, complete, err := st.VolumeProfileCursor(ctx, "ZZZUSDT", session.Start)
	if err != nil || id != 2 || !complete {
		t.Fatalf("cursor=%d complete=%v err=%v", id, complete, err)
	}
}

func TestVolumeReplayHandoffUsesBufferedLiveTrades(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "volume-handoff.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const symbol = "BTCUSDT"
	at := time.Now().UTC()
	session, err := volumeprofile.SessionAt(at)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: st, volumeRequested: map[string]struct{}{symbol: {}}, volumePending: map[string]struct{}{symbol: {}}}
	trade := func(id int64) domain.AggregateTrade {
		return domain.AggregateTrade{ID: id, Symbol: symbol, Time: at, Price: 100, Quantity: 1, PriceText: "100"}
	}
	if err := st.ApplyAggregateTrades(ctx, symbol, session.Start, []domain.AggregateTrade{trade(1)}, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.applyLiveAggregateTrades(ctx, []domain.AggregateTrade{trade(2), trade(3)}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyAggregateTrades(ctx, symbol, session.Start, []domain.AggregateTrade{trade(2)}, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.applyLiveAggregateTrades(ctx, []domain.AggregateTrade{trade(4)}); err != nil {
		t.Fatal(err)
	}
	levels, id, _, complete, err := st.VolumeProfileLevels(ctx, symbol, session.Start)
	if err != nil || id != 4 || !complete || len(levels) != 1 || levels[0].VolumeUSD != 400 {
		t.Fatalf("handoff cursor=%d complete=%v levels=%v err=%v", id, complete, levels, err)
	}
}

func TestFullVolumeQueueCanRetryAfterCapacityReturns(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "queue-retry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := &Service{store: st, volumeContext: ctx, volumeBackfillQueue: make(chan string, 1)}
	svc.volumeBackfillQueue <- "OTHERUSDT"
	if err := svc.enqueueVolumeProfileBackfill(ctx, "BNBUSDT", false, false); !errors.Is(err, errVolumeBackfillQueueFull) {
		t.Fatalf("full queue error=%v, want queue full", err)
	}
	<-svc.volumeBackfillQueue
	if err := svc.enqueueVolumeProfileBackfill(ctx, "BNBUSDT", false, false); err != nil {
		t.Fatalf("retry after queue capacity returned failed: %v", err)
	}
	if symbol := <-svc.volumeBackfillQueue; symbol != "BNBUSDT" {
		t.Fatalf("queued symbol=%q, want BNBUSDT", symbol)
	}
}

func TestPageRequestPromotesQueuedVolumeReplay(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "priority.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := &Service{store: st, volumeContext: context.Background(), volumeBackfillQueue: make(chan string, 2), volumePriorityQueue: make(chan string, 2)}
	if err := svc.enqueueVolumeProfileBackfill(context.Background(), "BNBUSDT", false, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureVolumeProfile(context.Background(), "BNBUSDT", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureVolumeProfile(context.Background(), "BNBUSDT", false); err != nil {
		t.Fatal(err)
	}
	if len(svc.volumePriorityQueue) != 1 || <-svc.volumePriorityQueue != "BNBUSDT" {
		t.Fatal("page request did not promote exactly once")
	}
}

func TestPageRequestRefreshesStaleCompletedCursor(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "stale-page.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	session, err := volumeprofile.SessionAt(now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyAggregateTrades(ctx, "BNBUSDT", session.Start, []domain.AggregateTrade{{ID: 1, Symbol: "BNBUSDT", Time: now.Add(-valueAreaProfileMaxAge - time.Minute), Price: 100, Quantity: 1, PriceText: "100"}}, true); err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: st, volumeContext: ctx, volumeBackfillQueue: make(chan string, 2), volumePriorityQueue: make(chan string, 2)}
	if err := svc.EnsureVolumeProfile(ctx, "BNBUSDT", false); err != nil {
		t.Fatal(err)
	}
	if len(svc.volumePriorityQueue) != 1 || <-svc.volumePriorityQueue != "BNBUSDT" {
		t.Fatal("stale completed profile was not queued for repair")
	}
}
