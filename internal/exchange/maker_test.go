package exchange

import (
	"encoding/json"
	"testing"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func TestMakerTradesWithoutMarks(t *testing.T) {
	b := newGEXBook("BTCUSDT", domain.GEXBaseline{})
	const start = 60000
	meta := map[string]OptionContract{"X": {Side: "CALL", Unit: 1}, "Y": {Side: "PUT", Unit: 1}}
	for _, raw := range []string{
		`{"s":"X","t":1,"p":"25","q":"2","T":60011,"S":"BUY","X":"MARKET","m":false}`,
		`{"s":"Y","t":1,"p":"15","q":"3","T":60012,"S":"SELL","X":"MARKET","m":true}`,
		`{"s":"Y","t":2,"p":"11","q":"1","T":60013,"S":"SELL","X":"BLOCK","m":true}`,
	} {
		var v gexTrade
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		b.addTrade(v, start)
		b.addTrade(v, start)
	}
	m := domain.GEXMinute{Start: start}
	b.tradeFlow(&m, start-1, meta)
	if m.TradeIssue == "" || m.Premium == nil || *m.Premium != (domain.Premium{Buy: 50, Sell: 45, Calls: 2, Puts: 3}) {
		t.Fatal(m)
	}
	m = domain.GEXMinute{Start: start}
	b.tradeFlow(&m, 0, meta)
	if m.Premium != nil {
		t.Fatal("disconnect became zero")
	}
}

func TestMakerCandles(t *testing.T) {
	var rows [][]json.RawMessage
	if err := json.Unmarshal([]byte(`[[60000,"","","","","2",119999,"210",3,"","80","0"]]`), &rows); err != nil {
		t.Fatal(err)
	}
	x, err := parseMakerKlines(rows, true, 60000, 120000, 60000)
	if err != nil || len(x) != 1 || x[0].Sell != 130 || x[0].Buy != 80 || x[0].Puts != 2 {
		t.Fatal(x, err)
	}
	if _, err = parseMakerKlines(append(rows, rows...), true, 60000, 120000, 60000); err == nil {
		t.Fatal("duplicate candle accepted")
	}
	rows[0][10] = json.RawMessage(`"300"`)
	if _, err = parseMakerKlines(rows, true, 60000, 120000, 60000); err == nil {
		t.Fatal("negative sell accepted")
	}
}

func TestMakerPain(t *testing.T) {
	levels := map[float64]domain.GammaLevel{80: {CallOI: 1}, 90: {CallOI: 5, PutOI: 2}, 100: {PutOI: 2}}
	if maxPainStrike(levels) != 90 {
		t.Fatal("payout minimum should be 90")
	}
}
