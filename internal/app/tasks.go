package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// TriggerTask runs one supported background task immediately. The same task
// locks are used by the scheduled loops so a manual trigger cannot overlap
// the task's regular run.
func (s *Service) TriggerTask(ctx context.Context, id string) error {
	if s == nil {
		return errors.New("application service is not configured")
	}
	switch id {
	case "market-poll":
		return s.poll(ctx)
	case "market-info":
		return s.runMarketInfoCycle(ctx)
	case "deribit-gamma":
		interval := time.Duration(domain.OptionGammaRefreshSeconds) * time.Second
		return s.collectDeribitGamma(ctx, time.Now().UTC().Truncate(interval))
	case "volume-archive":
		return s.importVolumeArchives(ctx)
	case "daily-maintenance":
		return s.runDailyMaintenance(ctx)
	default:
		return fmt.Errorf("unsupported service task %q", id)
	}
}

func (s *Service) withTaskRun(ctx context.Context, id string, run func() error) error {
	s.taskRunMu.Lock()
	if s.taskRunLocks == nil {
		s.taskRunLocks = make(map[string]chan struct{})
	}
	lock := s.taskRunLocks[id]
	if lock == nil {
		lock = make(chan struct{}, 1)
		s.taskRunLocks[id] = lock
	}
	s.taskRunMu.Unlock()

	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
		return run()
	case <-ctx.Done():
		return ctx.Err()
	}
}
