package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestOptionArchiveSplitRestartAndRetention(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	open := func() *Store {
		st, err := OpenWithMarketAndAlertsAndOptionsDatabase(filepath.Join(root, "main.db"), "", "", filepath.Join(root, "options.db"))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	now := time.Now().UTC().Truncate(time.Minute)
	cutoff := now.AddDate(0, 0, -domain.OptionGammaRetentionDays)
	symbol := "ETHUSDT"
	for _, offset := range []time.Duration{-time.Hour, 0, time.Hour} {
		minute := cutoff.Add(offset)
		wall := 1800 + offset.Hours()
		g := domain.GammaView{Symbol: symbol, Time: minute.Add(-5 * time.Minute), State: "partial", GammaWall: &wall}
		if err := st.SaveGamma(ctx, g); err != nil {
			t.Fatal(err)
		}
		d := domain.OptionDecision{Symbol: symbol, Minute: minute, AsOf: minute.Add(time.Second), EvaluatedAt: minute.Add(2 * time.Second), Action: "wait",
			Insights: domain.OptionInsights{ChainTime: g.Time, Plan: domain.OptionPlan{State: "incomplete"}}}
		if err := st.SaveOptionDecision(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"option_chain_history", "option_plan_history"} {
		var count int
		if err := st.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal(table, count, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open()
	defer st.Close()
	if _, err := st.PruneGammaFlipHistory(ctx, now); err != nil {
		t.Fatal(err)
	}
	report, err := st.CleanupOptionGamma(ctx, now)
	if err != nil || report.Expired != 2 {
		t.Fatal(report, err)
	}
	rows, err := st.OptionHistory(ctx, symbol, cutoff.Add(-2*time.Hour), cutoff.Add(time.Hour))
	if err != nil || len(rows) != 1 || rows[0].Chain == nil || rows[0].Chain.GammaWall == nil || *rows[0].Chain.GammaWall != 1800 ||
		rows[0].Chain.ATMIV24h != nil || rows[0].Chain.State != "partial" || !rows[0].Minute.Equal(cutoff) {
		t.Fatal("incorrect retention or chain association", rows, err)
	}
}
