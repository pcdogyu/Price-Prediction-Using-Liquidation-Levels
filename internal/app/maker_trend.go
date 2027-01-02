package app

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Subset of Noto Sans SC Medium for the chart labels. See fonts/OFL.txt.
//
//go:embed fonts/maker.otf
var makerFont []byte

const (
	makerWidth  = 1280
	makerHeight = 768
)

func stackMakerCharts(charts ...image.Image) ([]byte, error) {
	if len(charts) == 0 {
		return nil, errors.New("no maker chart data")
	}
	if len(charts) == 1 {
		return chartPNG(charts[0])
	}
	height := 0
	for _, chart := range charts {
		height += chart.Bounds().Dy()
	}
	img := image.NewRGBA(image.Rect(0, 0, makerWidth, height))
	y := 0
	for _, chart := range charts {
		dst := chart.Bounds().Add(image.Pt(0, y))
		draw.Draw(img, dst, chart, chart.Bounds().Min, draw.Src)
		y += dst.Dy()
	}
	return chartPNG(img)
}

// Read only one day plus the opening GEX baseline. Keep the confirmed events
// separate from the displayed index line's intersections.
func (s *Service) makerTrend(ctx context.Context, symbol string, end time.Time, events []MakerCross) (*image.RGBA, error) {
	from, to := end.Add(-24*time.Hour).UnixMilli(), end.UnixMilli()
	rows, err := s.store.MakerMinutes(ctx, symbol, from-minuteMS, to)
	if err != nil {
		return nil, err
	}
	bars, err := s.makerBars(ctx, symbol, rows, from, to, 5)
	if err != nil {
		return nil, err
	}
	addTrendCrosses(bars, events)
	return renderMakerTrend(symbol, bars)
}

// Index markers describe the plotted lines only. They never trigger delivery.
type makerIndexMarker struct {
	at        int64
	price     float64
	direction int
}

// Mirror maker.js priceMarkers(bars, false), including a touch followed by
// a strict exit. The chart draws each sample at its bar's end time.
func makerIndexMarkers(bars []MakerFlow) []makerIndexMarker {
	var markers []makerIndexMarker
	var side int
	var prevAt int64
	var prevDelta, prevFlip float64
	for _, b := range bars {
		if b.Spot == nil || b.Flip == nil {
			side = 0
			continue
		}
		at := b.Start + b.Minutes*minuteMS
		if prevAt != b.Start || prevAt < optionSettlement(time.UnixMilli(at)).UnixMilli() {
			side = 0
		}
		delta := *b.Spot - *b.Flip
		dir := makerSide(*b.Spot, *b.Flip)
		if dir != 0 {
			if side == -dir {
				f := math.Abs(prevDelta) / (math.Abs(prevDelta) + math.Abs(delta))
				markers = append(markers, makerIndexMarker{
					at:        prevAt + int64(math.Round(f*float64(at-prevAt))),
					price:     prevFlip + f*(*b.Flip-prevFlip),
					direction: dir,
				})
			}
			side = dir
		}
		prevAt, prevDelta, prevFlip = at, delta, *b.Flip
	}
	return markers
}

var (
	trendInk    = color.RGBA{23, 43, 69, 255}
	trendMuted  = color.RGBA{73, 94, 122, 255}
	trendGrid   = color.RGBA{221, 229, 239, 255}
	trendBlue   = color.RGBA{37, 94, 227, 255}
	trendPurple = color.RGBA{139, 60, 214, 255}
	trendGold   = color.RGBA{201, 129, 13, 255}
	trendUp     = color.RGBA{0, 131, 95, 255}
	trendDown   = color.RGBA{199, 29, 67, 255}
)

func trendNumber(v float64) string {
	switch {
	case math.Abs(v) >= 1e8:
		return fmt.Sprintf("%.2f亿", v/1e8)
	case math.Abs(v) >= 1e4:
		return fmt.Sprintf("%.2f万", v/1e4)
	case v == 0:
		return "0"
	default:
		return fmt.Sprintf("%.2f", v)
	}
}

func drawIndexTriangle(img *image.RGBA, x, y, direction int) {
	if direction > 0 {
		drawTriangle(img, x, y+10, 9, color.White, true, true)
		drawTriangle(img, x, y+9, 7, trendUp, true, true)
	} else {
		drawTriangle(img, x, y-1, 9, color.White, true, false)
		drawTriangle(img, x, y-2, 7, trendDown, true, false)
	}
}

