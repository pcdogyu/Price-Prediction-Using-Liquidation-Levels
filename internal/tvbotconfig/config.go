package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

const (
	EnvDemo = "demo"
	EnvLive = "live"

	DefaultDailyCloseTime = "06:00"

	MarginIsolated = "isolated"
	MarginCross    = "cross"

	PositionNet       = "net"
	PositionLongShort = "long_short"

	MarketTurnoverScopeTop5   = "top5"
	MarketTurnoverScopeTop10  = "top10"
	MarketTurnoverScopeTop20  = "top20"
	MarketTurnoverScopeTop50  = "top50"
	MarketTurnoverScopeTop100 = "top100"
	MarketTurnoverScopeTop200 = "top200"
	MarketTurnoverScopeTop500 = "top500"
	MarketTurnoverScopeAll    = "all"

	DefaultMarketTurnoverScope = MarketTurnoverScopeTop100

	GammaNegativePolicyIgnore      = "ignore"
	GammaNegativePolicyPassthrough = "passthrough"
	GammaNegativePolicyAdaptive    = "adaptive"
	// GammaNegativePolicyFlip is retained as a read-compatibility alias for
	// configurations written before option 3 became adaptive.
	GammaNegativePolicyFlip = "flip"

	DefaultGammaFlipNearPct        = 1.0
	DefaultGammaFlipConfirmSamples = 2
)

type Config struct {
	Server       ServerConfig            `json:"server"`
	DataFile     string                  `json:"data_file"`
	DatabaseFile string                  `json:"database_file"`
	Trading      TradingConfig           `json:"trading"`
	Symbols      map[string]SymbolConfig `json:"symbols"`
	UI           UIConfig                `json:"ui"`
}

type ServerConfig struct {
	Addr string `json:"addr"`
}

type TradingConfig struct {
	Env string `json:"env"`
	// Target* is the per-tenant primary trading destination used by liquidation
	// alert webhooks and all tenant trading/monitoring paths. It is intentionally
	// independent from the process-wide default webhook environment so one
	// user's API-key selection cannot route another user's orders.
	TargetExchange          string   `json:"target_exchange,omitempty"`
	TargetAPIID             string   `json:"target_api_id,omitempty"`
	TargetTradeEnv          string   `json:"target_trade_env,omitempty"`
	AllowLiveTrading        bool     `json:"allow_live_trading"`
	BaseURL                 string   `json:"base_url"`
	BinanceBaseURL          string   `json:"binance_base_url"`
	BinanceDemoBaseURL      string   `json:"binance_demo_base_url"`
	GateBaseURL             string   `json:"gate_base_url"`
	GateDemoBaseURL         string   `json:"gate_demo_base_url"`
	DefaultMarginMode       string   `json:"default_margin_mode"`
	PositionMode            string   `json:"position_mode"`
	MarketTurnoverScope     string   `json:"market_turnover_scope"`
	GammaNegativePolicy     string   `json:"gamma_negative_policy"`
	GammaFlipGuardEnabled   bool     `json:"gamma_flip_guard_enabled"`
	GammaFlipNearPct        float64  `json:"gamma_flip_near_pct"`
	GammaFlipConfirmSamples int      `json:"gamma_flip_confirm_samples"`
	SignalTTLSeconds        int      `json:"signal_ttl_seconds"`
	IgnoredCoinpair         string   `json:"ignored_coinpair"`
	IgnoredCoinpairs        []string `json:"ignored_coinpairs"`
	CoinpairWhitelist       []string `json:"coinpair_whitelist"`
	OrderAmountUSDT         float64  `json:"order_amount_usdt"`
	OrderAmountMode         string   `json:"order_amount_mode"`
	OrderAmountPct          float64  `json:"order_amount_pct"`
	MaxOpenCoinpairs        int      `json:"max_open_coinpairs"`
	Leverage                int      `json:"leverage"`
	OrderType               string   `json:"order_type"`
	RiskType                string   `json:"risk_type"`
	// ProtectionOrdersEnabled is the single policy switch for exchange-side
	// TP/SL/trailing orders. It is disabled by default; legacy risk fields remain
	// readable but cannot create protection while this switch is false.
	ProtectionOrdersEnabled   bool                         `json:"protection_orders_enabled"`
	TakeProfitPct             float64                      `json:"take_profit_pct"`
	StopLossPct               float64                      `json:"stop_loss_pct"`
	TrailingPct               float64                      `json:"trailing_pct"`
	LongLimitPriceMultiplier  float64                      `json:"long_limit_price_multiplier"`
	ShortLimitPriceMultiplier float64                      `json:"short_limit_price_multiplier"`
	LayeredOrder              trading.LayeredOrderSettings `json:"layered_order"`
	PyramidOrder              trading.PyramidOrderSettings `json:"pyramid_order"`
	LossCooldown              LossCooldownConfig           `json:"loss_cooldown"`
	FillMonitor               FillMonitorConfig            `json:"fill_monitor"`
	AutoReentry               AutoReentryConfig            `json:"auto_reentry"`
	PositionMonitor           PositionMonitorConfig        `json:"position_monitor"`
	QuantGlass                QuantGlassConfig             `json:"quantglass"`
}

// QuantGlassConfig controls one Binance USDⓈ-M pair per tenant. NotionalUSD
// sizes opening orders; zero uses the exchange minimum, rounded up to the
// market lot step. Reverse signals close the full opposing position.
type QuantGlassConfig struct {
	Symbol                    string  `json:"symbol"`
	OpenEnabled               bool    `json:"open_enabled"`
	CloseEnabled              bool    `json:"close_enabled"`
	NotionalUSD               float64 `json:"notional_usd"`
	Leverage                  int     `json:"leverage"`
	CloseCooldownMinutes      *int    `json:"close_cooldown_minutes,omitempty"`
	ConfirmationMode          string  `json:"confirmation_mode"`
	MinCloseImbalancePercent  int     `json:"min_close_imbalance_percent"`
	CloseDelayMinutes         int     `json:"close_delay_minutes"`
	ConfirmationCount         int     `json:"confirmation_count"`
	EntryIntervalMinutes      int     `json:"entry_interval_minutes"`
	LongAddDeviationPct       float64 `json:"long_add_deviation_pct"`
	ShortAddDeviationPct      float64 `json:"short_add_deviation_pct"`
	MaxEntries                int     `json:"max_entries"`
	ConfirmationRevision      int64   `json:"confirmation_revision"`
	EntryConfirmationCount    int     `json:"entry_confirmation_count"`
	EntryConfirmationRevision int64   `json:"entry_confirmation_revision"`
}

