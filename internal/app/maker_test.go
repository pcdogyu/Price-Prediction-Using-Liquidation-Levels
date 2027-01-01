package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestMakerFlipDirection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "maker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Keep the cutoff after collection and away from settlement.
	at := time.Now().UTC().Truncate(24 * time.Hour).Add(33 * time.Hour)
	flip := 100.
	for i, tc := range []struct {
		name, state string
		above       int
		wantFlip    bool
	}{
		{"positive above", "ok", 1, true},
		{"negative above", "ok", -1, true},
		{"legacy snapshot", "ok", 0, true},
		{"incomplete coverage", "partial", 1, false},
	} {
		view := domain.GammaView{Symbol: "BTCUSDT", State: "ok", Time: at.Add(time.Duration(i) * time.Minute),
			SpotPrice: flip, GammaFlip: &flip, FlipState: tc.state, FlipAboveSign: tc.above}
		if err := st.SaveGamma(ctx, view); err != nil {
			t.Fatal(err)
		}
		cutoff := view.Time.Add(time.Minute)
		g, err := st.GammaSnapshotBefore(ctx, view.Symbol, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		a := makerSummary(g, domain.OptionChainSnapshot{}, store.MakerProfile{}, cutoff)
		if tc.wantFlip {
			if a.Flip == nil || *a.Flip != flip || a.FlipAboveSign != tc.above {
				t.Fatalf("%s: flip=%v sign=%d", tc.name, a.Flip, a.FlipAboveSign)
			}
		} else if a.Flip != nil || a.FlipAboveSign != 0 {
			t.Fatalf("%s: unexpected flip direction", tc.name)
		}
	}
}
