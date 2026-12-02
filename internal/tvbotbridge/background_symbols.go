package tvbotbridge

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/app"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

// RefreshBackgroundCandidates ranks the Binance market-wide turnover scope
// needed by all alert tenants and separately returns the bounded order-scope
// turnover set for VAL/VAH history replay, plus protected positions and orders.
func (b *Bridge) RefreshBackgroundCandidates(ctx context.Context, _ []string) (domain.BackgroundSymbolSnapshot, error) {
	if b == nil || b.Tenants == nil || b.Handler == nil {
		return domain.BackgroundSymbolSnapshot{}, errors.New("TVBot tenant manager is unavailable")
	}
	tradable, err := exchange.BinanceUSDTPerpetualSymbolSet(ctx)
	if err != nil {
		return domain.BackgroundSymbolSnapshot{}, err
	}
	records, err := b.Tenants.readOnlyTenantConfigs(ctx)
	if err != nil {
		return domain.BackgroundSymbolSnapshot{}, err
	}
	// Keep the full turnover rank available so tenants can use every supported
	// order scope, including protected pairs that rank below a tenant's limit.
	rankedRows, rankErr := exchange.BinanceTopTurnoverUSDTPerpetuals(ctx, 0)
	if rankErr != nil {
		return domain.BackgroundSymbolSnapshot{}, rankErr
	}
	scopes := make([]string, 0, len(records))
	for _, record := range records {
		scopes = append(scopes, record.Config.Trading.MarketTurnoverScope)
	}
	fallbackScope := tvbotconfig.DefaultMarketTurnoverScope
	if b.ConfigStore != nil {
		fallbackScope = b.ConfigStore.Get().Trading.MarketTurnoverScope
	}
	candidateLimit := orderScopeCandidateRankLimit(scopes, fallbackScope)
	baseRows := rankedRows
	if candidateLimit > 0 && len(baseRows) > candidateLimit {
		baseRows = baseRows[:candidateLimit]
	}
	backfillRows, err := exchange.BinanceTopTurnoverUSDTPerpetuals(ctx, orderScopeBackfillRankLimit(scopes, fallbackScope))
	if err != nil {
		return domain.BackgroundSymbolSnapshot{}, err
	}
	now := time.Now().UTC()
	snapshot := domain.BackgroundSymbolSnapshot{
		TenantCount: len(records), BaseCount: len(baseRows), RefreshedAt: now,
		TenantExceptionSymbols: make(map[string][]string, len(records)),
	}
	for _, row := range backfillRows {
		snapshot.VolumeBackfillSymbols = append(snapshot.VolumeBackfillSymbols, row.Symbol)
	}
	baseSet := make(map[string]struct{}, len(baseRows))
	for _, row := range baseRows {
		baseSet[row.Symbol] = struct{}{}
		snapshot.Symbols = append(snapshot.Symbols, domain.WatchSymbol{Symbol: row.Symbol, Rank: row.Rank, QuoteVolumeUSD: row.QuoteVolumeUSD, UpdatedAt: now})
	}

	protected := map[string]struct{}{"BTCUSDT": {}}
	protected["ETHUSDT"] = struct{}{}
	for _, record := range records {
		if !record.Exists && !strings.EqualFold(record.Username, b.Tenants.legacyOwner) {
			continue
		}
		scope, scopeErr := b.Tenants.readOnlyScope(record.Username, record.Config)
		if scopeErr != nil {
			continue
		}
		protectedServer := b.Handler.WithUserScope(scope)
		protectedRows, _ := protectedServer.ProtectedBinanceSymbols(ctx)
		tenantProtected := make([]string, 0, len(protectedRows))
		for _, symbol := range protectedRows {
			if _, ok := tradable[symbol]; ok {
				protected[symbol] = struct{}{}
				tenantProtected = append(tenantProtected, symbol)
			}
		}
		sort.Strings(tenantProtected)
		snapshot.TenantExceptionSymbols[record.Username] = tenantProtected
	}
	appendProtectedCandidates(&snapshot, rankedRows, baseSet, protected, now)
	return snapshot, nil
}

