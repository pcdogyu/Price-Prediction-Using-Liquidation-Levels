package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

const BackgroundCandidateLimit = 50
const VolumeBackfillCandidateLimit = 50
const maxBackgroundCandidateSnapshotSymbols = 10000

const backgroundCandidateLimit = BackgroundCandidateLimit

// BackgroundCandidateLimitForProvider exposes the legacy bootstrap candidate
// cap to packages that still need the small fallback set.
func BackgroundCandidateLimitForProvider() int { return BackgroundCandidateLimit }

// VolumeBackfillCandidateLimitForProvider bounds historical trade replay even
// when a tenant allows orders across hundreds of turnover-ranked symbols.
func VolumeBackfillCandidateLimitForProvider() int { return VolumeBackfillCandidateLimit }

// BackgroundCandidateProvider builds the next candidate set from the
// application-configured symbol universe. Implementations must not expose
// credentials.
type BackgroundCandidateProvider interface {
	RefreshBackgroundCandidates(context.Context, []string) (domain.BackgroundSymbolSnapshot, error)
}

var backgroundCandidateLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func (s *Service) SetBackgroundCandidateProvider(provider BackgroundCandidateProvider) {
	if s == nil {
		return
	}
	s.candidateMu.Lock()
	s.candidateProvider = provider
	s.candidateMu.Unlock()
}

// RequestBackgroundCandidateRefresh refreshes order-scope ranks immediately
// after a user changes the configured turnover limit.
func (s *Service) RequestBackgroundCandidateRefresh() {
	if s == nil || s.candidateRefreshWake == nil {
		return
	}
	select {
	case s.candidateRefreshWake <- struct{}{}:
	default:
	}
}

func (s *Service) loadBackgroundCandidateSnapshot(ctx context.Context) {
	fallback := s.fallbackBackgroundCandidateSnapshot()
	snapshot, found, err := s.store.LoadBackgroundSymbolSnapshot(ctx)
	if err != nil {
		s.log.Warn("load background symbol snapshot failed", "error", err)
		s.applyBackgroundCandidateSnapshot(fallback, false)
		s.setBackgroundCandidateError("读取候选币对快照失败，等待成交额排行刷新：" + err.Error())
	} else if found && validBackgroundCandidateSnapshot(snapshot) {
		s.applyBackgroundCandidateSnapshot(snapshot, false)
		s.log.Info("background symbol snapshot loaded", "symbols", len(snapshot.Symbols), "refreshed_at", snapshot.RefreshedAt)
		return
	} else {
		s.applyBackgroundCandidateSnapshot(fallback, false)
		s.setBackgroundCandidateError("等待首次成交额排行刷新")
	}
	s.log.Info("using fallback background symbols until initial candidate refresh", "symbols", len(fallback.Symbols))
}

func (s *Service) fallbackBackgroundCandidateSnapshot() domain.BackgroundSymbolSnapshot {
	seen := make(map[string]struct{})
	rows := make([]domain.WatchSymbol, 0)
	add := func(raw string, limited bool) {
		symbol := strings.ToUpper(strings.TrimSpace(raw))
		if symbol == "" || !strings.HasSuffix(symbol, "USDT") || symbol == "USDT" {
			return
		}
		if limited && len(rows) >= backgroundCandidateLimit {
			return
		}
		if _, ok := seen[symbol]; ok {
			return
		}
		seen[symbol] = struct{}{}
		rows = append(rows, domain.WatchSymbol{Symbol: symbol, Rank: len(rows) + 1})
	}
	configured := s.cfg.Symbols
	if len(configured) == 0 {
		configured = s.cfg.BootstrapSymbols
	}
	for _, symbol := range configured {
		add(symbol, true)
	}
	baseCount := len(rows)
	add("BTCUSDT", false)
	add("ETHUSDT", false)
	return domain.BackgroundSymbolSnapshot{Symbols: rows, BaseCount: baseCount, ExceptionSymbols: []string{"BTCUSDT", "ETHUSDT"}}
}

func validBackgroundCandidateSnapshot(snapshot domain.BackgroundSymbolSnapshot) bool {
	if len(snapshot.Symbols) == 0 || len(snapshot.Symbols) > maxBackgroundCandidateSnapshotSymbols {
		return false
	}
	seen := make(map[string]struct{}, len(snapshot.Symbols))
	for _, row := range snapshot.Symbols {
		symbol := strings.ToUpper(strings.TrimSpace(row.Symbol))
		if symbol == "" || !strings.HasSuffix(symbol, "USDT") || symbol == "USDT" {
			return false
		}
		if _, ok := seen[symbol]; ok {
			return false
		}
		seen[symbol] = struct{}{}
	}
	if len(snapshot.VolumeBackfillSymbols) > VolumeBackfillCandidateLimit {
		return false
	}
	backfillSeen := make(map[string]struct{}, len(snapshot.VolumeBackfillSymbols))
	for _, raw := range snapshot.VolumeBackfillSymbols {
		symbol := strings.ToUpper(strings.TrimSpace(raw))
		if symbol == "" || !strings.HasSuffix(symbol, "USDT") || symbol == "USDT" {
			return false
		}
		if _, ok := backfillSeen[symbol]; ok {
			return false
		}
		backfillSeen[symbol] = struct{}{}
	}
	return true
}

