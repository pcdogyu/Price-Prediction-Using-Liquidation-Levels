package app

import (
	"strings"
	"unicode"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// AlertWatchPolicy is the per-tenant subset of TVBot settings that controls
// which shared liquidation candidates this tenant can monitor and receive
// signals for.
type AlertWatchPolicy struct {
	MarketTurnoverLimit int
	CoinpairWhitelist   []string
}

// AlertWatchPolicyResolver loads a tenant's order-monitoring policy without
// creating tenant resources.
type AlertWatchPolicyResolver func(tenantID string) (AlertWatchPolicy, error)

func (s *Service) SetAlertWatchPolicyResolver(resolver AlertWatchPolicyResolver) {
	if s == nil {
		return
	}
	s.alertWatchPolicyMu.Lock()
	s.alertWatchPolicy = resolver
	s.alertWatchPolicyMu.Unlock()
}

func (s *Service) alertWatchPolicyForTenant(tenantID string) (AlertWatchPolicy, error) {
	s.alertWatchPolicyMu.RLock()
	resolver := s.alertWatchPolicy
	s.alertWatchPolicyMu.RUnlock()
	if resolver == nil {
		return AlertWatchPolicy{}, nil
	}
	return resolver(strings.TrimSpace(tenantID))
}

func (s *Service) tenantAlertWatchRows(tenantID string, rows []domain.WatchSymbol) []domain.WatchSymbol {
	policy, err := s.alertWatchPolicyForTenant(tenantID)
	if err != nil {
		if s.log != nil {
			s.log.Warn("resolve tenant alert watch policy failed; tenant monitoring paused", "tenant", tenantID, "error", err)
		}
		return []domain.WatchSymbol{}
	}
	return filterAlertWatchRows(rows, policy)
}

func filterAlertWatchRows(rows []domain.WatchSymbol, policy AlertWatchPolicy) []domain.WatchSymbol {
	keywords := make([]string, 0, len(policy.CoinpairWhitelist))
	for _, raw := range policy.CoinpairWhitelist {
		if keyword := normalizeAlertCoinpair(raw); keyword != "" {
			keywords = append(keywords, keyword)
		}
	}

	filtered := make([]domain.WatchSymbol, 0, len(rows))
	for _, row := range rows {
		if policy.MarketTurnoverLimit > 0 && (row.Rank <= 0 || row.Rank > policy.MarketTurnoverLimit) {
			continue
		}
		if len(policy.CoinpairWhitelist) > 0 {
			symbol := normalizeAlertCoinpair(row.Symbol)
			matched := false
			for _, keyword := range keywords {
				if strings.Contains(symbol, keyword) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, row)
	}
	return filtered
}

func normalizeAlertCoinpair(value string) string {
	var normalized strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(value)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			normalized.WriteRune(r)
		}
	}
	return normalized.String()
}

func (rtm *alertRuntime) shouldMonitorValueAreaSymbol(symbol string) bool {
	if rtm == nil || rtm.service == nil || !rtm.service.backgroundSymbol(symbol) {
		return false
	}
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	rtm.mu.RLock()
	defer rtm.mu.RUnlock()
	for _, row := range rtm.watch {
		if strings.EqualFold(strings.TrimSpace(row.Symbol), symbol) {
			return true
		}
	}
	return false
}

// RefreshTenantAlertWatches reapplies each existing tenant's policy to the
// current shared candidate set after the user changes its monitoring settings.
func (s *Service) RefreshTenantAlertWatches() {
	if s == nil || s.alerts == nil {
		return
	}
	s.alerts.mu.RLock()
	rows := append([]domain.WatchSymbol(nil), s.alerts.watch...)
	at, failure := s.alerts.watchAt, s.alerts.watchErr
	s.alerts.mu.RUnlock()
	s.syncTenantAlertWatches(rows, at, failure)
}
