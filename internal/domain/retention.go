package domain

import "time"

// Retention knobs shared by the daily maintenance window. Per-feature windows
// live with their own feature constants; these describe the on-disk leftovers
// that would otherwise grow without bound.
const (
	// VolumeProfileSnapshotRetentionDays applies to VAL, VAH and POC at both
	// sampling intervals, independently of the general market history window.
	VolumeProfileSnapshotRetentionDays = 365
	// BookSnapshotRetentionDays keeps raw order-book depth long enough for
	// short-term wall analysis without allowing the high-volume table to grow
	// indefinitely.
	BookSnapshotRetentionDays = 3
	// WallEventRetentionDays keeps the derived wall lifecycle history compact;
	// the full depth snapshots have a separate retention window above.
	WallEventRetentionDays = 1
	// TradeMonitorEventRetentionDays keeps the execution-monitor audit trail
	// available for operational investigation without allowing it to grow
	// without bound.
	TradeMonitorEventRetentionDays = 30
	// AnalysisCacheRetentionDays keeps stale fallback results available for a
	// bounded period while removing cache payloads that can no longer be useful.
	AnalysisCacheRetentionDays = 30
	// CoinGlassCaptureRetention bounds the SQLite history by capture time.
	CoinGlassCaptureRetention = 90 * 24 * time.Hour
	// DatabaseCompactMinimumFreeBytes is how much freed space retention must
	// accumulate before the maintenance window rewrites the database to reclaim it.
	DatabaseCompactMinimumFreeBytes int64 = 512 << 20
)
