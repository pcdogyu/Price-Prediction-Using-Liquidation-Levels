package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestTelegramExtraBTCWithoutTrading(t *testing.T) {
	svc, _, st := alertTestService(t, "telegram-btc.db")
	defer svc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deliveries := make(chan string, 10)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			deliveries <- r.FormValue("text")
		case strings.HasSuffix(r.URL.Path, "/sendPhoto"):
			img, _, err := r.FormFile("photo")
			if err != nil {
				t.Error("missing photo")
				w.WriteHeader(400)
				return
			}
			defer img.Close()
			if _, err := png.Decode(img); err != nil {
				t.Error("invalid K-line image")
			}
			deliveries <- r.FormValue("caption")
		default:
			t.Error("unexpected request")
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer api.Close()
	svc.cfg.TelegramAPIBase = api.URL
	svc.cfg.SteadyWebhookURL = api.URL
	svc.cfg.SteadyWebhookTokenNonce = "fixture"
	svc.cfg.SteadyWebhookToken = "fixture"
	svc.SetAlertWatchPolicyResolver(func(string) (AlertWatchPolicy, error) {
		return AlertWatchPolicy{CoinpairWhitelist: []string{"ETH"}}, nil
	})
	rows := []domain.WatchSymbol{{Symbol: "BTCUSDT", Rank: 1}, {Symbol: "ETHUSDT", Rank: 2}}
	svc.applyBackgroundCandidateSnapshot(domain.BackgroundSymbolSnapshot{Symbols: rows}, false)
	userCtx := WithTenantID(ctx, "owner")
	secret := make([]byte, 24)
	rand.Read(secret)
	settings := domain.NotificationSettings{TelegramEnabled: true, TelegramToken: "1:" + hex.EncodeToString(secret), TelegramChatID: "-42", NotifyExtraBTC: true, NotifyAlerts: true, NotifyAggressive: true, NotifySteady: true, OrderAlerts: true, OrderAggressive: true, OrderSteady: true, OrderAlertsClose: true, OrderAggressiveClose: true, OrderSteadyClose: true}
	if _, err := svc.SaveAlertSettingsForContext(userCtx, settings); err != nil {
		t.Fatal(err)
	}
	saved, found, err := st.AlertSettingsForTenant(ctx, "owner")
	if err != nil || !found || !saved.NotifyExtraBTC {
		t.Fatal("missing BTC subscription")
	}
	r := svc.alertTenants["owner"]
	if r.extraBTC() == nil || !r.notificationStatus().ExtraBTCActive || len(r.watch) != 1 || r.watch[0].Symbol != "ETHUSDT" || r.shouldMonitorValueAreaSymbol("BTCUSDT") {
		t.Fatal("expected isolated supplemental BTC monitor")
	}
	now := time.Now().UTC().Truncate(time.Second)
	seedAlertRadarCandles(t, st, "BTCUSDT", now)
	r.extraBTC().SetClock(func() time.Time { return now })
	r.observe(ctx, alertTestEvent("extra-long", "BTCUSDT", "long", now, 120000))
	r.observe(ctx, alertTestEvent("extra-short", "BTCUSDT", "short", now.Add(3*time.Minute), 5000))
	if status, n := r.webhook.Snapshot(); n != 0 || status.Suppressed != 0 {
		t.Fatal("extra BTC must not trigger any webhook")
	}
	if _, n := r.notifier.Snapshot(); n != 3 {
		t.Fatalf("want three paired tasks, got %d", n)
	}
	stopped := make(chan struct{})
	go func() { defer close(stopped); r.notifier.Start(ctx) }()
	defer func() { cancel(); <-stopped }()
	for _, part := range []string{"爆仓预警", "1m K线", "激进信号", "1m K线", "稳健信号", "1m K线"} {
		select {
		case got := <-deliveries:
			if !strings.Contains(got, part) || !strings.Contains(got, "BTCUSDT") {
				t.Fatalf("expected BTCUSDT %s", part)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("missing %s", part)
		}
	}
	r.applyWatch(rowsToEntries(rows), rows, now, "")
	if r.extraBTC() != nil {
		t.Fatal("duplicate BTC monitoring")
	}
	r.applyWatch(rowsToEntries(rows[1:]), rows[1:], now, "")
	if r.extraBTC() == nil {
		t.Fatal("lost supplemental monitor on refresh")
	}
	settings.NotifyExtraBTC = false
	if _, err := svc.SaveAlertSettingsForContext(userCtx, settings); err != nil || r.extraBTC() != nil {
		t.Fatal("supplemental monitor not disabled")
	}
}
