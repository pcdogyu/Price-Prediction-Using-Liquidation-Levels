package httpapi

import (
	"strings"
	"testing"
)

func TestMarketInfoAssessmentUIIsEmbedded(t *testing.T) {
	page := string(pagesHTML)
	for _, marker := range []string{
		`id="market-assessment-direction"`,
		`aria-label="综合交易倾向">观望</div>`,
		`Delta Exposure (DEX)`,
		`id="delta-exposure-method"`,
		`id="gamma-chart-help"`,
		`<th>交易倾向</th>`,
		`<th>依据 / 风险</th>`,
	} {
		if !strings.Contains(page, marker) {
			t.Fatalf("market information page is missing %q", marker)
		}
	}
	assets := string(pagesJS)
	for _, marker := range []string{
		"marketRange = '4h'",
		"ctx.moveTo(px,pad.t);ctx.lineTo(px,height-pad.b)",
		"waiting:'观望'",
		"assessment?.overall?.bias",
		"'看多'", "'看空'", "'观望'",
		"function renderMarketAssessment(assessment)",
		"marketBiasLabel",
		"delta_exposure",
		"对冲方向",
		"price_change_pct",
		"w.evidence||w.analysis",
		"function gammaChart(g, currentPrice)",
		"gamma-chart-panning",
		"chart.onwheel",
		"当前价格上下20%",
	} {
		if !strings.Contains(assets, marker) {
			t.Fatalf("market information asset is missing %q", marker)
		}
	}
	for _, removed := range []string{"market-assessment-cards", "market-assessment-summary", "market-assessment-risk", "规则提示："} {
		if strings.Contains(page, removed) || strings.Contains(assets, removed) {
			t.Errorf("market assessment still includes %q", removed)
		}
	}
}
