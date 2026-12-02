package domain

import "time"

// BackgroundSymbolSnapshot is the atomically applied Binance candidate set
// assembled from the active TVBot tenant configurations. Symbols contains the
// ranked base set followed by protected exceptions such as open positions.
// Only non-sensitive ranking metadata is persisted.
type BackgroundSymbolSnapshot struct {
	Symbols               []WatchSymbol `json:"symbols"`
	VolumeBackfillSymbols []string      `json:"volume_backfill_symbols,omitempty"`
	TenantCount           int           `json:"tenant_count"`
	BaseCount             int           `json:"base_count"`
	ExceptionSymbols      []string      `json:"exception_symbols,omitempty"`
	// TenantExceptionSymbols is kept in memory only so each alert tenant can
	// retain its own positions and pending orders without persisting account IDs.
	TenantExceptionSymbols map[string][]string `json:"-"`
	RefreshedAt            time.Time           `json:"refreshed_at"`
}
