package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/config"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/store"
)

func TestMakerPageCrossingsPerSymbol(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "maker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st}
	// All fixture minutes follow the actual snapshot write time.
	end := time.Now().UTC().Truncate(24 * time.Hour).Add(10*24*time.Hour + 9*time.Hour)
	seed := func(symbol string, days int, price float64) {
		t.Helper()
		at := end.AddDate(0, 0, -days).Add(-2 * time.Minute)
		flip := 100.
		if err := st.SaveGamma(ctx, domain.GammaView{Symbol: symbol, Time: at, State: "ok", FlipState: "ok", GammaFlip: &flip, FlipAboveSign: 1}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertCandles(ctx, []domain.Candle{
			{Exchange: "binance", Symbol: symbol, Time: at, Close: 99},
			{Exchange: "binance", Symbol: symbol, Time: at.Add(time.Minute), Close: price},
		}); err != nil {
			t.Fatal(err)
		}
	}
	seed("ETHUSDT", 8, 101)
	seed("ETHUSDT", 0, 98)
	h, err := s.makerPageCrossings(ctx, "ETHUSDT", end)
	if err != nil || len(h.Events) != 0 || h.Minutes != 10080 {
		t.Fatal("expected empty seven-day window", err, h)
	}
	seed("ETHUSDT", 5, 101)
	seed("BTCUSDT", 5, 101)
	seed("BTCUSDT", 2, 101)
	for _, span := range []int64{60, 1440, 43200} {
		report, err := s.Maker(ctx, end.Add(time.Minute), span)
		if err != nil {
			t.Fatal(err)
		}
		b, e := report.Assets[0].Crossings, report.Assets[1].Crossings
		for _, asset := range report.Assets {
			count := 0
			for _, bar := range asset.Bars {
				for _, event := range bar.Crosses {
					if event.At <= bar.Start || event.At > bar.Start+bar.Minutes*minuteMS {
						t.Fatalf("misplaced crossing: %+v", bar)
					}
					count++
				}
			}
			if span == 43200 && count != 2 || span != 43200 && count != 0 {
				t.Fatalf("%s %d minutes: got %d crossings", asset.Coin, span, count)
			}
		}
		if b.Minutes != 4320 || len(b.Events) != 1 || b.Events[0].At != end.AddDate(0, 0, -2).UnixMilli() {
			t.Fatal("BTC should stop at three days", b)
		}
		if e.Minutes != 10080 || len(e.Events) != 1 || e.Events[0].At != end.AddDate(0, 0, -5).UnixMilli() || e.Compared != 2 || e.Current == nil || e.Current.Price != 98 {
			t.Fatal("ETH fallback lost the current price or window", e)
		}
	}
}

func TestAddTrendCrosses(t *testing.T) {
	bars := []MakerFlow{{Start: 0, Minutes: 5}, {Start: 5 * minuteMS, Minutes: 5}}
	addTrendCrosses(bars, []MakerCross{
		{At: 0}, {At: minuteMS, Direction: 1}, {At: 5 * minuteMS, Direction: -1},
		{At: 10 * minuteMS, Direction: 1}, {At: 11 * minuteMS},
	})
	if len(bars[0].Crosses) != 2 || bars[0].Crosses[1].Direction != -1 || len(bars[1].Crosses) != 1 || bars[1].Crosses[0].At != 10*minuteMS {
		t.Fatal(bars)
	}
}

func TestMakerIndexMarkers(t *testing.T) {
	start := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC).UnixMilli()
	bar := func(i int64, spot, flip float64) MakerFlow {
		return MakerFlow{Start: start + i*5*minuteMS, Minutes: 5, Spot: &spot, Flip: &flip}
	}
	// The drawn level itself can move across the index. This is a chart
	// intersection, not a confirmed close or a reason to send an alert.
	bars := []MakerFlow{bar(0, 100, 101), bar(1, 100, 97), bar(2, 99, 99), bar(3, 98, 99)}
	m := makerIndexMarkers(bars)
	if len(m) != 2 || m[0].direction != 1 || m[0].price != 100 || m[0].at != start+5*minuteMS+75000 ||
		m[1].direction != -1 || m[1].price != 99 || m[1].at != start+15*minuteMS {
		t.Fatalf("interpolation or exit from a touch: %+v", m)
	}
	for _, b := range bars {
		if len(b.Crosses) != 0 {
			t.Fatal("index marker added to confirmed history")
		}
	}
	for _, sequence := range [][]MakerFlow{
		{bar(0, 99, 100), bar(1, 100, 100), bar(2, 99, 100)},
		{bar(0, 99, 100), bar(2, 101, 100)},
		{bar(0, 99, 100), {Start: start + 5*minuteMS, Minutes: 5}, bar(2, 101, 100)},
		{bar(-14, 99, 100), bar(-13, 101, 100)}, // 07:55 to 08:00 UTC settlement
	} {
		if got := makerIndexMarkers(sequence); len(got) != 0 {
			t.Fatalf("spurious chart crossing: %+v", got)
		}
	}
}

