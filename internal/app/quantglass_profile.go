package app

import (
	"context"
	"math"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// QuantGlassProfile reads a single live profile for the whole decision.
// A scheduled minute snapshot is never substituted for fresh exchange data.
func (s *Service) QuantGlassProfile(ctx context.Context, symbol string) (domain.QuantGlassProfile, error) {
	profile, err := s.quantGlassVolumeProfile(ctx, symbol)
	if err != nil {
		return domain.QuantGlassProfile{State: "unavailable"}, err
	}
	return quantGlassProfileAt(profile, time.Now().UTC()), nil
}

func quantGlassProfileAt(profile domain.VolumeProfile, at time.Time) domain.QuantGlassProfile {
	out := domain.QuantGlassProfile{State: profile.State, SessionStart: profile.SessionStart, SessionEnd: profile.SessionEnd, DataThrough: profile.DataThrough}
	if !quantGlassProfileFreshAt(profile, at) {
		if out.State == "ok" {
			out.State = "stale"
		}
		if out.State == "" {
			out.State = "unavailable"
		}
		return out
	}
	if val, vah, ok := quantGlassValueAreaFromProfile(profile, at); ok {
		out.VAL, out.VAH = &val, &vah
	}
	if poc, ok, _ := quantGlassPOCFromProfile(profile, at); ok && poc <= math.MaxFloat64 {
		out.POC = &poc
	}
	if out.VAL == nil || out.POC == nil {
		out.State = "partial"
	}
	return out
}
