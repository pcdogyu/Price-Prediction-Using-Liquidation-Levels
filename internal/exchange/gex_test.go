package exchange

import (
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"testing"
)

func TestGEXFlowAndTrades(t *testing.T) {
	const at int64 = 6000000
	b := newGEXBook("BTCUSDT", domain.GEXBaseline{})
	for _, s := range []string{"CALL", "PUT"} {
		b.contracts = append(b.contracts, OptionContract{Symbol: s, Unit: 1, Side: s, Expiry: at + minuteMS*3})
		b.oi[s] = gexOI{at + 500, 10}
		b.marks[s] = []gexMark{{at - 1, 100}}
	}
	b.oi["PUT"] = gexOI{at + 700, 8}
	m, _ := b.closeMinute(at, 0)
	if m.OI != nil || m.Call != nil || *m.Close != 200 {
		t.Fatal(m)
	}
	b.oi["PUT"] = gexOI{at + minuteMS + 300, 9}
	b.oi["CALL"] = gexOI{at + minuteMS + 200, 12}
	for _, s := range []string{"CALL", "PUT"} {
		b.marks[s] = append(b.marks[s], gexMark{at + 2000, 105}, gexMark{at + minuteMS - 50, 110})
	}
	yes, no := true, false
	seller := gexTrade{Symbol: "CALL", Side: "SELL", ID: 3, Time: at + 1000, Quantity: "2", Type: "MARKET", Maker: &yes}
	buyer := gexTrade{Symbol: "PUT", Side: "BUY", ID: 3, Time: at + 1000, Quantity: "3", Type: "MARKET", Maker: &no}
	b.addTrade(seller, at)
	b.addTrade(buyer, at)
	b.addTrade(seller, at)
	block := seller
	block.ID = 9
	block.Type = "BLOCK"
	b.addTrade(block, at)
	m, _ = b.closeMinute(at+minuteMS, at-1)
	if *m.OI != 100 || *m.Close-*m.Open != 130 || *m.Call+*m.Put != 100 || *m.Call-*m.Put != -500 || m.Trades != 2 || m.Blocks != 1 {
		t.Fatalf("%+v", m)
	}
	if b.addTrade(seller, at+minuteMS) {
		t.Fatal("duplicate marked late")
	}
	seller.ID = 19
	if !b.addTrade(seller, at+minuteMS) {
		t.Fatal("missing late trade")
	}
	m, _ = b.closeMinute(at+2*minuteMS, at)
	if m.Close != nil || m.OI != nil || m.Call == nil || *m.Call != 0 {
		t.Fatal("missing OI must not invalidate a healthy trade stream")
	}
}
func TestGEXListingExpiryAndUnit(t *testing.T) {
	const end int64 = 120000
	b := newGEXBook("ETHUSDT", domain.GEXBaseline{At: 60000, Net: 5, Positions: map[string]domain.GEXPosition{"old": {Expiry: end, Exposure: 5, Weight: 1, Sign: 1}}})
	b.contracts = []OptionContract{{Symbol: "new", Unit: 2, Side: "PUT", Expiry: end + 600000}}
	if err := b.addMarks([]byte(`[{"s":"new","e":"markPrice","E":120010,"g":"0.04","i":"100"},{"s":"new","E":119999,"g":"0.02","i":"100"}]`)); err != nil {
		t.Fatal(err)
	}
	if err := b.addOI([]byte(`[{"e":"openInterest","s":"new","E":120500,"o":"4"}]`)); err != nil {
		t.Fatal(err)
	}
	m, _ := b.closeMinute(end, end-1)
	if m.Expired != 1 || m.Listed != 1 || *m.OI != 0 || *m.Close != -16 || m.Call != nil {
		t.Fatal(m)
	}
	if _, ok := b.mark("new", end+6000); ok {
		t.Fatal("accepted stale mark")
	}
}