func TestMakerTrendShowsBothSignals(t *testing.T) {
	start := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC).UnixMilli()
	bars := make([]MakerFlow, 288)
	for i := range bars {
		bars[i] = MakerFlow{Start: start + int64(i)*5*minuteMS, Minutes: 5}
	}
	low, high, flip := 99., 101., 100.
	bars[143].Spot, bars[144].Spot = &low, &high
	bars[143].Flip, bars[144].Flip = &flip, &flip
	at := bars[144].Start + 2*minuteMS
	addTrendCrosses(bars, []MakerCross{{At: at, Flip: flip, Direction: 1}})
	img, err := renderMakerTrend("ETHUSDT", bars)
	if err != nil {
		t.Fatal(err)
	}
	// A green triangle at the line and a distinct hollow diamond below it
	// must both remain visible when the crossing times nearly coincide.
	if img.RGBAAt(688, 596) != trendUp || img.RGBAAt(688, 613) != trendUp || img.RGBAAt(688, 608) == trendUp {
		t.Fatal("missing or obscured index/confirmed markers")
	}
}

func TestMakerTelegramPreview(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(filepath.Join(t.TempDir(), "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st}
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(90 * time.Hour)
	// Confirm a BTC reversal in one chart bucket. ETH's last crossing is
	// older than the chart window and must not count towards today's total.
	for _, sym := range s.gammaSymbols() {
		at, prices := start, []float64{99, 101, 98.25}
		if sym == "ETHUSDT" {
			at, prices = start.Add(-25*time.Hour), []float64{99, 102.75}
		}
		flip := 100.5
		if err := st.SaveGamma(ctx, domain.GammaView{Symbol: sym, Time: at, State: "ok", FlipState: "ok", GammaFlip: &flip, FlipAboveSign: 1}); err != nil {
			t.Fatal(err)
		}
		for i, price := range prices {
			if err := st.UpsertCandles(ctx, []domain.Candle{{Exchange: "binance", Symbol: sym, Time: at.Add(time.Duration(i) * time.Minute), Close: price}}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.SaveGEX(ctx, domain.GEXMinute{Symbol: sym, Start: start.Add(2 * time.Minute).UnixMilli(), Close: &flip}, domain.GEXBaseline{}); err != nil {
			t.Fatal(err)
		}
	}
	now := start.Add(3*time.Minute + 6*time.Second)
	text, photo := s.MakerTelegramPreview(ctx, now, "", true)
	for _, want := range []string{"BTCUSDT ↓ 下穿 Gamma Flip", "ETHUSDT ↑ 上穿 Gamma Flip", "100.50 USDT", "98.25 USDT", "102.75 USDT", "波动放大", "磁吸效应", "上穿 1 次 · 下穿 1 次", "上穿 0 次 · 下穿 0 次", start.Add(3 * time.Minute).In(alertChartLocation).Format("2006-01-02 15:04")} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "101.00") {
		t.Fatal("included an older BTC crossing")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(photo))
	if err != nil || cfg.Width != 1280 || cfg.Height != 2*makerHeight {
		t.Fatalf("missing two 24h panels: %v %v", cfg, err)
	}
	combined, err := png.Decode(bytes.NewReader(photo))
	if err != nil {
		t.Fatal(err)
	}
	for i, sym := range s.gammaSymbols() {
		caption, panel := s.MakerTelegramPreview(ctx, now, sym, true)
		if sym == "BTCUSDT" {
			h, err := s.makerPageCrossings(ctx, sym, start.Add(3*time.Minute))
			if err != nil || len(h.Events) != 2 {
				t.Fatalf("expected two BTC crossings: %v", err)
			}
			first, _, _ := s.makerCrossNotification(ctx, sym, h.Events[0])
			if !strings.Contains(first, "上穿 1 次 · 下穿 0 次") || !strings.Contains(first, "101.00 USDT") {
				t.Fatalf("late delivery included a subsequent crossing: %s", first)
			}
			live, image, err := s.makerCrossNotification(ctx, sym, h.Events[1])
			if err != nil || !bytes.Equal(image, panel) || "【测试】"+live != caption {
				t.Fatalf("live and test messages at the same cutoff diverged: %v", err)
			}
		}
		if !strings.HasPrefix(caption, "【测试】"+sym) || caption != strings.Split(text, "\n\n")[i] {
			t.Fatalf("wrong %s caption: %s", sym, caption)
		}
		if plain, img := s.MakerTelegramPreview(ctx, now, sym, false); plain != caption || len(img) > 0 {
			t.Fatal("text preview diverged from photo caption")
		}
		img, err := png.Decode(bytes.NewReader(panel))
		if err != nil || img.Bounds().Dx() != makerWidth || img.Bounds().Dy() != makerHeight {
			t.Fatalf("expected one chart for %s: %v", sym, err)
		}
		for y := 0; y < makerHeight; y++ {
			for x := 0; x < makerWidth; x++ {
				if img.At(x, y) != combined.At(x, y+i*makerHeight) {
					t.Fatalf("wrong trend for %s at %d,%d", sym, x, y)
				}
			}
		}
	}
}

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
	photos      map[string]int
	failPhoto   bool
	token, chat string
	t           *testing.T
}

func (m *makerTestSender) Send(_ context.Context, token, chat, text string) error {
	if token != m.token || chat != m.chat || !strings.Contains(text, "上穿 1 次 · 下穿 0 次") || !strings.Contains(text, "磁吸效应") || !strings.Contains(text, "100.00") || !strings.Contains(text, "101.00") ||
		strings.Contains(text, "测试") || strings.Contains(text, "BTCUSDT") == strings.Contains(text, "ETHUSDT") {
		m.t.Fatal("incorrect delivery")
	}
	m.calls++
	return nil
}

func (m *makerTestSender) SendPhoto(ctx context.Context, token, chat string, photo []byte, name, caption string) error {
	if m.failPhoto {
		return errors.New("upload failed")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(photo))
	if err != nil || cfg.Width != makerWidth || cfg.Height != makerHeight || !strings.HasPrefix(caption, strings.TrimSuffix(name, "-24h.png")+" ") {
		m.t.Fatal("invalid maker chart or caption")
	}
	if m.photos == nil {
		m.photos = map[string]int{}
	}
	m.photos[name]++
	return m.Send(ctx, token, chat, caption)
}

func TestMakerTelegramDelivery(t *testing.T) {
	for _, symbols := range [][]string{{"BTCUSDT"}, {"ETHUSDT"}, {"BTCUSDT", "ETHUSDT"}} {
		t.Run(strings.Join(symbols, "_"), func(t *testing.T) {
			testMakerTelegramDelivery(t, symbols)
		})
	}
}

func testMakerTelegramDelivery(t *testing.T, symbols []string) {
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
	for _, sym := range symbols {
		if err := st.SaveGEX(ctx, domain.GEXMinute{Symbol: sym, Start: start.Add(time.Minute).UnixMilli(), Close: &level}, domain.GEXBaseline{}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveGamma(ctx, domain.GammaView{Symbol: sym, Time: start, State: "ok", FlipState: "ok", GammaFlip: &level, FlipAboveSign: 1}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertCandles(ctx, []domain.Candle{{Exchange: "binance", Symbol: sym, Time: start, Open: 100, High: 101, Low: 98, Close: 99}, {Exchange: "binance", Symbol: sym, Time: start.Add(time.Minute), Open: 99, High: 101, Low: 99, Close: 101}}); err != nil {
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
	if err := s.SaveMakerTelegram(ctx, "other", "", sender.chat); err != nil {
		t.Fatal(err)
	}
	other, err := s.MakerTelegram(ctx, "other")
	if err != nil || other.ChatID != sender.chat || len(other.Sealed) != 0 || other.EnabledAt != 0 {
		t.Fatal("tenant isolation")
	}
	if err := s.TestMakerTelegram(ctx, "other", "token", "", ""); err != ErrMakerTokenMissing {
		t.Fatal("missing token was not rejected")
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
	if err != nil || sender.calls != len(symbols) || v.Delivery != "sent" {
		t.Fatal("expected one delivery per symbol, including after restart")
	}
	for _, sym := range symbols {
		if sender.photos[sym+"-24h.png"] != 1 {
			t.Fatalf("wrong delivery for %s: %v", sym, sender.photos)
		}
	}
	sender.failPhoto = true
	if err := st.SaveMakerSubscription(ctx, v); err != nil {
		t.Fatal(err)
	}
	poll()
	poll()
	v, err = s.MakerTelegram(ctx, "owner")
	if err != nil || sender.calls != 2*len(symbols) || v.Delivery != "text_only" {
		t.Fatal("failed uploads should fall back to text once per symbol")
	}
	if err := s.DeleteMakerTelegram(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	v, err = s.MakerTelegram(ctx, "owner")
	if err != nil || len(v.Sealed) > 0 || v.ChatID != "" {
		t.Fatal("subscription not cleared")
	}
}
