package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestMakerCheckpoint(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := OpenWithMarketAndAlertsAndOptionsDatabase(filepath.Join(dir, "main.db"), "", "", filepath.Join(dir, "opt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const sym = "ETHUSDT"
	now := time.Now().UTC().Truncate(time.Minute)
	end := now.UnixMilli()
	zero := 0.
	for i := 1; i <= 4; i++ {
		m := domain.GEXMinute{Symbol: sym, Start: end - int64(i)*60000, Call: &zero, Put: &zero, Trades: i}
		if i == 1 {
			m.Premium = &domain.Premium{Buy: 100}
		}
		if i == 4 {
			m.Trades = 0
		}
		if err = st.SaveGEX(ctx, m, domain.GEXBaseline{}); err != nil {
			t.Fatal(err)
		}
	}
	if v, e := st.MakerGaps(ctx, sym, end); e != nil || len(v) != 1 || v[0] != end-60000 {
		t.Fatal(v, e)
	}
	job := MakerJob{MakerProgress: MakerProgress{Done: 1, Total: 2}, Names: []string{"X"}, Days: map[int64]*MakerBucket{end - 86400000: {Contracts: 1}}, Minutes: map[int64]*MakerBucket{}}
	for i := 1; i <= 3; i++ {
		job.Minutes[end-int64(i)*60000] = &MakerBucket{Trades: min(i, 2), Premium: domain.Premium{Buy: 9}}
	}
	if err = st.SaveMakerJob(ctx, sym, job); err != nil {
		t.Fatal(err)
	}
	job, err = st.LoadMakerJob(ctx, sym)
	if err != nil || job.Done != 1 || len(job.Minutes) != 3 {
		t.Fatal(err, job)
	}
	job.Finished = true
	job.Done = 2
	for i := 0; i < 2; i++ {
		if err = st.SaveMakerJob(ctx, sym, job); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.MakerMinutes(ctx, sym, end-240000, end)
	if err != nil || len(rows) != 4 || rows[0].Premium == nil || rows[1].Premium != nil || rows[2].Premium.Buy != 9 || rows[3].Premium.Buy != 100 {
		t.Fatal(err, rows)
	}
	if err = st.InvalidateGEXTrade(ctx, sym, end-60000); err != nil {
		t.Fatal(err)
	}
	rows, err = st.MakerMinutes(ctx, sym, end-60000, end)
	if err != nil || len(rows) != 1 || rows[0].Premium != nil {
		t.Fatal(err, rows)
	}
	data, progress, err := st.MakerArchive(ctx, sym, end)
	if err != nil || len(data) != 1 || !progress.Finished {
		t.Fatal(data, progress, err)
	}
	g := domain.GammaView{Symbol: sym, Time: now, State: "ok", Levels: []domain.GammaLevel{{Strike: 100, CallOI: 7}}, MaxPain: map[string]float64{"2027-01-01": 100}}
	if err = st.SaveGamma(ctx, g); err != nil {
		t.Fatal(err)
	}
	_, p, err := st.MakerSnapshot(ctx, sym, now)
	if err != nil || len(p.Levels) != 1 || p.Pain["2027-01-01"] != 100 {
		t.Fatal(err, p)
	}
}