// Zero values represent settings saved before price-based additions existed.
func (q QuantGlassConfig) EffectiveLongAddDeviationPct() float64 {
	if q.LongAddDeviationPct == 0 {
		return 1
	}
	return q.LongAddDeviationPct
}
func (q QuantGlassConfig) EffectiveShortAddDeviationPct() float64 {
	if q.ShortAddDeviationPct == 0 {
		return 1
	}
	return q.ShortAddDeviationPct
}
func (q QuantGlassConfig) ValidAddDeviations() bool {
	for _, value := range []float64{q.EffectiveLongAddDeviationPct(), q.EffectiveShortAddDeviationPct()} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0.01 || value > 99 {
			return false
		}
	}
	return true
}

func (q QuantGlassConfig) EffectiveCloseCooldownMinutes() int {
	if q.CloseCooldownMinutes == nil {
		return 60
	}
	return *q.CloseCooldownMinutes
}

func (q QuantGlassConfig) Equal(other QuantGlassConfig) bool {
	if q.EffectiveCloseCooldownMinutes() != other.EffectiveCloseCooldownMinutes() {
		return false
	}
	q.CloseCooldownMinutes = nil
	other.CloseCooldownMinutes = nil
	return q == other
}

// ValidQuantGlassSymbol lists the Binance perpetual pairs supported by the strategy.
func ValidQuantGlassSymbol(symbol string) bool {
	switch symbol {
	case "BTCUSDT", "ETHUSDT", "SOLUSDT":
		return true
	default:
		return false
	}
}

// Effective values preserve the behavior of configurations saved before these
// settings existed: one reverse signal, no entry delay, and six total entries.
func (q QuantGlassConfig) EffectiveConfirmationCount() int {
	if q.ConfirmationCount == 0 {
		return 1
	}
	return q.ConfirmationCount
}

func (q QuantGlassConfig) EffectiveCloseImbalancePercent() int {
	if q.MinCloseImbalancePercent == 0 {
		return 15
	}
	return q.MinCloseImbalancePercent
}

func (q QuantGlassConfig) ValidCloseFilters() bool {
	pct := q.EffectiveCloseImbalancePercent()
	return pct >= 15 && pct <= 99 && q.CloseDelayMinutes >= 0 && q.CloseDelayMinutes <= 10080
}

func (q QuantGlassConfig) EffectiveConfirmationMode() string {
	if q.ConfirmationMode == "" {
		return "consecutive"
	}
	return q.ConfirmationMode
}

func (q QuantGlassConfig) EffectiveMaxEntries() int {
	if q.MaxEntries == 0 {
		return 6
	}
	return q.MaxEntries
}

func (q QuantGlassConfig) EffectiveEntryConfirmationCount() int {
	if q.EntryConfirmationCount == 0 {
		return 1
	}
	return q.EntryConfirmationCount
}

// LossCooldownConfig controls the automatic block applied after a confirmed
// losing exit. The two scopes are independent: Enabled blocks the losing
// coinpair and GlobalEnabled blocks every coinpair. It is separate from
// auto_reentry, whose cooldown only governs the reentry lifecycle.
type LossCooldownConfig struct {
	Enabled       bool `json:"enabled"`
	GlobalEnabled bool `json:"global_enabled"`
	CoinpairHours int  `json:"coinpair_hours"`
	GlobalHours   int  `json:"global_hours"`
	// Hours is retained as a compatibility alias for older clients and config
	// files. New code must use the scope-specific fields above.
	Hours int `json:"hours,omitempty"`
}

// UnmarshalJSON migrates the original shared hours setting to both scopes
// when loading a pre-split configuration. Explicit scope-specific values take
// precedence when both old and new fields are present.
func (c *LossCooldownConfig) UnmarshalJSON(data []byte) error {
	type lossCooldownFields struct {
		Enabled       *bool `json:"enabled"`
		GlobalEnabled *bool `json:"global_enabled"`
		CoinpairHours *int  `json:"coinpair_hours"`
		GlobalHours   *int  `json:"global_hours"`
		Hours         *int  `json:"hours"`
	}
	var fields lossCooldownFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields.Enabled != nil {
		c.Enabled = *fields.Enabled
	}
	if fields.GlobalEnabled != nil {
		c.GlobalEnabled = *fields.GlobalEnabled
	}
	if fields.CoinpairHours != nil {
		c.CoinpairHours = *fields.CoinpairHours
	}
	if fields.GlobalHours != nil {
		c.GlobalHours = *fields.GlobalHours
	}
	if fields.Hours != nil {
		c.Hours = *fields.Hours
		if fields.CoinpairHours == nil {
			c.CoinpairHours = *fields.Hours
		}
		if fields.GlobalHours == nil {
			c.GlobalHours = *fields.Hours
		}
	}
	return nil
}

type FillMonitorConfig struct {
	Enabled             bool     `json:"enabled"`
	PollIntervalSeconds int      `json:"poll_interval_seconds"`
	LookbackHours       int      `json:"lookback_hours"`
	Exchanges           []string `json:"exchange"`
}

type AutoReentryConfig struct {
	Enabled                bool    `json:"enabled"`
	MaxReentries           int     `json:"max_reentries"`
	ReentryAmountPct       float64 `json:"reentry_amount_pct"`
	CooldownAfterStopHours int     `json:"cooldown_after_stop_hours"`
	OnlyBotOrders          bool    `json:"only_bot_orders"`
}

type PositionMonitorConfig struct {
	Enabled bool `json:"enabled"`
	// Legacy exchange flags remain decodable for old configuration files. The
	// runtime scanner now uses the tenant's active account per environment.
	OKXEnabled                bool    `json:"okx_enabled"`
	BinanceEnabled            bool    `json:"binance_enabled"`
	GateEnabled               bool    `json:"gate_enabled"`
	PollIntervalSeconds       int     `json:"poll_interval_seconds"`
	TakeProfitPct             float64 `json:"take_profit_pct"`
	StopLossPct               float64 `json:"stop_loss_pct"`
	MinHoldingMinutes         int     `json:"min_holding_minutes"`
	StopLossMinHoldingMinutes int     `json:"stop_loss_min_holding_minutes"`
	LowMarginCloseEnabled     bool    `json:"low_margin_close_enabled"`
	LowMarginThresholdUSDT    float64 `json:"low_margin_threshold_usdt"`
	LowMarginHoldingHours     int     `json:"low_margin_holding_hours"`
	DailyCloseEnabled         bool    `json:"daily_close_enabled"`
	DailyCloseTime            string  `json:"daily_close_time"`
}

const MinimumStopLossHoldingMinutes = 30

const MinimumAutomaticHoldingMinutes = 15

type SymbolConfig struct {
	Coinpair string  `json:"coinpair"`
	InstID   string  `json:"inst_id"`
	CtVal    float64 `json:"ct_val"`
	TickSz   float64 `json:"tick_sz,omitempty"`
	LotSz    float64 `json:"lot_sz"`
	MinSz    float64 `json:"min_sz"`
}

type UIConfig struct {
	DefaultTab        string             `json:"default_tab"`
	MenuItems         []MenuItemConfig   `json:"menu_items"`
	TableColumns      TableColumnsConfig `json:"table_columns"`
	PositionOpenModes map[string]string  `json:"position_open_modes,omitempty"`
}

