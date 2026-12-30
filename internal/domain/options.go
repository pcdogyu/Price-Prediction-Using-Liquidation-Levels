package domain

import "time"

const (
	// OptionGammaRefreshSeconds is both the Deribit collection cadence and the
	// interval the options page polls on, so the served copy cannot drift.
	OptionGammaRefreshSeconds = 60
	OptionGammaRetentionDays  = 365
	OptionGammaMaxHours       = OptionGammaRetentionDays * 24
	// Keep the original API metadata for clients that use it to interpret gaps.
	// The entire window now has the same one-minute cadence.
	OptionGammaDenseHours     = OptionGammaMaxHours
	OptionGammaArchiveMinutes = OptionGammaRefreshSeconds / 60
	// OptionGammaStaleAfter marks the last successful sample as expired after two
	// collection cycles plus slack, so a normal cadence is never reported stale.
	OptionGammaStaleAfter = 2*time.Duration(OptionGammaRefreshSeconds)*time.Second + 2*time.Minute
)

const DeribitGammaMethod = "BTC 和 ETH 分别按持仓名义金额（同币种按 OI 排序）选取前 80 个未到期且有持仓的 Deribit 反向期权合约。历史数据保留采集时的口径，包括 BTC 曾合并反向和 USDC 期权的全量样本。归一化 Gamma = (CALL Gamma 之和 − PUT Gamma 之和) / 全部样本 Gamma 绝对值之和，范围 −1～1。OI 仅用于选样，不参与加权。该指标不代表美元 GEX 或做市商真实净仓。"

type OptionGammaPoint struct {
	ObservedAt        time.Time `json:"observed_at,omitzero"`
	Symbol            string    `json:"symbol"`
	Underlying        string    `json:"underlying"`
	Source            string    `json:"source"`
	Time              time.Time `json:"time"`
	Gamma             *float64  `json:"gamma"`
	CallGamma         float64   `json:"call_gamma"`
	PutGamma          float64   `json:"put_gamma"`
	Contracts         int       `json:"contracts"`
	SelectedContracts int       `json:"selected_contracts"`
	EligibleContracts int       `json:"eligible_contracts"`
	InverseContracts  int       `json:"inverse_contracts,omitempty"`
	USDCContracts     int       `json:"usdc_contracts,omitempty"`
	State             string    `json:"state"`
	SourceFrom        time.Time `json:"source_from"`
	SourceTo          time.Time `json:"source_to"`
	Warning           string    `json:"warning,omitempty"`
}

type OptionGammaSeries struct {
	Insights    *OptionInsights    `json:"insights,omitempty"`
	Symbol      string             `json:"symbol"`
	Underlying  string             `json:"underlying"`
	State       string             `json:"state"`
	Latest      *OptionGammaPoint  `json:"latest"`
	Points      []OptionGammaPoint `json:"points,omitzero"`
	LastAttempt *time.Time         `json:"last_attempt,omitempty"`
	LastError   string             `json:"last_error,omitempty"`
}

type OptionsView struct {
	Source         string              `json:"source"`
	Method         string              `json:"method"`
	From           time.Time           `json:"from"`
	To             time.Time           `json:"to"`
	Hours          int                 `json:"hours"`
	RefreshSeconds int                 `json:"refresh_seconds"`
	RetentionDays  int                 `json:"retention_days"`
	DenseHours     int                 `json:"dense_hours"`
	ArchiveMinutes int                 `json:"archive_minutes"`
	AvailableFrom  *time.Time          `json:"available_from"`
	Series         []OptionGammaSeries `json:"series,omitzero"`
}
