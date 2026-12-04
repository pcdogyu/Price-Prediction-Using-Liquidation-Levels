package app

import "strings"

const marketPollRankedSymbolLimit = 10

var bubbleChartShortcutSymbols = [...]string{
	"BTCUSDT", "ETHUSDT", "SOLUSDT", "XRPUSDT", "ZECUSDT", "BNBUSDT", "HYPEUSDT",
}

// marketPollSymbols keeps the periodic candle poll focused on the top ranked
// order symbols and the fixed bubble chart shortcuts. The full background
// candidate set is still used by alert monitoring and backfills.
func (s *Service) marketPollSymbols() []string {
	ranked := s.backgroundSymbols()
	if len(ranked) > marketPollRankedSymbolLimit {
		ranked = ranked[:marketPollRankedSymbolLimit]
	}

	symbols := make([]string, 0, marketPollRankedSymbolLimit+len(bubbleChartShortcutSymbols))
	seen := make(map[string]struct{}, cap(symbols))
	add := func(raw string) {
		symbol := strings.ToUpper(strings.TrimSpace(raw))
		if symbol == "" {
			return
		}
		if _, ok := seen[symbol]; ok {
			return
		}
		seen[symbol] = struct{}{}
		symbols = append(symbols, symbol)
	}
	for _, symbol := range ranked {
		add(symbol)
	}
	for _, symbol := range bubbleChartShortcutSymbols {
		add(symbol)
	}
	return symbols
}
