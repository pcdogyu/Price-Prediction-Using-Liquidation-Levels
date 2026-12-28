package tvbotbridge

import (
	"context"
	"slices"
	"strings"

	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

// QuantGlassVolumeSymbols keeps collecting for explicitly configured pairs
// even when orders are paused. Do not substitute the settings page's default
// symbol for accounts without a saved selection.
func (b *Bridge) QuantGlassVolumeSymbols(ctx context.Context) ([]string, error) {
	accounts, err := b.Tenants.readOnlyTenantConfigs(ctx)
	if err != nil {
		return nil, err
	}
	var symbols []string
	for _, account := range accounts {
		symbol := strings.ToUpper(strings.TrimSpace(account.Config.Trading.QuantGlass.Symbol))
		if account.Exists && tvbotconfig.ValidQuantGlassSymbol(symbol) && !slices.Contains(symbols, symbol) {
			symbols = append(symbols, symbol)
		}
	}
	slices.Sort(symbols)
	return symbols, nil
}