var DefaultAnalysisRecordsColumns = []string{"time", "symbol", "side", "entry", "exit", "quantity", "margin", "position_amount", "pnl", "pnl_ratio", "fee"}

type TableColumnsConfig struct {
	AnalysisRecords []string `json:"analysis_records"`
	Positions       []string `json:"positions"`
	PendingOrders   []string `json:"pending_orders"`
	Symbols         []string `json:"symbols"`
}

type MenuItemConfig struct {
	Tab    string `json:"tab"`
	Hidden bool   `json:"hidden"`
	Label  string `json:"label,omitempty"`
}

const (
	DefaultHomeTab  = "dashboard"
	MenuSettingsTab = "menuSettings"
)

var DefaultMenuTabs = []string{
	"dashboard",
	"positions",
	"analysis",
	"historyOrders",
	"stopLossAnalysis",
	"symbols",
	"config",
	"apiKeys",
	"orderSettings",
	"template",
	"orders",
	"tradeMonitor",
	MenuSettingsTab,
	"upgrade",
}

var DefaultPositionTableColumns = []string{
	"exchange",
	"symbol",
	"side",
	"strategy",
	"entry_adx",
	"size",
	"avg_price",
	"margin",
	"leverage",
	"position_amount",
	"mark_price",
	"upl",
	"return_rate",
	"entry_time",
	"holding_time",
	"actions",
}

var DefaultPendingOrderTableColumns = []string{
	"exchange",
	"time",
	"symbol",
	"side",
	"position_side",
	"type",
	"price",
	"mid_price",
	"size",
	"margin",
	"filled",
	"pending_age",
	"state",
	"actions",
}

var DefaultSymbolTableColumns = []string{
	"env",
	"symbol",
	"configured",
	"state",
	"base_quote",
	"settle",
	"ct_val",
	"min_size",
	"lot_size",
	"leverage",
	"turnover",
}

var defaultMenuLabels = map[string]string{
	"dashboard":        "资金",
	"positions":        "持仓",
	"analysis":         "订单分析",
	"historyOrders":    "历史订单",
	"stopLossAnalysis": "止盈止损分析",
	"symbols":          "币对配置",
	"config":           "订单配置",
	"apiKeys":          "API Key",
	"orderSettings":    "下单设置",
	"template":         "告警模板",
	"orders":           "订单",
	"tradeMonitor":     "成交监听",
	MenuSettingsTab:    "菜单设置",
	"upgrade":          "升级",
}

func Default() Config {
	return Config{
		Server:       ServerConfig{Addr: ":8080"},
		DataFile:     "data/orders.json",
		DatabaseFile: "data/tvbot.db",
		Trading: TradingConfig{
			Env:                       EnvDemo,
			AllowLiveTrading:          false,
			BaseURL:                   "https://www.okx.com",
			BinanceBaseURL:            "https://fapi.binance.com",
			BinanceDemoBaseURL:        "https://demo-fapi.binance.com",
			GateBaseURL:               "https://api.gateio.ws",
			GateDemoBaseURL:           "https://api-testnet.gateapi.io",
			DefaultMarginMode:         MarginIsolated,
			PositionMode:              PositionNet,
			MarketTurnoverScope:       DefaultMarketTurnoverScope,
			GammaNegativePolicy:       GammaNegativePolicyIgnore,
			GammaFlipGuardEnabled:     true,
			GammaFlipNearPct:          DefaultGammaFlipNearPct,
			GammaFlipConfirmSamples:   DefaultGammaFlipConfirmSamples,
			SignalTTLSeconds:          300,
			OrderAmountUSDT:           100,
			OrderAmountMode:           trading.OrderAmountModeFixedUSDT,
			OrderAmountPct:            10,
			MaxOpenCoinpairs:          0,
			Leverage:                  5,
			OrderType:                 string(trading.OrderTypeMarket),
			RiskType:                  string(trading.RiskTPSL),
			ProtectionOrdersEnabled:   false,
			TakeProfitPct:             2,
			StopLossPct:               1,
			TrailingPct:               1,
			LongLimitPriceMultiplier:  0.997,
			ShortLimitPriceMultiplier: 1.003,
			LayeredOrder:              trading.DefaultLayeredOrderSettings(),
			PyramidOrder:              trading.DefaultPyramidOrderSettings(),
			LossCooldown: LossCooldownConfig{
				Enabled:       true,
				GlobalEnabled: false,
				CoinpairHours: 24,
				GlobalHours:   24,
			},
			FillMonitor: FillMonitorConfig{
				Enabled:             true,
				PollIntervalSeconds: 60,
				LookbackHours:       72,
				Exchanges:           []string{trading.ExchangeBinance},
			},
			AutoReentry: AutoReentryConfig{
				Enabled:                false,
				MaxReentries:           1,
				ReentryAmountPct:       50,
				CooldownAfterStopHours: 24,
				OnlyBotOrders:          true,
			},
			PositionMonitor: PositionMonitorConfig{
				Enabled:                   true,
				OKXEnabled:                false,
				BinanceEnabled:            false,
				GateEnabled:               false,
				PollIntervalSeconds:       60,
				TakeProfitPct:             5,
				StopLossPct:               8,
				MinHoldingMinutes:         MinimumAutomaticHoldingMinutes,
				StopLossMinHoldingMinutes: MinimumStopLossHoldingMinutes,
				LowMarginCloseEnabled:     false,
				LowMarginThresholdUSDT:    50,
				LowMarginHoldingHours:     1,
				DailyCloseEnabled:         true,
				DailyCloseTime:            DefaultDailyCloseTime,
			},
		},
		Symbols: map[string]SymbolConfig{
			"BTC": {
				Coinpair: "BTC",
				InstID:   "BTC-USDT-SWAP",
				CtVal:    0.01,
				LotSz:    0.01,
				MinSz:    0.01,
			},
			"ETH": {
				Coinpair: "ETH",
				InstID:   "ETH-USDT-SWAP",
				CtVal:    0.1,
				LotSz:    0.01,
				MinSz:    0.01,
			},
		},
		UI: UIConfig{DefaultTab: DefaultHomeTab, MenuItems: defaultMenuItems(), TableColumns: defaultTableColumns()},
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	if strings.TrimSpace(path) == "" {
		cfg.Normalize()
		return cfg, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg.Normalize()
			return cfg, nil
		}
		return Config{}, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, err
	}
	cfg.Normalize()
	return cfg, nil
}

