package server

import "time"

// quantGlassConfirmation tracks reverse signals for one observed position.
// Its caller must persist the returned state and reset it when the position changes.
type quantGlassConfirmation struct {
	Count    int
	LastSlot time.Time
}

// advanceQuantGlassConfirmation counts at most one observation per slot.
// Missing slots break a consecutive sequence, but do not erase a cumulative one.
func advanceQuantGlassConfirmation(state quantGlassConfirmation, slot time.Time, reverse bool, mode string) quantGlassConfirmation {
	if !state.LastSlot.IsZero() && !slot.After(state.LastSlot) {
		return state
	}
	if mode == "consecutive" && (!reverse || (!state.LastSlot.IsZero() && slot.Sub(state.LastSlot) != 10*time.Minute)) {
		state.Count = 0
	}
	if reverse {
		state.Count++
	}
	state.LastSlot = slot
	return state
}
