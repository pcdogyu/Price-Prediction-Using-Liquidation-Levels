package app

import (
	"context"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestArchiveSnapshotsDoNotUseFutureTrades(t *testing.T) {
	day := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	var snapshots []domain.VolumeProfileSnapshot
	accumulator := newArchiveAccumulator("BTCUSDT", day, func(_ context.Context, snapshot domain.VolumeProfileSnapshot) error {
		snapshots = append(snapshots, snapshot)
		return nil
	})
	ctx := context.Background()
	if err := accumulator.Add(ctx, domain.AggregateTrade{ID: 1, Symbol: "BTCUSDT", Time: day.Add(time.Minute), Price: 100, Quantity: 1}); err != nil {
		t.Fatal(err)
	}
	if err := accumulator.Add(ctx, domain.AggregateTrade{ID: 2, Symbol: "BTCUSDT", Time: day.Add(5 * time.Minute), Price: 200, Quantity: 100}); err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || !snapshots[0].Time.Equal(day.Add(5*time.Minute)) || snapshots[0].VAH >= 150 {
		t.Fatalf("first snapshot contains future trade: %#v", snapshots)
	}
	if snapshots[0].POC == nil || *snapshots[0].POC != 100 {
		t.Fatal("archive POC must reflect only the trade before the cutoff")
	}
}

func TestArchiveAccumulatorRefreshesSessionAtBoundary(t *testing.T) {
	day := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	accumulator := newArchiveAccumulator("BTCUSDT", day, func(context.Context, domain.VolumeProfileSnapshot) error {
		return nil
	})
	ctx := context.Background()
	first := domain.AggregateTrade{ID: 1, Symbol: "BTCUSDT", Time: day.Add(13*time.Hour + 25*time.Minute), Price: 100, Quantity: 1}
	if err := accumulator.Add(ctx, first); err != nil {
		t.Fatal(err)
	}
	boundary := accumulator.session.End
	if err := accumulator.Add(ctx, domain.AggregateTrade{ID: 2, Symbol: "BTCUSDT", Time: boundary, Price: 101, Quantity: 1}); err != nil {
		t.Fatal(err)
	}
	if !accumulator.session.Start.Equal(boundary) || accumulator.session.ResetKind != "new_york_0930" {
		t.Fatalf("session was not refreshed at its boundary: %+v", accumulator.session)
	}
}

func TestNextVolumeArchiveNight(t *testing.T) {
	china := time.FixedZone("Beijing", 8*60*60)
	for _, tc := range []struct{ now, want time.Time }{
		{time.Date(2026, 11, 28, 21, 59, 0, 0, china), time.Date(2026, 11, 28, 22, 0, 0, 0, china)},
		{time.Date(2026, 11, 28, 22, 0, 0, 0, china), time.Date(2026, 11, 29, 22, 0, 0, 0, china)},
		{time.Date(2026, 11, 28, 23, 0, 0, 0, china), time.Date(2026, 11, 29, 22, 0, 0, 0, china)},
	} {
		if got := nextVolumeArchiveNight(tc.now.UTC()); !got.Equal(tc.want) {
			t.Fatalf("now=%s got=%s want=%s", tc.now, got, tc.want)
		}
	}
}

func TestVolumeArchiveWindowDefersLatestDayDuringPublicationGrace(t *testing.T) {
	for _, tc := range []struct {
		name              string
		now               time.Time
		wantBefore        time.Time
		wantDeferred      bool
		wantScheduledDays int
	}{
		{
			name:              "before grace expires",
			now:               time.Date(2026, 12, 4, 7, 49, 0, 0, time.UTC),
			wantBefore:        time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
			wantDeferred:      true,
			wantScheduledDays: 29,
		},
		{
			name:              "at grace boundary",
			now:               time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			wantBefore:        time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			wantDeferred:      false,
			wantScheduledDays: 30,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, before, deferred := volumeArchiveWindow(tc.now)
			if !before.Equal(tc.wantBefore) || deferred != tc.wantDeferred || int(before.Sub(start)/(24*time.Hour)) != tc.wantScheduledDays {
				t.Fatalf("window=(%s,%s,deferred=%t,days=%d), want before=%s deferred=%t days=%d", start, before, deferred, int(before.Sub(start)/(24*time.Hour)), tc.wantBefore, tc.wantDeferred, tc.wantScheduledDays)
			}
		})
	}
}