func Save(path string, cfg Config) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config path is required")
	}
	cfg.Normalize()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && filepath.Dir(path) != "." {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) Normalize() {
	if strings.TrimSpace(c.Server.Addr) == "" {
		c.Server.Addr = ":8080"
	}
	if strings.TrimSpace(c.DataFile) == "" {
		c.DataFile = "data/orders.json"
	}
	if strings.TrimSpace(c.DatabaseFile) == "" {
		c.DatabaseFile = "data/tvbot.db"
	}
	c.Trading.Env = strings.ToLower(strings.TrimSpace(c.Trading.Env))
	if c.Trading.Env == "" {
		c.Trading.Env = EnvDemo
	}
	if strings.TrimSpace(c.Trading.TargetExchange) == "" {
		c.Trading.TargetExchange = ""
	} else {
		c.Trading.TargetExchange = trading.NormalizeExchange(c.Trading.TargetExchange)
	}
	c.Trading.TargetAPIID = strings.TrimSpace(c.Trading.TargetAPIID)
	c.Trading.TargetTradeEnv = strings.ToLower(strings.TrimSpace(c.Trading.TargetTradeEnv))
	if c.Trading.TargetTradeEnv != EnvDemo && c.Trading.TargetTradeEnv != EnvLive {
		c.Trading.TargetTradeEnv = ""
	}
	c.Trading.BaseURL = strings.TrimRight(strings.TrimSpace(c.Trading.BaseURL), "/")
	if c.Trading.BaseURL == "" {
		c.Trading.BaseURL = "https://www.okx.com"
	}
	c.Trading.BinanceBaseURL = strings.TrimRight(strings.TrimSpace(c.Trading.BinanceBaseURL), "/")
	if c.Trading.BinanceBaseURL == "" {
		c.Trading.BinanceBaseURL = "https://fapi.binance.com"
	}
	c.Trading.BinanceDemoBaseURL = strings.TrimRight(strings.TrimSpace(c.Trading.BinanceDemoBaseURL), "/")
	if c.Trading.BinanceDemoBaseURL == "" {
		c.Trading.BinanceDemoBaseURL = "https://demo-fapi.binance.com"
	}
	c.Trading.GateBaseURL = strings.TrimRight(strings.TrimSpace(c.Trading.GateBaseURL), "/")
	if c.Trading.GateBaseURL == "" {
		c.Trading.GateBaseURL = "https://api.gateio.ws"
	}
	c.Trading.GateDemoBaseURL = strings.TrimRight(strings.TrimSpace(c.Trading.GateDemoBaseURL), "/")
	if c.Trading.GateDemoBaseURL == "" {
		c.Trading.GateDemoBaseURL = "https://api-testnet.gateapi.io"
	}
	c.Trading.DefaultMarginMode = strings.ToLower(strings.TrimSpace(c.Trading.DefaultMarginMode))
	if c.Trading.DefaultMarginMode == "" {
		c.Trading.DefaultMarginMode = MarginIsolated
	}
	c.Trading.PositionMode = strings.ToLower(strings.TrimSpace(c.Trading.PositionMode))
	if c.Trading.PositionMode == "" {
		c.Trading.PositionMode = PositionNet
	}
	c.Trading.MarketTurnoverScope = strings.ToLower(strings.TrimSpace(c.Trading.MarketTurnoverScope))
	if c.Trading.MarketTurnoverScope == "" {
		c.Trading.MarketTurnoverScope = DefaultMarketTurnoverScope
	}
	c.Trading.GammaNegativePolicy = strings.ToLower(strings.TrimSpace(c.Trading.GammaNegativePolicy))
	if c.Trading.GammaNegativePolicy == GammaNegativePolicyFlip {
		c.Trading.GammaNegativePolicy = GammaNegativePolicyAdaptive
	}
	if c.Trading.GammaNegativePolicy == "" {
		c.Trading.GammaNegativePolicy = GammaNegativePolicyIgnore
	}
	if c.Trading.GammaFlipNearPct <= 0 {
		c.Trading.GammaFlipNearPct = DefaultGammaFlipNearPct
	}
	if c.Trading.GammaFlipConfirmSamples <= 0 {
		c.Trading.GammaFlipConfirmSamples = DefaultGammaFlipConfirmSamples
	}
	if c.Trading.SignalTTLSeconds <= 0 {
		c.Trading.SignalTTLSeconds = 300
	}
	c.Trading.IgnoredCoinpairs = normalizeIgnoredCoinpairs(c.Trading.IgnoredCoinpairs, c.Trading.IgnoredCoinpair)
	if len(c.Trading.IgnoredCoinpairs) > 0 {
		c.Trading.IgnoredCoinpair = c.Trading.IgnoredCoinpairs[0]
	} else {
		c.Trading.IgnoredCoinpair = ""
	}
	c.Trading.CoinpairWhitelist = normalizeCoinpairKeywords(c.Trading.CoinpairWhitelist)
	if c.Trading.OrderAmountUSDT <= 0 {
		c.Trading.OrderAmountUSDT = 100
	}
	c.Trading.OrderAmountMode = strings.ToLower(strings.TrimSpace(c.Trading.OrderAmountMode))
	if !trading.ValidOrderAmountMode(c.Trading.OrderAmountMode) {
		c.Trading.OrderAmountMode = trading.OrderAmountModeFixedUSDT
	}
	if c.Trading.OrderAmountPct <= 0 {
		c.Trading.OrderAmountPct = 10
	}
	if c.Trading.MaxOpenCoinpairs < 0 {
		c.Trading.MaxOpenCoinpairs = 0
	}
	if c.Trading.Leverage <= 0 {
		c.Trading.Leverage = 5
	}
	c.Trading.OrderType = strings.ToLower(strings.TrimSpace(c.Trading.OrderType))
	if c.Trading.OrderType == "" {
		c.Trading.OrderType = string(trading.OrderTypeMarket)
	}
	c.Trading.RiskType = strings.ToLower(strings.TrimSpace(c.Trading.RiskType))
	if c.Trading.RiskType == "" {
		c.Trading.RiskType = string(trading.RiskTPSL)
	}
	if !c.Trading.ProtectionOrdersEnabled {
		c.Trading.RiskType = string(trading.RiskNone)
	}
	if c.Trading.TakeProfitPct <= 0 {
		c.Trading.TakeProfitPct = 2
	}
	if c.Trading.StopLossPct <= 0 {
		c.Trading.StopLossPct = 1
	}
	if c.Trading.TrailingPct <= 0 {
		c.Trading.TrailingPct = 1
	}
	if c.Trading.LongLimitPriceMultiplier <= 0 {
		c.Trading.LongLimitPriceMultiplier = 0.997
	}
	if c.Trading.ShortLimitPriceMultiplier <= 0 {
		c.Trading.ShortLimitPriceMultiplier = 1.003
	}
	c.Trading.LayeredOrder = c.Trading.LayeredOrder.Normalize()
	c.Trading.PyramidOrder = c.Trading.PyramidOrder.Normalize()
	if c.Trading.LossCooldown.CoinpairHours <= 0 {
		if c.Trading.LossCooldown.Hours > 0 {
			c.Trading.LossCooldown.CoinpairHours = c.Trading.LossCooldown.Hours
		} else {
			c.Trading.LossCooldown.CoinpairHours = 24
		}
	}
	if c.Trading.LossCooldown.GlobalHours <= 0 {
		if c.Trading.LossCooldown.Hours > 0 {
			c.Trading.LossCooldown.GlobalHours = c.Trading.LossCooldown.Hours
		} else {
			c.Trading.LossCooldown.GlobalHours = 24
		}
	}
	// Keep the legacy alias aligned with the per-coinpair scope for older API
	// consumers while the two new fields remain authoritative.
	c.Trading.LossCooldown.Hours = c.Trading.LossCooldown.CoinpairHours
	if c.Trading.FillMonitor.PollIntervalSeconds < 60 {
		c.Trading.FillMonitor.PollIntervalSeconds = 60
	}
	if c.Trading.FillMonitor.LookbackHours <= 0 {
		c.Trading.FillMonitor.LookbackHours = 72
	}
	c.Trading.FillMonitor.Exchanges = normalizeFillMonitorExchanges(c.Trading.FillMonitor.Exchanges)
	if c.Trading.AutoReentry.MaxReentries <= 0 {
		c.Trading.AutoReentry.MaxReentries = 1
	}
	if c.Trading.AutoReentry.ReentryAmountPct <= 0 {
		c.Trading.AutoReentry.ReentryAmountPct = 50
	}
	if c.Trading.AutoReentry.CooldownAfterStopHours <= 0 {
		c.Trading.AutoReentry.CooldownAfterStopHours = 24
	}
	if !c.Trading.AutoReentry.OnlyBotOrders {
		c.Trading.AutoReentry.OnlyBotOrders = true
	}
	if c.Trading.PositionMonitor.PollIntervalSeconds <= 0 {
		c.Trading.PositionMonitor.PollIntervalSeconds = 60
	}
	if c.Trading.PositionMonitor.TakeProfitPct <= 0 {
		c.Trading.PositionMonitor.TakeProfitPct = 5
	}
	if c.Trading.PositionMonitor.StopLossPct <= 0 {
		c.Trading.PositionMonitor.StopLossPct = 8
	}
	if c.Trading.PositionMonitor.StopLossMinHoldingMinutes < MinimumStopLossHoldingMinutes {
		c.Trading.PositionMonitor.StopLossMinHoldingMinutes = MinimumStopLossHoldingMinutes
	}
	if c.Trading.PositionMonitor.MinHoldingMinutes < MinimumAutomaticHoldingMinutes {
		c.Trading.PositionMonitor.MinHoldingMinutes = MinimumAutomaticHoldingMinutes
	}
	if c.Trading.PositionMonitor.LowMarginThresholdUSDT <= 0 {
		c.Trading.PositionMonitor.LowMarginThresholdUSDT = 50
	}
	if c.Trading.PositionMonitor.LowMarginHoldingHours <= 0 {
		c.Trading.PositionMonitor.LowMarginHoldingHours = 1
	}
	c.Trading.PositionMonitor.DailyCloseTime = NormalizeDailyCloseTime(c.Trading.PositionMonitor.DailyCloseTime)
	if c.Symbols == nil {
		c.Symbols = map[string]SymbolConfig{}
	}
	normalized := make(map[string]SymbolConfig, len(c.Symbols))
	for key, sym := range c.Symbols {
		coin := strings.ToUpper(strings.TrimSpace(sym.Coinpair))
		if coin == "" {
			coin = strings.ToUpper(strings.TrimSpace(key))
		}
		sym.Coinpair = coin
		sym.InstID = strings.ToUpper(strings.TrimSpace(sym.InstID))
		normalized[coin] = sym
	}
	c.Symbols = normalized
	c.UI.DefaultTab = normalizeDefaultMenuTab(c.UI.DefaultTab)
	c.UI.MenuItems = normalizeMenuItems(c.UI.MenuItems)
	c.UI.TableColumns = normalizeTableColumns(c.UI.TableColumns)
	c.UI.PositionOpenModes = normalizePositionOpenModes(c.UI.PositionOpenModes)
}