func drawConfirmedDiamond(img *image.RGBA, x, y, direction int) {
	c := trendUp
	if direction < 0 {
		c = trendDown
	}
	for r := 0; r <= 7; r++ {
		ink := color.RGBA{255, 255, 255, 255}
		if r >= 4 && r <= 6 {
			ink = c
		}
		drawWarningDiamond(img, x, y, r, ink)
	}
}

func renderMakerTrend(symbol string, bars []MakerFlow) (*image.RGBA, error) {
	if len(bars) != 288 {
		return nil, errors.New("expected 24 hours of 5-minute bars")
	}
	var covered, up, down int
	hasData := false
	for _, b := range bars {
		if b.Premium != nil {
			covered++
		}
		if b.Spot != nil || b.Net != nil || b.Premium != nil || b.Flip != nil {
			hasData = true
		}
		for _, event := range b.Crosses {
			if event.Direction > 0 {
				up++
			} else {
				down++
			}
		}
	}
	if !hasData {
		return nil, errors.New("no trend data")
	}
	markers := makerIndexMarkers(bars)
	indexUp := 0
	for _, m := range markers {
		if m.direction > 0 {
			indexUp++
		}
	}
	f, err := opentype.Parse(makerFont)
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 17, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	title, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 23, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, err
	}
	defer title.Close()
	img := image.NewRGBA(image.Rect(0, 0, makerWidth, makerHeight))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	// Negative x right-aligns numeric labels at the specified column.
	label := func(x, y int, text string, c color.Color) {
		d := font.Drawer{Dst: img, Src: image.NewUniform(c), Face: face}
		if x < 0 {
			x = -x - d.MeasureString(text).Round()
		}
		d.Dot = fixed.P(x, y)
		d.DrawString(text)
	}
	const left, right = 120, 1252
	begin := bars[0].Start
	start := time.UnixMilli(begin).In(alertChartLocation)
	end := start.Add(24 * time.Hour)
	draw.Draw(img, image.Rect(0, 0, makerWidth, 56), image.NewUniform(color.RGBA{242, 246, 252, 255}), image.Point{}, draw.Src)
	heading := font.Drawer{Dst: img, Src: image.NewUniform(trendInk), Face: title, Dot: fixed.P(24, 36)}
	heading.DrawString(strings.TrimSuffix(symbol, "USDT") + "  /  24 小时敞口、权利金与标的价格")
	label(-right, 34, start.Format("01-02 15:04")+" 至 "+end.Format("01-02 15:04")+"   北京时间  ·  每 5 分钟", trendMuted)
	x := func(at int64) int {
		return left + int(math.Round(float64(at-begin)*(right-left)/float64(1440*minuteMS)))
	}
	settle := optionSettlement(end).UnixMilli()
	for row, name := range []string{"净 GEX  ·  USD / 1%", "净 GEX 变化  ·  USD / 1%", "权利金净额  ·  USDT", "指数价格  ·  USDT"} {
		top := 102 + row*136
		bottom := top + 92
		price := row == 3
		hist := row == 1 || row == 2
		if price {
			bottom = 670
		}
		label(24, top-16, name, trendInk)
		if row == 2 {
			label(-right, top-16, fmt.Sprintf("完整数据  %d / 288", covered), trendMuted)
		}
		key := func(b MakerFlow) *float64 { return [4]*float64{b.Net, b.Change, b.Premium, b.Spot}[row] }
		lo, hi := math.Inf(1), math.Inf(-1)
		include := func(v float64) { lo = math.Min(lo, v); hi = math.Max(hi, v) }
		for _, b := range bars {
			if v := key(b); v != nil {
				include(*v)
			}
			if price {
				if b.Flip != nil {
					include(*b.Flip)
				}
				for _, e := range b.Crosses {
					include(e.Flip)
				}
			}
		}
		for _, py := range []int{top, (top + bottom) / 2, bottom} {
			drawHorizontal(img, left, right, py, trendGrid)
		}
		drawDashedVertical(img, x(settle), top, bottom, trendGold)
		if hi < lo {
			label(560, (top+bottom)/2+5, "暂无完整数据", trendMuted)
			continue
		}
		pad := math.Max(.01, (hi-lo)*.15)
		if hist {
			hi = math.Max(.01, math.Max(math.Abs(lo), math.Abs(hi)))
			lo = -hi
		} else {
			lo -= pad
			hi += pad
		}
		y := func(v float64) int { return top + int(math.Round((hi-v)/(hi-lo)*float64(bottom-top))) }
		for _, v := range []float64{hi, (lo + hi) / 2, lo} {
			value := trendNumber(v)
			if price {
				value = fmt.Sprintf("%.2f", v)
			}
			label(-(left - 10), y(v)+5, value, trendMuted)
		}
		if lo < 0 && hi > 0 {
			drawHorizontal(img, left, right, y(0), color.RGBA{148, 163, 184, 255})
		}
		for i, b := range bars {
			px := x(b.Start + 5*minuteMS)
			line := func(v, prev *float64, c color.Color, dash bool) {
				if v == nil {
					return
				}
				py := y(*v)
				if prev == nil {
					img.Set(px, py, c)
					return
				}
				x0, y0 := x(b.Start), y(*prev)
				if dash {
					drawLine(img, x0, y0, px-2, py, c)
					drawLine(img, x0, y0+1, px-2, py+1, c)
					return
				}
				drawLine(img, x0, y0, px, py, c)
				drawLine(img, x0, y0+1, px, py+1, c)
			}
			var prev MakerFlow
			if i > 0 {
				prev = bars[i-1]
			}
			if hist {
				if v := key(b); v != nil && *v != 0 {
					py, zero, c := y(*v), y(0), trendUp
					if *v < 0 {
						c = trendDown
					}
					draw.Draw(img, image.Rect(px-2, min(py, zero), px+1, max(py, zero)+1), image.NewUniform(c), image.Point{}, draw.Src)
				}
				continue
			}
			line(key(b), key(prev), trendBlue, false)
			if price {
				if b.Start < settle && b.Start+5*minuteMS >= settle {
					prev.Flip = nil
				}
				line(b.Flip, prev.Flip, trendPurple, true)
			}
		}
		if price {
			for _, m := range markers {
				drawIndexTriangle(img, x(m.at), y(m.price), m.direction)
			}
			// Leave room for both marks even when the two signals coincide.
			for _, b := range bars {
				for _, e := range b.Crosses {
					drawConfirmedDiamond(img, x(e.At), y(e.Flip)+18*e.Direction, e.Direction)
				}
			}
			last := bars[len(bars)-1]
			if last.Spot != nil {
				label(-1010, top-16, fmt.Sprintf("指数价格  %.2f", *last.Spot), trendBlue)
			}
			if last.Flip != nil {
				label(-right, top-16, fmt.Sprintf("Gamma Flip  %.2f", *last.Flip), trendPurple)
			}
		}
	}
	for h := 0; h <= 24; h += 2 {
		at := start.Add(time.Duration(h) * time.Hour)
		label(x(at.UnixMilli())-22, 700, at.Format("15:04"), trendMuted)
	}
	drawHorizontal(img, 24, right, 715, trendGrid)
	drawHorizontal(img, 26, 54, 742, trendBlue)
	drawHorizontal(img, 26, 54, 743, trendBlue)
	label(64, 748, "指数价格", trendBlue)
	drawDashedHorizontal(img, 166, 198, 742, trendPurple)
	label(204, 748, "Gamma Flip", trendPurple)
	drawDashedHorizontal(img, 340, 370, 742, trendGold)
	label(380, 748, "交割时间", trendGold)
	label(500, 748, "指数价交点", trendInk)
	drawIndexTriangle(img, 610, 736, 1)
	label(625, 748, fmt.Sprintf("上穿 %d", indexUp), trendUp)
	drawIndexTriangle(img, 710, 747, -1)
	label(725, 748, fmt.Sprintf("下穿 %d", len(markers)-indexUp), trendDown)
	label(860, 748, "永续合约 1 分钟确认", trendInk)
	drawConfirmedDiamond(img, 1036, 741, 1)
	label(1051, 748, fmt.Sprintf("上穿 %d", up), trendUp)
	drawConfirmedDiamond(img, 1150, 741, -1)
	label(1165, 748, fmt.Sprintf("下穿 %d", down), trendDown)
	return img, nil
}