// AlertWatchPolicyForUser exposes only the user's market scope and pair
// whitelist to the liquidation alert service. It reads configuration without
// creating tenant stores or starting trading monitors.
func (b *Bridge) AlertWatchPolicyForUser(username string) (app.AlertWatchPolicy, error) {
	if b == nil || b.Tenants == nil {
		return app.AlertWatchPolicy{}, errors.New("TVBot tenant manager is unavailable")
	}
	if strings.TrimSpace(username) == "" {
		username = b.Tenants.legacyOwner
	}
	cfg, err := b.Tenants.readOnlyConfigForUser(username)
	if err != nil {
		return app.AlertWatchPolicy{}, err
	}
	return app.AlertWatchPolicy{
		MarketTurnoverLimit: tvbotconfig.MarketTurnoverScopeLimit(cfg.Trading.MarketTurnoverScope),
		MarketTurnoverScope: cfg.Trading.MarketTurnoverScope,
		CoinpairWhitelist:   append([]string(nil), cfg.Trading.CoinpairWhitelist...),
	}, nil
}

func orderScopeBackfillRankLimit(scopes []string, fallbackScope string) int {
	limit := 0
	if len(scopes) == 0 {
		scopes = []string{fallbackScope}
	}
	for _, scope := range scopes {
		current := tvbotconfig.MarketTurnoverScopeLimit(scope)
		if current <= 0 || current > app.VolumeBackfillCandidateLimitForProvider() {
			current = app.VolumeBackfillCandidateLimitForProvider()
		}
		if current > limit {
			limit = current
		}
	}
	if limit <= 0 {
		return app.VolumeBackfillCandidateLimitForProvider()
	}
	return limit
}

// orderScopeCandidateRankLimit returns the largest market scope needed by all
// tenants. A zero result means at least one tenant selected the full ranking.
func orderScopeCandidateRankLimit(scopes []string, fallbackScope string) int {
	if len(scopes) == 0 {
		scopes = []string{fallbackScope}
	}
	limit := 0
	for _, scope := range scopes {
		current := tvbotconfig.MarketTurnoverScopeLimit(scope)
		if current <= 0 {
			return 0
		}
		if current > limit {
			limit = current
		}
	}
	return limit
}

func appendProtectedCandidates(snapshot *domain.BackgroundSymbolSnapshot, rows []exchange.TopSymbol, baseSet, protected map[string]struct{}, at time.Time) {
	if snapshot == nil {
		return
	}
	protectedRows := make([]string, 0, len(protected))
	for symbol := range protected {
		if _, ok := baseSet[symbol]; ok {
			continue
		}
		protectedRows = append(protectedRows, symbol)
	}
	sort.Strings(protectedRows)
	for _, symbol := range protectedRows {
		snapshot.ExceptionSymbols = append(snapshot.ExceptionSymbols, symbol)
		row := findTopSymbol(rows, symbol)
		snapshot.Symbols = append(snapshot.Symbols, domain.WatchSymbol{Symbol: symbol, Rank: row.Rank, QuoteVolumeUSD: row.QuoteVolumeUSD, UpdatedAt: at})
	}
}

func findTopSymbol(rows []exchange.TopSymbol, symbol string) exchange.TopSymbol {
	for _, row := range rows {
		if row.Symbol == symbol {
			return row
		}
	}
	return exchange.TopSymbol{Symbol: symbol}
}

// configuredBinanceSymbols and normalizeBinanceCandidateSymbol remain shared
// by TVBot tenant configuration tests and legacy callers. Alert candidates now
// use the exchange-wide turnover ranking instead of this config-derived list.
func configuredBinanceSymbols(cfg tvbotconfig.Config) []string {
	seen := make(map[string]struct{}, len(cfg.Symbols))
	rows := make([]string, 0, len(cfg.Symbols))
	for key, metadata := range cfg.Symbols {
		candidates := []string{metadata.Coinpair, key}
		for _, raw := range candidates {
			symbol := normalizeBinanceCandidateSymbol(raw)
			if symbol == "" {
				continue
			}
			if _, ok := seen[symbol]; ok {
				continue
			}
			seen[symbol] = struct{}{}
			rows = append(rows, symbol)
			break
		}
	}
	sort.Strings(rows)
	return rows
}

func normalizeBinanceCandidateSymbol(raw string) string {
	symbol := strings.ToUpper(strings.TrimSpace(raw))
	if symbol == "" || strings.HasPrefix(symbol, "ANALYSIS:") {
		return ""
	}
	symbol = strings.TrimSuffix(symbol, "-SWAP")
	symbol = strings.ReplaceAll(symbol, "-", "")
	symbol = strings.ReplaceAll(symbol, "_", "")
	symbol = strings.ReplaceAll(symbol, "/", "")
	if symbol == "USDT" || !strings.HasSuffix(symbol, "USDT") || len(symbol) <= len("USDT") {
		return ""
	}
	for _, r := range symbol {
		if !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') {
			return ""
		}
	}
	return symbol
}