func normalizePositionOpenModes(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, mode := range in {
		key = strings.TrimSpace(key)
		mode = strings.ToLower(strings.TrimSpace(mode))
		if key == "" || (mode != string(trading.OrderTypeMarket) && mode != string(trading.OrderTypeLimit)) {
			continue
		}
		out[key] = mode
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (c Config) Validate() error {
	return c.validate(true)
}

// validate checks the runtime settings and, when requested, the symbol
// metadata. Older configuration files may contain a symbol entry that was
// collected before its exchange metadata was available. Such an entry must
// not prevent unrelated settings, such as order settings, from being saved;
// replacing the symbol map still uses the strict validation path.
func (c Config) validate(validateSymbols bool) error {
	q := c.Trading.QuantGlass
	if !q.ValidAddDeviations() {
		return fmt.Errorf("invalid QuantGlass add price deviations")
	}
	if (q.ConfirmationMode != "" && q.ConfirmationMode != "consecutive" && q.ConfirmationMode != "cumulative") || q.ConfirmationCount < 0 || q.ConfirmationCount > 144 || q.EntryConfirmationCount < 0 || q.EntryConfirmationCount > 144 || q.EntryIntervalMinutes < 0 || q.EntryIntervalMinutes > 10080 || q.MaxEntries < 0 || q.MaxEntries > 100 || q.Leverage < 0 || q.Leverage > 125 || q.EffectiveCloseCooldownMinutes() < 0 || q.EffectiveCloseCooldownMinutes() > 10080 || !q.ValidCloseFilters() {
		return fmt.Errorf("invalid QuantGlass confirmation or entry settings")
	}
	switch c.Trading.Env {
	case EnvDemo, EnvLive:
	default:
		return fmt.Errorf("unsupported trading env %q", c.Trading.Env)
	}
	if c.Trading.TargetExchange != "" && !trading.ValidTargetExchange(c.Trading.TargetExchange) {
		return fmt.Errorf("unsupported target exchange %q", c.Trading.TargetExchange)
	}
	if c.Trading.TargetTradeEnv != "" && c.Trading.TargetTradeEnv != EnvDemo && c.Trading.TargetTradeEnv != EnvLive {
		return fmt.Errorf("unsupported target trade env %q", c.Trading.TargetTradeEnv)
	}
	switch c.Trading.DefaultMarginMode {
	case MarginIsolated, MarginCross:
	default:
		return fmt.Errorf("unsupported margin mode %q", c.Trading.DefaultMarginMode)
	}
	switch c.Trading.PositionMode {
	case PositionNet, PositionLongShort:
	default:
		return fmt.Errorf("unsupported position mode %q", c.Trading.PositionMode)
	}
	if !ValidMarketTurnoverScope(c.Trading.MarketTurnoverScope) {
		return fmt.Errorf("unsupported market turnover scope %q", c.Trading.MarketTurnoverScope)
	}
	switch c.Trading.GammaNegativePolicy {
	case GammaNegativePolicyIgnore, GammaNegativePolicyPassthrough, GammaNegativePolicyAdaptive:
	default:
		return fmt.Errorf("unsupported gamma negative policy %q", c.Trading.GammaNegativePolicy)
	}
	if math.IsNaN(c.Trading.GammaFlipNearPct) || math.IsInf(c.Trading.GammaFlipNearPct, 0) || c.Trading.GammaFlipNearPct < 0.1 || c.Trading.GammaFlipNearPct > 10 {
		return errors.New("gamma_flip_near_pct must be between 0.1 and 10")
	}
	if c.Trading.GammaFlipConfirmSamples < 1 || c.Trading.GammaFlipConfirmSamples > 12 {
		return errors.New("gamma_flip_confirm_samples must be between 1 and 12")
	}
	switch trading.RiskType(c.Trading.RiskType) {
	case trading.RiskNone, trading.RiskTPSL, trading.RiskTrailing:
	default:
		return fmt.Errorf("unsupported risk type %q", c.Trading.RiskType)
	}
	if c.Trading.OrderAmountUSDT <= 0 {
		return errors.New("order_amount_usdt must be positive")
	}
	if !trading.ValidOrderAmountMode(c.Trading.OrderAmountMode) {
		return fmt.Errorf("unsupported order_amount_mode %q", c.Trading.OrderAmountMode)
	}
	if c.Trading.OrderAmountPct <= 0 || c.Trading.OrderAmountPct > 100 {
		return errors.New("order_amount_pct must be between 0 and 100")
	}
	if c.Trading.MaxOpenCoinpairs < 0 {
		return errors.New("max_open_coinpairs must be non-negative")
	}
	if c.Trading.Leverage <= 0 {
		return errors.New("leverage must be positive")
	}
	switch trading.OrderType(c.Trading.OrderType) {
	case trading.OrderTypeMarket, trading.OrderTypeLimit, trading.OrderTypeLayered:
	default:
		return fmt.Errorf("unsupported order_type %q", c.Trading.OrderType)
	}
	if trading.RiskType(c.Trading.RiskType) == trading.RiskTPSL && (c.Trading.TakeProfitPct <= 0 || c.Trading.StopLossPct <= 0) {
		return errors.New("take_profit_pct and stop_loss_pct must be positive for tp_sl")
	}
	if trading.RiskType(c.Trading.RiskType) == trading.RiskTrailing && c.Trading.TrailingPct <= 0 {
		return errors.New("trailing_pct must be positive for trailing")
	}
	if c.Trading.LongLimitPriceMultiplier <= 0 || c.Trading.ShortLimitPriceMultiplier <= 0 {
		return errors.New("limit price multipliers must be positive")
	}
	if err := c.Trading.LayeredOrder.Validate(); err != nil {
		return err
	}
	if err := c.Trading.PyramidOrder.Validate(); err != nil {
		return err
	}
	if c.Trading.LossCooldown.CoinpairHours < 1 || c.Trading.LossCooldown.CoinpairHours > 8760 {
		return errors.New("loss_cooldown.coinpair_hours must be between 1 and 8760")
	}
	if c.Trading.LossCooldown.GlobalHours < 1 || c.Trading.LossCooldown.GlobalHours > 8760 {
		return errors.New("loss_cooldown.global_hours must be between 1 and 8760")
	}
	if c.Trading.FillMonitor.PollIntervalSeconds <= 0 {
		return errors.New("fill_monitor.poll_interval_seconds must be positive")
	}
	if c.Trading.FillMonitor.LookbackHours <= 0 {
		return errors.New("fill_monitor.lookback_hours must be positive")
	}
	for _, exchange := range c.Trading.FillMonitor.Exchanges {
		if trading.NormalizeExchange(exchange) != trading.ExchangeBinance {
			return fmt.Errorf("fill_monitor.exchange only supports %q in this version", trading.ExchangeBinance)
		}
	}
	if c.Trading.AutoReentry.MaxReentries <= 0 {
		return errors.New("auto_reentry.max_reentries must be positive")
	}
	if c.Trading.AutoReentry.ReentryAmountPct <= 0 || c.Trading.AutoReentry.ReentryAmountPct > 100 {
		return errors.New("auto_reentry.reentry_amount_pct must be greater than 0 and at most 100")
	}
	if c.Trading.AutoReentry.CooldownAfterStopHours <= 0 {
		return errors.New("auto_reentry.cooldown_after_stop_hours must be positive")
	}
	if c.Trading.PositionMonitor.PollIntervalSeconds <= 0 {
		return errors.New("position_monitor.poll_interval_seconds must be positive")
	}
	if c.Trading.PositionMonitor.TakeProfitPct <= 0 {
		return errors.New("position_monitor.take_profit_pct must be positive")
	}
	if c.Trading.PositionMonitor.StopLossPct <= 0 {
		return errors.New("position_monitor.stop_loss_pct must be positive")
	}
	if c.Trading.PositionMonitor.StopLossMinHoldingMinutes < MinimumStopLossHoldingMinutes {
		return fmt.Errorf("position_monitor.stop_loss_min_holding_minutes must be at least %d", MinimumStopLossHoldingMinutes)
	}
	if c.Trading.PositionMonitor.MinHoldingMinutes < MinimumAutomaticHoldingMinutes {
		return fmt.Errorf("position_monitor.min_holding_minutes must be at least %d", MinimumAutomaticHoldingMinutes)
	}
	if c.Trading.PositionMonitor.LowMarginThresholdUSDT <= 0 {
		return errors.New("position_monitor.low_margin_threshold_usdt must be positive")
	}
	if c.Trading.PositionMonitor.LowMarginHoldingHours <= 0 {
		return errors.New("position_monitor.low_margin_holding_hours must be positive")
	}
	if _, _, err := ParseDailyCloseTime(c.Trading.PositionMonitor.DailyCloseTime); err != nil {
		return fmt.Errorf("position_monitor.daily_close_time: %w", err)
	}
	if validateSymbols {
		for key, sym := range c.Symbols {
			if sym.Coinpair == "" || sym.InstID == "" {
				return fmt.Errorf("symbol %q requires coinpair and inst_id", key)
			}
			if sym.CtVal <= 0 || sym.LotSz <= 0 || sym.MinSz <= 0 {
				return fmt.Errorf("symbol %q requires positive ct_val, lot_sz and min_sz", key)
			}
		}
	}
	if !hasVisibleMenuSettings(c.UI.MenuItems) {
		return errors.New("menuSettings must be visible")
	}
	return nil
}

// NormalizeDailyCloseTime supplies the configured default without changing a
// non-empty value. Validation is intentionally separate so malformed values
// submitted through the API are rejected instead of silently rewritten.
func NormalizeDailyCloseTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultDailyCloseTime
	}
	return raw
}

