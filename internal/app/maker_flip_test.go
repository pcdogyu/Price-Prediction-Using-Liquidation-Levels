package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestMakerCrosses(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	level := 100.
	p := store.MakerFlipPoint{GammaFlipSnapshot: domain.GammaFlipSnapshot{Time: start, State: "ok", FlipState: "ok", GammaFlip: &level, FlipAboveSign: -1}, ObservedAt: start}
	rows := []domain.Candle{}
	for i, v := range []float64{99, 100, 99, 100, 101, 99, 101} {
		rows = append(rows, domain.Candle{Time: start.Add(time.Duration(i) * time.Minute), Close: v})
	}
	end := start.Add(6 * time.Minute)
	check := func(points ...store.MakerFlipPoint) MakerCrossHistory {
		return makerCrosses(rows[:6], points, start, end)
	}
	h := check(p)
	if len(h.Events) != 2 || h.Events[0].At != end.Add(-time.Minute).UnixMilli() || h.Events[0].Price != 101 || h.Events[0].Direction != 1 || h.Events[0].Effect != -1 || h.Events[1].Direction != -1 || h.Current == nil || h.Current.Effect != 1 {
		t.Fatalf("touch, reverse or cutoff: %+v", h)
	}
	q := p
	q.Time = end.Add(-time.Minute)
	q.ObservedAt = end.Add(-time.Second)
	q.FlipAboveSign = 1
	h = check(p, q)
	if h.Events[1].Effect != 1 || h.Current.Effect != -1 {
		t.Fatal("late sample changed event or missing current regime")
	}
	q.ObservedAt = q.Time
	q.State = "partial"
	h = check(p, q)
	if len(h.Events) != 1 || h.Current != nil {
		t.Fatal("partial snapshot did not invalidate previous level")
	}
	q = p
	q.FlipAboveSign = 0
	if check(q).Events[0].Effect != 0 {
		t.Fatal("inferred legacy direction")
	}
	q.SpotPrice, q.GammaValue = 99, 500
	h = check(q)
	if !h.Events[0].Inferred || h.Events[0].Effect != -1 || h.Events[1].Effect != 1 || !h.Current.Inferred {
		t.Fatal("incorrect inference from a positive exposure below the nearest flip")
	}
	q.SpotPrice = 101
	if check(q).Events[0].Effect != 1 {
		t.Fatal("incorrect inference above flip")
	}
	q.SpotPrice = level
	if check(q).Events[0].Effect != 0 {
		t.Fatal("ambiguous spot at flip")
	}
	q.Time = start.Add(-16 * time.Minute)
	if check(q).Compared != 0 {
		t.Fatal("stale snapshot")
	}
	q.Time = start.Add(-time.Hour - time.Second)
	q.ObservedAt = q.Time
	if flipAt(q, start.Add(-time.Hour)) {
		t.Fatal("carried a level across settlement")
	}
	q = p
	moved := 98.
	q.GammaFlip = &moved
	q.Time = start.Add(2 * time.Minute)
	q.ObservedAt = q.Time
	if len(check(p, q).Events) != 0 {
		t.Fatal("level movement treated as price crossing")
	}
	if len(makerCrosses([]domain.Candle{rows[0], rows[4]}, []store.MakerFlipPoint{p}, start, end).Events) > 0 {
		t.Fatal("crossed a missing minute")
	}
}

type makerTestSender struct {
	calls       int
	token, chat string
	t           *testing.T
}

func (m *makerTestSender) Send(_ context.Context, token, chat, text string) error {
	if token != m.token || chat != m.chat || !strings.Contains(text, "上穿") || !strings.Contains(text, "磁吸效应") || !strings.Contains(text, "100.00") || !strings.Contains(text, "101.00") {
		m.t.Fatal("incorrect delivery")
	}
	m.calls++
	return nil
}

func TestMakerTelegramDelivery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "maker.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st, cfg: config.Config{DatabasePath: path, AuthUsername: "owner"}}
	// Use a future minute so actual wall-clock writes precede the candle.
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(33 * time.Hour)
	level := 100.
	for _, sym := range s.gammaSymbols() {
		if err := st.SaveGamma(ctx, domain.GammaView{Symbol: sym, Time: start, State: "ok", FlipState: "ok", GammaFlip: &level, FlipAboveSign: 1}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertCandles(ctx, []domain.Candle{{Exchange: "binance", Symbol: sym, Time: start, Close: 99}, {Exchange: "binance", Symbol: sym, Time: start.Add(time.Minute), Close: 101}}); err != nil {
			t.Fatal(err)
		}
	}
	b := make([]byte, 24)
	rand.Read(b)
	sender := &makerTestSender{token: "1:" + hex.EncodeToString(b), chat: "-42", t: t}
	if err := s.SaveMakerTelegram(ctx, "owner", sender.token, "-41"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMakerTelegram(ctx, "owner", "", sender.chat); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMakerTelegram(ctx, "other", "", sender.chat); err != ErrMakerSettings {
		t.Fatal("tenant isolation")
	}
	v, err := s.MakerTelegram(ctx, "owner")
	if err != nil || len(v.Sealed) == 0 || strings.Contains(string(v.Sealed), sender.token) {
		t.Fatal("token not sealed")
	}
	v.EnabledAt = start.Add(2 * time.Minute).UnixMilli()
	if err := st.SaveMakerSubscription(ctx, v); err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		if err := s.sendMakerCrosses(ctx, start.Add(130*time.Second), sender); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if sender.calls != 0 {
		t.Fatal("sent historical event")
	}
	v.EnabledAt = start.UnixMilli()
	if err := st.SaveMakerSubscription(ctx, v); err != nil {
		t.Fatal(err)
	}
	poll()
	s = &Service{store: st, cfg: s.cfg}
	poll()
	v, err = s.MakerTelegram(ctx, "owner")
	if err != nil || sender.calls != 2 || v.Delivery != "sent" {
		t.Fatal("expected one delivery per symbol, including after restart")
	}
	if err := s.DeleteMakerTelegram(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	v, err = s.MakerTelegram(ctx, "owner")
	if err != nil || len(v.Sealed) > 0 || v.ChatID != "" {
		t.Fatal("subscription not cleared")
	}
}
