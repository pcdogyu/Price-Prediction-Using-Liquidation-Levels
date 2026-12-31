package exchange

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

func MakerContracts(ctx context.Context, sym string) ([]string, error) {
	meta, err := gexContracts(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, c := range meta {
		if c.Underlying == sym && c.Status == "TRADING" && c.Expiry > time.Now().UnixMilli() && c.Unit == 1 {
			names = append(names, c.Symbol)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("missing option directory for %s", sym)
	}
	sort.Strings(names)
	return names, nil
}

type MakerKline struct {
	At int64
	domain.Premium
	Trades int
}

// Fetch only closed candles. Binance supplies quote turnover as well as
// taker-buy turnover; never infer direction from the candle colour.
func MakerKlines(ctx context.Context, name string, start, end int64, daily bool) ([]MakerKline, error) {
	period, step := "1m", int64(60000)
	if daily {
		period, step = "1d", 86400000
	}
	count := (end - start) / step
	if count <= 0 || count > 1000 {
		return nil, fmt.Errorf("invalid option range")
	}
	path := fmt.Sprintf("https://eapi.binance.com/eapi/v1/klines?symbol=%s&interval=%s&startTime=%d&endTime=%d&limit=%d", url.QueryEscape(name), period, start, end-1, count)
	var rows [][]json.RawMessage
	if err := newHTTP().get(ctx, path, &rows); err != nil {
		return nil, err
	}
	return parseMakerKlines(rows, strings.HasSuffix(name, "-P"), start, end, step)
}

func parseMakerKlines(rows [][]json.RawMessage, put bool, start, end, step int64) ([]MakerKline, error) {
	var out []MakerKline
	prev := start - 1
	for _, r := range rows {
		if len(r) < 11 {
			return nil, fmt.Errorf("short option kline")
		}
		var k MakerKline
		var closeAt int64
		if json.Unmarshal(r[0], &k.At) != nil || json.Unmarshal(r[6], &closeAt) != nil || json.Unmarshal(r[8], &k.Trades) != nil || k.Trades < 0 || k.At <= prev || k.At%step != 0 || k.At >= end || closeAt != k.At+step-1 {
			return nil, fmt.Errorf("invalid option candle")
		}
		prev = k.At
		value := func(i int) (float64, bool) {
			raw, err := strconv.Unquote(string(r[i]))
			if err != nil {
				return 0, false
			}
			return positiveNumber(raw)
		}
		vol, a := value(5)
		total, b := value(7)
		buy, c := value(10)
		if !a || !b || !c || buy > total || (k.Trades == 0 && (total != 0 || vol != 0)) || (k.Trades > 0 && (vol == 0 || total == 0)) {
			return nil, fmt.Errorf("invalid option turnover")
		}
		k.Buy, k.Sell = buy, total-buy
		if put {
			k.Puts = vol
		} else {
			k.Calls = vol
		}
		out = append(out, k)
	}
	return out, nil
}
