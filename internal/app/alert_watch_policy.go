package app

import (
	"strings"
	"time"
	"unicode"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/alert"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// AlertWatchPolicy is the per-tenant subset of TVBot settings that controls
// which shared liquidation candidates this tenant can monitor and receive
// signals for.
type AlertWatchPolicy struct {
	MarketTurnoverLimit int
	MarketTurnoverScope string
	CoinpairWhitelist   []string
	ProtectedSymbols    []string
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
	filtered, _ := s.tenantAlertWatchSelection(tenantID, rows)
	return filtered
}

func (s *Service) tenantAlertWatchSelection(tenantID string, rows []domain.WatchSymbol) ([]domain.WatchSymbol, AlertWatchPolicy) {
	policy, err := s.alertWatchPolicyForTenant(tenantID)
	if err != nil {
		if s.log != nil {
			s.log.Warn("resolve tenant alert watch policy failed; tenant monitoring paused", "tenant", tenantID, "error", err)
		}
		return []domain.WatchSymbol{}, AlertWatchPolicy{}
	}
	snapshot := s.backgroundCandidateSnapshot()
	if snapshot.TenantExceptionSymbols != nil {
		policy.ProtectedSymbols = append([]string(nil), snapshot.TenantExceptionSymbols[tenantID]...)
	} else {
		// Older persisted snapshots only carried the aggregate exception list.
		policy.ProtectedSymbols = append([]string(nil), snapshot.ExceptionSymbols...)
	}
	return filterAlertWatchRows(rows, policy), policy
}

func filterAlertWatchRows(rows []domain.WatchSymbol, policy AlertWatchPolicy) []domain.WatchSymbol {
	protected := protectedAlertSymbols(policy.ProtectedSymbols)

	filtered := make([]domain.WatchSymbol, 0, len(rows))
	for _, row := range rows {
		_, isProtected := protected[normalizeAlertCoinpair(row.Symbol)]
		if isProtected {
			filtered = append(filtered, row)
			continue
		}
		if !alertWatchRowWithinLimit(row, policy) || !alertWatchRowMatchesWhitelist(row, policy) {
			continue
		}
		filtered = append(filtered, row)
	}
	return filtered
}

func protectedAlertSymbols(symbols []string) map[string]struct{} {
	protected := make(map[string]struct{}, len(symbols))
	for _, raw := range symbols {
		if symbol := normalizeAlertCoinpair(raw); symbol != "" {
			protected[symbol] = struct{}{}
		}
	}
	return protected
}

func alertWatchRowWithinLimit(row domain.WatchSymbol, policy AlertWatchPolicy) bool {
	return policy.MarketTurnoverLimit <= 0 || (row.Rank > 0 && row.Rank <= policy.MarketTurnoverLimit)
}

func alertWatchRowMatchesWhitelist(row domain.WatchSymbol, policy AlertWatchPolicy) bool {
	if len(policy.CoinpairWhitelist) == 0 {
		return true
	}
	symbol := normalizeAlertCoinpair(row.Symbol)
	for _, raw := range policy.CoinpairWhitelist {
		if keyword := normalizeAlertCoinpair(raw); keyword != "" && strings.Contains(symbol, keyword) {
			return true
		}
	}
	return false
}

func protectedWatchCount(rows []domain.WatchSymbol, policy AlertWatchPolicy) int {
	protected := protectedAlertSymbols(policy.ProtectedSymbols)
	count := 0
	for _, row := range rows {
		_, isProtected := protected[normalizeAlertCoinpair(row.Symbol)]
		if isProtected && (!alertWatchRowWithinLimit(row, policy) || !alertWatchRowMatchesWhitelist(row, policy)) {
			count++
		}
	}
	return count
}

func (rtm *alertRuntime) applyTenantWatch(entries []alert.WatchEntry, rows []domain.WatchSymbol, at time.Time, failure string, policy AlertWatchPolicy) {
	rtm.applyWatch(entries, rows, at, failure)
	rtm.mu.Lock()
	rtm.watchScope = policy.MarketTurnoverScope
	rtm.watchExceptionCount = protectedWatchCount(rows, policy)
	rtm.mu.Unlock()
}

func (s *Service) applyDefaultAlertWatch(rows []domain.WatchSymbol, at time.Time, failure string) {
	if s == nil || s.alerts == nil {
		return
	}
	owner := strings.TrimSpace(s.cfg.AuthUsername)
	if owner == "" {
		s.alerts.applyWatch(rowsToEntries(rows), rows, at, failure)
		return
	}
	filtered, policy := s.tenantAlertWatchSelection(owner, rows)
	s.alerts.applyTenantWatch(rowsToEntries(filtered), filtered, at, failure, policy)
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
	snapshot := s.backgroundCandidateSnapshot()
	rows := snapshot.Symbols
	at := snapshot.RefreshedAt
	s.alerts.mu.RLock()
	if len(rows) == 0 {
		rows = append([]domain.WatchSymbol(nil), s.alerts.watch...)
		at = s.alerts.watchAt
	}
	failure := s.alerts.watchErr
	s.alerts.mu.RUnlock()
	s.applyDefaultAlertWatch(rows, at, failure)
}
