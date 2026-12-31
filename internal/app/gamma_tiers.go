package app

import (
	"context"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
)

// Offset from the live strategy sampler. A failed asset retries within its
// original slot only. Never label a new snapshot with an earlier minute.
func (s *Service) gammaTierLoop(ctx context.Context, asset string, offset time.Duration) {
	client := exchange.NewDeribitClient()
	key := "deribit_tiers_" + asset
	for ctx.Err() == nil {
		now := time.Now().UTC()
		slot := now.Truncate(time.Minute)
		if now.After(slot.Add(offset)) {
			slot = slot.Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(slot.Add(offset))):
		}
		deadline := slot.Add(57 * time.Second)
		cc, cancel := context.WithDeadline(ctx, deadline)
		var err error
		for attempt := 0; attempt < 2; attempt++ {
			p, e := client.TierMinute(cc, asset, slot)
			err = e
			if err == nil {
				err = s.store.SaveGammaTiers(cc, p)
			}
			if err == nil || attempt == 1 || time.Until(deadline) < 12*time.Second {
				break
			}
			select {
			case <-cc.Done():
			case <-time.After(2 * time.Second):
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.health.Fail(key, err)
			s.log.Warn("Deribit tier minute failed", "symbol", asset, "slot", slot, "error", err)
		} else {
			s.health.Touch(key, 1)
		}
	}
}