// ParseDailyCloseTime parses a 24-hour HH:MM time used in the China Standard
// Time scheduler. China has no daylight-saving transitions, so the scheduler
// can safely use the fixed UTC+8 offset represented by these values.
func ParseDailyCloseTime(raw string) (hour, minute int, err error) {
	raw = strings.TrimSpace(raw)
	if len(raw) != 5 || raw[2] != ':' {
		return 0, 0, errors.New("must use HH:MM format")
	}
	if raw[0] < '0' || raw[0] > '9' || raw[1] < '0' || raw[1] > '9' || raw[3] < '0' || raw[3] > '9' || raw[4] < '0' || raw[4] > '9' {
		return 0, 0, errors.New("must use HH:MM format")
	}
	hour = int(raw[0]-'0')*10 + int(raw[1]-'0')
	minute = int(raw[3]-'0')*10 + int(raw[4]-'0')
	if hour > 23 || minute > 59 {
		return 0, 0, errors.New("must be a valid 24-hour time")
	}
	return hour, minute, nil
}

func ValidMarketTurnoverScope(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case MarketTurnoverScopeTop5, MarketTurnoverScopeTop10, MarketTurnoverScopeTop20, MarketTurnoverScopeTop50, MarketTurnoverScopeTop100, MarketTurnoverScopeTop200, MarketTurnoverScopeTop500, MarketTurnoverScopeAll:
		return true
	default:
		return false
	}
}

