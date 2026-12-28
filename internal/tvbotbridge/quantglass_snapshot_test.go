package tvbotbridge

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/coinglass"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	tvbotbinance "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	tvbotgate "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotgate"
	tvbotokx "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotokx"
	tvbotserver "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotserver"
	tvbotstorage "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
)

func TestRunQuantGlassSlotRecordsSkippedDecisionOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const tenant = "snapshot-owner"
	path := filepath.Join(dir, "tvbot.db")
	orders, err := tvbotstorage.NewSQLiteOrderStore(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer orders.Close()
	credentials, err := newUserCredentialResolver(filepath.Join(dir, "credentials"), tenant, "", "", "", tvbotokx.Credentials{}, tvbotbinance.Credentials{}, tvbotgate.Credentials{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := tvbotconfig.Default()
	cfg.Trading.TargetExchange, cfg.Trading.TargetTradeEnv, cfg.Trading.TargetAPIID = "binance", "demo", ""
	cfg.Trading.QuantGlass = tvbotconfig.QuantGlassConfig{Symbol: "ETHUSDT", OpenEnabled: true, NotionalUSD: 50}
	manager := newTenantManager(filepath.Join(dir, "tenants"), tenant, tvbotconfig.NewStore("", cfg), orders, credentials)
	defer manager.Close()

	// Use the next aligned slot to keep the real context deadline in the future.
	slot := time.Now().UTC().Truncate(10 * time.Minute).Add(10 * time.Minute)
	now := slot.Add(2 * time.Second)
	gamma, val, vah, poc := -.1, 1500., 1600., 1550.
	var calls int
	handler := &tvbotserver.Server{
		Now: func() time.Time { return now },
		GammaProvider: func(_ context.Context, symbol string) tvbotserver.GammaSnapshot {
			calls++
			if symbol != "ETHUSDT" {
				t.Fatalf("unexpected pair %s", symbol)
			}
			return tvbotserver.GammaSnapshot{State: "ok", Value: &gamma, UpdatedAt: &slot}
		},
		QuantGlassProfileProvider: func(context.Context, string) (domain.QuantGlassProfile, error) {
			return domain.QuantGlassProfile{State: "ok", DataThrough: slot, VAL: &val, VAH: &vah, POC: &poc}, nil
		},
		QuantGlassTotalsProvider: func(_ context.Context, _ string, at time.Time) (domain.QuantGlassLiquidations, error) {
			return domain.QuantGlassLiquidations{At: at,
				Long:  domain.QuantGlassLiquidationSide{Events30m: 3, Total30mUSD: 900000, Largest10mUSD: 400000},
				Short: domain.QuantGlassLiquidationSide{Events30m: 1, Total30mUSD: 3000, Largest10mUSD: 3000},
			}, nil
		},
	}
	b := &Bridge{Tenants: manager, Handler: handler}
	result := coinglass.Result{CapturedAt: slot, Parsed: []coinglass.ParsedResponse{{
		Symbol: "ETH", Scope: "binance", Success: true, Code: "0", CapturedAt: slot,
		Data: json.RawMessage(`{"instrument":{"exName":"Binance","baseAsset":"ETH","quoteAsset":"USDT"},"lastPrice":1500,"liqMapV2":{"1490":[[1490,4500,10]],"1510":[[1510,1500,10]]}}`),
	}}}
	b.RunQuantGlassSlot(ctx, slot.Add(-10*time.Minute), coinglass.Result{}) // expired, never claimed
	b.RunQuantGlassSlot(ctx, slot, result)
	b.RunQuantGlassSlot(ctx, slot, coinglass.Result{}) // cannot replace the first observation
	rows, err := orders.QuantGlassSnapshots(ctx, "", slot.Add(-time.Hour), now, 10)
	if err != nil || calls != 1 || len(rows) != 1 || !rows[0].Slot.Equal(slot) || len(orders.List(1)) != 0 {
		t.Fatalf("calls=%d snapshots=%d err=%v", calls, len(rows), err)
	}
	row := rows[0]
	var d quantGlassSlotSnapshot
	if err := json.Unmarshal(row.Payload, &d); err != nil {
		t.Fatal(err)
	}
	if row.Status != "skipped" || row.Message != "Binance trading account is not selected" ||
		d.Status != row.Status || d.Reason != row.Message || d.Submitted || d.MarkPrice != nil || d.Positions != nil {
		t.Fatal("early return must retain the reason without fabricating account observations")
	}
	if d.Symbol != row.Symbol || d.Symbol != "ETHUSDT" || d.Settings.NotionalUSD != 50 || !d.Slot.Equal(slot) ||
		!d.EvaluatedAt.Equal(now) || !d.StartedAt.Equal(now) || !d.FinishedAt.Equal(now) || !d.CapturedAt.Equal(slot) {
		t.Fatal("missing decision identity, configuration or timestamps")
	}
	if d.ReferencePrice == nil || *d.ReferencePrice != 1500 || d.CoinGlass == nil || d.CoinGlass.Direction != "up" || d.Signal <= 0 ||
		d.GammaSign != -1 || d.Gamma.Value == nil || *d.Gamma.Value != gamma ||
		d.Profile.VAL == nil || *d.Profile.VAL != val || d.Profile.VAH == nil || *d.Profile.VAH != vah || d.Profile.POC == nil || *d.Profile.POC != poc ||
		d.Liquidations == nil || !d.Liquidations.At.Equal(d.EvaluatedAt) || d.Liquidations.Long.Total30mUSD != 900000 || d.Liquidations.Short.Largest10mUSD != 3000 {
		t.Fatal("incomplete market snapshot on skipped evaluation")
	}
	lower := bytes.ToLower(row.Payload)
	for _, field := range []string{tenant, "tenant_id", "username", "api_id", "api_key", "secret", "password", "token"} {
		if bytes.Contains(lower, []byte(field)) {
			t.Fatal("sensitive metadata in snapshot")
		}
	}
	db, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var status, message, stamp string
	var count int
	err = db.QueryRowContext(ctx, `SELECT status,message,run_date,count(*) OVER () FROM tvbot_scheduled_runs WHERE run_key='quantglass'`).
		Scan(&status, &message, &stamp, &count)
	if err != nil || count != 1 || status != row.Status || message != row.Message || stamp != slot.Format(time.RFC3339) {
		t.Fatalf("scheduler result differs from decision: %v", err)
	}
}