func (s *Service) applyBackgroundCandidateSnapshot(snapshot domain.BackgroundSymbolSnapshot, persist bool) {
	if !validBackgroundCandidateSnapshot(snapshot) {
		return
	}
	copySnapshot := snapshot
	copySnapshot.Symbols = append([]domain.WatchSymbol(nil), snapshot.Symbols...)
	copySnapshot.VolumeBackfillSymbols = append([]string(nil), snapshot.VolumeBackfillSymbols...)
	copySnapshot.ExceptionSymbols = append([]string(nil), snapshot.ExceptionSymbols...)
	if snapshot.TenantExceptionSymbols != nil {
		copySnapshot.TenantExceptionSymbols = make(map[string][]string, len(snapshot.TenantExceptionSymbols))
		for tenantID, symbols := range snapshot.TenantExceptionSymbols {
			copySnapshot.TenantExceptionSymbols[tenantID] = append([]string(nil), symbols...)
		}
	}
	for i := range copySnapshot.Symbols {
		copySnapshot.Symbols[i].Symbol = strings.ToUpper(strings.TrimSpace(copySnapshot.Symbols[i].Symbol))
		copySnapshot.Symbols[i].UpdatedAt = copySnapshot.RefreshedAt
	}
	for i, symbol := range copySnapshot.VolumeBackfillSymbols {
		copySnapshot.VolumeBackfillSymbols[i] = strings.ToUpper(strings.TrimSpace(symbol))
	}
	s.candidateMu.Lock()
	s.candidateSnapshot = copySnapshot
	s.candidates = make([]string, 0, len(copySnapshot.Symbols))
	for _, row := range copySnapshot.Symbols {
		s.candidates = append(s.candidates, row.Symbol)
	}
	updates := s.candidateUpdates
	current := append([]string(nil), s.candidates...)
	s.candidateMu.Unlock()
	if persist {
		if err := s.store.SaveBackgroundSymbolSnapshot(context.Background(), copySnapshot); err != nil {
			s.log.Warn("save background symbol snapshot failed", "error", err)
		}
		if len(copySnapshot.VolumeBackfillSymbols) > 0 {
			s.enqueueRankedVolumeBackfills(copySnapshot.VolumeBackfillSymbols)
		}
	}
	if updates != nil {
		select {
		case updates <- current:
		default:
			select {
			case <-updates:
			default:
			}
			select {
			case updates <- current:
			default:
			}
		}
	}
	// Keep the alert watch list live in the resident aggregate-trade feed. The
	// collector changes subscriptions without rebuilding existing connections.
	s.registerVolumeStreamSymbols(current)
	s.registerVolumeSymbols(copySnapshot.VolumeBackfillSymbols)
	s.updateMarketCollectorAggregateSymbols()
	if s.alerts != nil {
		rows := append([]domain.WatchSymbol(nil), copySnapshot.Symbols...)
		s.applyDefaultAlertWatch(rows, copySnapshot.RefreshedAt, "")
	}
	s.log.Info("background symbols applied", "symbols", len(copySnapshot.Symbols), "base", copySnapshot.BaseCount, "exceptions", len(copySnapshot.ExceptionSymbols), "tenants", copySnapshot.TenantCount)
}

func (s *Service) enqueueRankedVolumeBackfills(symbols []string) {
	if s == nil || len(symbols) == 0 {
		return
	}
	s.volumeMu.Lock()
	ctx := s.volumeContext
	s.volumeMu.Unlock()
	if ctx == nil {
		return
	}
	go func() {
		for _, symbol := range symbols {
			for ctx.Err() == nil {
				// Leave the priority queue available for on-demand requests.
				err := s.ensureVolumeProfile(ctx, symbol, volumeBackfillOptions{refreshStale: true})
				if err == nil {
					break
				}
				if !errors.Is(err, errVolumeBackfillQueueFull) {
					if s.log != nil {
						s.log.Warn("ranked volume profile backfill enqueue failed", "symbol", symbol, "error", err)
					}
					break
				}
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
				case <-timer.C:
				}
			}
		}
	}()
}