func MarketTurnoverScopeLimit(scope string) int {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case MarketTurnoverScopeTop5:
		return 5
	case MarketTurnoverScopeTop10:
		return 10
	case MarketTurnoverScopeTop20:
		return 20
	case MarketTurnoverScopeTop50:
		return 50
	case MarketTurnoverScopeTop200:
		return 200
	case MarketTurnoverScopeTop500:
		return 500
	case MarketTurnoverScopeAll:
		return 0
	default:
		return 100
	}
}

func normalizeFillMonitorExchanges(exchanges []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(exchanges))
	for _, exchange := range exchanges {
		if strings.TrimSpace(exchange) == "" {
			continue
		}
		normalized := trading.NormalizeExchange(exchange)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	if len(out) == 0 {
		out = append(out, trading.ExchangeBinance)
	}
	return out
}

func defaultMenuItems() []MenuItemConfig {
	items := make([]MenuItemConfig, 0, len(DefaultMenuTabs))
	for _, tab := range DefaultMenuTabs {
		items = append(items, MenuItemConfig{Tab: tab, Label: defaultMenuLabel(tab)})
	}
	return items
}

func normalizeMenuItems(items []MenuItemConfig) []MenuItemConfig {
	known := make(map[string]bool, len(DefaultMenuTabs))
	for _, tab := range DefaultMenuTabs {
		known[tab] = true
	}
	seen := make(map[string]bool, len(DefaultMenuTabs))
	normalized := make([]MenuItemConfig, 0, len(DefaultMenuTabs))
	for _, item := range items {
		tab := strings.TrimSpace(item.Tab)
		if !known[tab] || seen[tab] {
			continue
		}
		if tab == MenuSettingsTab {
			item.Hidden = false
		}
		label := strings.TrimSpace(item.Label)
		if tab == "dashboard" && label == "总览" {
			label = defaultMenuLabel(tab)
		}
		if label == "" {
			label = defaultMenuLabel(tab)
		} else if owner := defaultMenuLabelOwner(label); owner != "" && owner != tab {
			label = defaultMenuLabel(tab)
		}
		normalized = append(normalized, MenuItemConfig{Tab: tab, Hidden: item.Hidden, Label: label})
		seen[tab] = true
	}
	for _, tab := range DefaultMenuTabs {
		if seen[tab] {
			continue
		}
		if tab == "stopLossAnalysis" {
			insertAt := len(normalized)
			for i, existing := range normalized {
				if existing.Tab == "historyOrders" {
					insertAt = i + 1
					break
				}
			}
			normalized = append(normalized, MenuItemConfig{})
			copy(normalized[insertAt+1:], normalized[insertAt:])
			normalized[insertAt] = MenuItemConfig{Tab: tab, Label: defaultMenuLabel(tab)}
			seen[tab] = true
			continue
		}
		normalized = append(normalized, MenuItemConfig{Tab: tab, Label: defaultMenuLabel(tab)})
	}
	return normalized
}

func normalizeDefaultMenuTab(tab string) string {
	tab = strings.TrimSpace(tab)
	if menuTabKnown(tab) {
		return tab
	}
	return DefaultHomeTab
}

func menuTabKnown(tab string) bool {
	for _, known := range DefaultMenuTabs {
		if tab == known {
			return true
		}
	}
	return false
}

func defaultMenuLabel(tab string) string {
	if label := defaultMenuLabels[tab]; label != "" {
		return label
	}
	return tab
}

func defaultMenuLabelOwner(label string) string {
	label = strings.TrimSpace(label)
	for tab, defaultLabel := range defaultMenuLabels {
		if label == defaultLabel {
			return tab
		}
	}
	return ""
}

func hasVisibleMenuSettings(items []MenuItemConfig) bool {
	for _, item := range items {
		if item.Tab == MenuSettingsTab && !item.Hidden {
			return true
		}
	}
	return false
}

func defaultTableColumns() TableColumnsConfig {
	return TableColumnsConfig{
		AnalysisRecords: cloneStrings(DefaultAnalysisRecordsColumns),
		Positions:       cloneStrings(DefaultPositionTableColumns),
		PendingOrders:   cloneStrings(DefaultPendingOrderTableColumns),
		Symbols:         cloneStrings(DefaultSymbolTableColumns),
	}
}

func normalizeTableColumns(columns TableColumnsConfig) TableColumnsConfig {
	return TableColumnsConfig{
		AnalysisRecords: normalizeColumnOrder(columns.AnalysisRecords, DefaultAnalysisRecordsColumns),
		Positions:       normalizePositionColumnOrder(columns.Positions),
		PendingOrders:   normalizePendingOrderColumnOrder(columns.PendingOrders),
		Symbols:         normalizeColumnOrder(columns.Symbols, DefaultSymbolTableColumns),
	}
}

func normalizePositionColumnOrder(columns []string) []string {
	normalized := normalizeColumnOrder(columns, DefaultPositionTableColumns)
	// Keep the strategy column beside direction even when an older tenant
	// configuration persisted it at the end of the table.
	return moveColumnAfter(normalized, "strategy", "side")
}

func normalizePendingOrderColumnOrder(columns []string) []string {
	normalized := normalizeColumnOrder(columns, DefaultPendingOrderTableColumns)
	if columnOrderContains(columns, "pending_age") {
		return normalized
	}
	return moveColumnBefore(normalized, "pending_age", "state")
}

