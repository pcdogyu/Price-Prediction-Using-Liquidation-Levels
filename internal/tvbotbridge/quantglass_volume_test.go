package tvbotbridge

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	appstore "github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

func TestQuantGlassVolumeSymbolsUseExplicitTenantSettings(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := appstore.Open(filepath.Join(dir, "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner := tvbotconfig.NewStore(filepath.Join(dir, "owner.json"), tvbotconfig.Default())
	b := &Bridge{Tenants: newTenantManager(dir, "owner", owner, nil, nil, db)}
	check := func(want ...string) {
		t.Helper()
		got, err := b.QuantGlassVolumeSymbols(ctx)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("configured pairs=%v want=%v err=%v", got, want, err)
		}
	}
	check() // No ETH fallback for a new account.
	save := func(user string, q tvbotconfig.QuantGlassConfig) {
		t.Helper()
		cfg := tvbotconfig.Default()
		cfg.Trading.QuantGlass = q
		if err := tvbotconfig.Save(filepath.Join(dir, userDirectoryName(user), "tvbot-config.json"), cfg); err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []string{"paused", "duplicate", "close", "invalid", "unconfigured", "disabled"} {
		if err := db.CreateAuthUser(ctx, user, "hash", "user"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetAuthUserState(ctx, "disabled", "user", true); err != nil {
		t.Fatal(err)
	}
	save("paused", tvbotconfig.QuantGlassConfig{Symbol: " solusdt "})
	save("duplicate", tvbotconfig.QuantGlassConfig{Symbol: "SOLUSDT", OpenEnabled: true})
	save("close", tvbotconfig.QuantGlassConfig{Symbol: "BTCUSDT", CloseEnabled: true})
	save("invalid", tvbotconfig.QuantGlassConfig{Symbol: "XYZUSDT"})
	save("disabled", tvbotconfig.QuantGlassConfig{Symbol: "ETHUSDT"})
	check("BTCUSDT", "SOLUSDT")
	save("duplicate", tvbotconfig.QuantGlassConfig{Symbol: "ETHUSDT"})
	check("BTCUSDT", "ETHUSDT", "SOLUSDT")
	save("paused", tvbotconfig.QuantGlassConfig{})
	check("BTCUSDT", "ETHUSDT")
}