// setBackgroundCandidateError preserves the active watch list while making a
// failed or not-yet-completed ranking refresh visible to every alert runtime.
func (s *Service) setBackgroundCandidateError(message string) {
	if s == nil {
		return
	}
	s.alertTenantsMu.Lock()
	runtimes := make([]*alertRuntime, 0, len(s.alertTenants)+1)
	if s.alerts != nil {
		runtimes = append(runtimes, s.alerts)
	}
	for _, rtm := range s.alertTenants {
		if rtm != nil && rtm != s.alerts {
			runtimes = append(runtimes, rtm)
		}
	}
	s.alertTenantsMu.Unlock()
	for _, rtm := range runtimes {
		rtm.mu.Lock()
		rtm.watchErr = strings.TrimSpace(message)
		rtm.mu.Unlock()
	}
}

func (s *Service) backgroundSymbols() []string {
	s.candidateMu.RLock()
	current := append([]string(nil), s.candidates...)
	s.candidateMu.RUnlock()
	if len(current) > 0 {
		return current
	}
	fallback := s.fallbackBackgroundCandidateSnapshot()
	if len(fallback.Symbols) > 0 {
		current = make([]string, 0, len(fallback.Symbols))
		for _, row := range fallback.Symbols {
			current = append(current, row.Symbol)
		}
		return current
	}
	return []string{"BTCUSDT", "ETHUSDT"}
}

func (s *Service) backgroundCandidateSnapshot() domain.BackgroundSymbolSnapshot {
	s.candidateMu.RLock()
	defer s.candidateMu.RUnlock()
	snapshot := s.candidateSnapshot
	snapshot.Symbols = append([]domain.WatchSymbol(nil), snapshot.Symbols...)
	snapshot.VolumeBackfillSymbols = append([]string(nil), snapshot.VolumeBackfillSymbols...)
	snapshot.ExceptionSymbols = append([]string(nil), snapshot.ExceptionSymbols...)
	if snapshot.TenantExceptionSymbols != nil {
		snapshot.TenantExceptionSymbols = make(map[string][]string, len(snapshot.TenantExceptionSymbols))
		for tenantID, symbols := range s.candidateSnapshot.TenantExceptionSymbols {
			snapshot.TenantExceptionSymbols[tenantID] = append([]string(nil), symbols...)
		}
	}
	return snapshot
}

func (s *Service) backgroundCandidateRefreshLoop(ctx context.Context) {
	// Refresh immediately after startup. Waiting for the next daily boundary
	// leaves the alert page on the small bootstrap list after every restart.
	s.refreshBackgroundCandidates(ctx)
	for {
		next := nextBackgroundCandidateRefresh(time.Now())
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			s.refreshBackgroundCandidates(ctx)
		case <-s.candidateRefreshWake:
			timer.Stop()
			s.refreshBackgroundCandidates(ctx)
		}
	}
}

func nextBackgroundCandidateRefresh(now time.Time) time.Time {
	local := now.In(backgroundCandidateLocation)
	next := time.Date(local.Year(), local.Month(), local.Day(), 7, 50, 0, 0, backgroundCandidateLocation)
	if !next.After(local) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func (s *Service) refreshBackgroundCandidates(ctx context.Context) {
	s.candidateMu.RLock()
	provider := s.candidateProvider
	s.candidateMu.RUnlock()
	if provider == nil {
		s.setBackgroundCandidateError("候选币对排行提供器不可用")
		return
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	configured := append([]string(nil), s.cfg.Symbols...)
	snapshot, err := provider.RefreshBackgroundCandidates(refreshCtx, configured)
	if err != nil {
		s.log.Warn("background symbol refresh failed; keeping previous snapshot", "error", err)
		s.setBackgroundCandidateError("成交额排行刷新失败，保留当前监控：" + err.Error())
		return
	}
	if snapshot.RefreshedAt.IsZero() {
		snapshot.RefreshedAt = time.Now().UTC()
	}
	if !validBackgroundCandidateSnapshot(snapshot) {
		s.log.Warn("background symbol refresh returned invalid snapshot", "symbols", len(snapshot.Symbols))
		s.setBackgroundCandidateError("成交额排行返回了无效候选列表")
		return
	}
	s.applyBackgroundCandidateSnapshot(snapshot, true)
	// Newly selected symbols may not have the current history window yet. Run
	// the same gap-aware backfill used at startup against the captured set so a
	// later candidate refresh cannot change the work midway through the pass.
	symbols := s.bootstrapSymbols()
	go func() {
		complete := s.backfillSymbols(ctx, symbols)
		s.mu.Lock()
		s.backfillDone = complete
		s.mu.Unlock()
	}()
}

func (s *Service) candidateWatchRows() []domain.WatchSymbol {
	snapshot := s.backgroundCandidateSnapshot()
	if len(snapshot.Symbols) > 0 {
		return snapshot.Symbols
	}
	return nil
}

func backgroundCandidateCount(snapshot domain.BackgroundSymbolSnapshot) (int, int) {
	base := snapshot.BaseCount
	if base <= 0 || base > len(snapshot.Symbols) {
		base = len(snapshot.Symbols)
	}
	return base, len(snapshot.Symbols) - base
}