func normalizeColumnOrder(columns, defaults []string) []string {
	known := make(map[string]bool, len(defaults))
	for _, col := range defaults {
		known[col] = true
	}
	seen := make(map[string]bool, len(defaults))
	out := make([]string, 0, len(defaults))
	for _, col := range columns {
		col = strings.TrimSpace(col)
		if !known[col] || seen[col] {
			continue
		}
		out = append(out, col)
		seen[col] = true
	}
	for _, col := range defaults {
		if !seen[col] {
			out = append(out, col)
		}
	}
	return out
}

func columnOrderContains(columns []string, want string) bool {
	for _, col := range columns {
		if strings.TrimSpace(col) == want {
			return true
		}
	}
	return false
}

func moveColumnBefore(columns []string, col, before string) []string {
	colIdx := -1
	beforeIdx := -1
	for i, item := range columns {
		switch item {
		case col:
			colIdx = i
		case before:
			beforeIdx = i
		}
	}
	if colIdx < 0 || beforeIdx < 0 || colIdx == beforeIdx-1 {
		return columns
	}
	out := make([]string, 0, len(columns))
	for i, item := range columns {
		if i != colIdx {
			out = append(out, item)
		}
	}
	beforeIdx = -1
	for i, item := range out {
		if item == before {
			beforeIdx = i
			break
		}
	}
	if beforeIdx < 0 {
		return out
	}
	out = append(out[:beforeIdx], append([]string{col}, out[beforeIdx:]...)...)
	return out
}

func moveColumnAfter(columns []string, col, after string) []string {
	colIdx := -1
	afterIdx := -1
	for i, item := range columns {
		switch item {
		case col:
			colIdx = i
		case after:
			afterIdx = i
		}
	}
	if colIdx < 0 || afterIdx < 0 || colIdx == afterIdx+1 {
		return columns
	}
	out := make([]string, 0, len(columns))
	for i, item := range columns {
		if i != colIdx {
			out = append(out, item)
		}
	}
	afterIdx = -1
	for i, item := range out {
		if item == after {
			afterIdx = i
			break
		}
	}
	if afterIdx < 0 {
		return out
	}
	insertAt := afterIdx + 1
	out = append(out, "")
	copy(out[insertAt+1:], out[insertAt:])
	out[insertAt] = col
	return out
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func normalizeIgnoredCoinpairs(values []string, legacy string) []string {
	candidates := make([]string, 0, len(values)+1)
	candidates = append(candidates, values...)
	if strings.TrimSpace(legacy) != "" {
		candidates = append(candidates, legacy)
	}
	out := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, value := range candidates {
		value = strings.ToUpper(strings.TrimSpace(value))
		key := ignoredCoinpairKey(value)
		if value == "" || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func normalizeCoinpairKeywords(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.ToUpper(strings.TrimSpace(value))
		key := ignoredCoinpairKey(value)
		if value == "" || key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func ignoredCoinpairKey(value string) string {
	var normalized strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(value)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			normalized.WriteRune(r)
		}
	}
	return normalized.String()
}

func (c Config) Symbol(coinpair string) (SymbolConfig, bool) {
	sym, ok := c.Symbols[strings.ToUpper(strings.TrimSpace(coinpair))]
	return sym, ok
}

func (c Config) SymbolMeta(coinpair string) (trading.SymbolInfo, bool) {
	sym, ok := c.Symbol(coinpair)
	if !ok {
		return trading.SymbolInfo{}, false
	}
	return trading.SymbolInfo{
		Coinpair: sym.Coinpair,
		InstID:   sym.InstID,
		CtVal:    sym.CtVal,
		TickSz:   sym.TickSz,
		LotSz:    sym.LotSz,
		MinSz:    sym.MinSz,
	}, true
}

func (c Config) DemoTradingHeaderEnabled() bool {
	return c.Trading.Env != EnvLive
}

func (c Config) OKXBaseURL() string {
	return c.Trading.BaseURL
}

func (c Config) BinanceBaseURL() string {
	if c.Trading.Env == EnvLive {
		return c.Trading.BinanceBaseURL
	}
	return c.Trading.BinanceDemoBaseURL
}

func (c Config) GateBaseURL() string {
	if c.Trading.Env == EnvLive {
		return c.Trading.GateBaseURL
	}
	return c.Trading.GateDemoBaseURL
}

func (c Config) MarginMode() string {
	return c.Trading.DefaultMarginMode
}

func (c Config) PositionMode() string {
	return c.Trading.PositionMode
}

func (c Config) OrderSettings() trading.OrderSettings {
	risk := trading.Risk{Type: trading.RiskType(c.Trading.RiskType)}
	if !c.Trading.ProtectionOrdersEnabled {
		risk.Type = trading.RiskNone
	}
	switch risk.Type {
	case trading.RiskTPSL:
		tp := trading.NewFlexibleFloat(c.Trading.TakeProfitPct)
		sl := trading.NewFlexibleFloat(c.Trading.StopLossPct)
		risk.TPPct = &tp
		risk.SLPct = &sl
	case trading.RiskTrailing:
		trailing := trading.NewFlexibleFloat(c.Trading.TrailingPct)
		risk.TrailingPct = &trailing
	}
	return trading.OrderSettings{
		Amount:                    trading.NewFlexibleFloat(c.Trading.OrderAmountUSDT),
		AmountMode:                c.Trading.OrderAmountMode,
		AmountPct:                 c.Trading.OrderAmountPct,
		MaxOpenCoinpairs:          c.Trading.MaxOpenCoinpairs,
		Leverage:                  c.Trading.Leverage,
		OrderType:                 trading.OrderType(c.Trading.OrderType),
		Risk:                      risk,
		LongLimitPriceMultiplier:  c.Trading.LongLimitPriceMultiplier,
		ShortLimitPriceMultiplier: c.Trading.ShortLimitPriceMultiplier,
		Layered:                   c.Trading.LayeredOrder,
		Pyramid:                   c.Trading.PyramidOrder,
	}.Normalize()
}

func (c Config) LiveTradingAllowedByEnvironment() bool {
	if c.Trading.Env != EnvLive {
		return true
	}
	return strings.EqualFold(os.Getenv("OKX_ENV"), EnvLive) &&
		strings.EqualFold(os.Getenv("ALLOW_LIVE_TRADING"), "true") &&
		c.Trading.AllowLiveTrading
}

func (c Config) BinanceLiveTradingAllowedByEnvironment() bool {
	if c.Trading.Env != EnvLive {
		return true
	}
	return strings.EqualFold(os.Getenv("BINANCE_ENV"), EnvLive) &&
		strings.EqualFold(os.Getenv("ALLOW_LIVE_TRADING"), "true") &&
		c.Trading.AllowLiveTrading
}

func (c Config) GateLiveTradingAllowedByEnvironment() bool {
	if c.Trading.Env != EnvLive {
		return true
	}
	return strings.EqualFold(os.Getenv("GATE_ENV"), EnvLive) &&
		strings.EqualFold(os.Getenv("ALLOW_LIVE_TRADING"), "true") &&
		c.Trading.AllowLiveTrading
}
