package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotbinance"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotgate"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotokx"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotstorage"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbottrading"
)

const (
	analysisPriceInstID        = "USDT-USD"
	analysisPriceBar           = "1H"
	defaultPriceDays           = 3
	defaultPNLDays             = 30
	defaultPNLMinutes          = defaultPNLDays * 24 * 60
	maxAnalysisPNLDays         = 90
	maxAnalysisPNLMinutes      = maxAnalysisPNLDays * 24 * 60
	minPositionLookbackMinutes = 30 * 24 * 60
	analysisCacheTTL           = 5 * time.Minute
	usdtSampleInterval         = 5 * time.Minute
	maxBalanceMinutes          = 90 * 24 * 60

	binanceAnalysisTradeWindow      = 7 * 24 * time.Hour
	binanceAnalysisTradeLimit       = 1000
	maxAnalysisConfiguredSymbols    = 32
	defaultAnalysisPageSize         = 20
	maxAnalysisPageSize             = 100
	analysisRefreshTimeout          = 3 * time.Minute
	binanceAnalysisFillSyncCooldown = 5 * time.Minute
	binanceAnalysisFillSyncOverlap  = time.Minute
)

type analysisRefreshResult struct {
	response analysisResponse
	err      error
}

type analysisRefreshManager struct {
	mu   sync.Mutex
	jobs map[string]chan analysisRefreshResult
}

var globalAnalysisRefreshManager = &analysisRefreshManager{jobs: make(map[string]chan analysisRefreshResult)}

type binanceAnalysisFillSyncStatus struct {
	State     string
	StartedAt time.Time
	UpdatedAt time.Time
	LastStart time.Time
	Error     string
}

type binanceAnalysisFillSyncManager struct {
	mu      sync.Mutex
	entries map[string]binanceAnalysisFillSyncStatus
}

var globalBinanceAnalysisFillSyncManager = &binanceAnalysisFillSyncManager{entries: make(map[string]binanceAnalysisFillSyncStatus)}

func (m *binanceAnalysisFillSyncManager) start(key string, now time.Time, fn func() error) {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = make(map[string]binanceAnalysisFillSyncStatus)
	}
	current := m.entries[key]
	if current.State == "syncing" || (!current.LastStart.IsZero() && now.Sub(current.LastStart) < binanceAnalysisFillSyncCooldown) {
		m.mu.Unlock()
		return
	}
	current = binanceAnalysisFillSyncStatus{State: "syncing", StartedAt: now, LastStart: now, UpdatedAt: current.UpdatedAt}
	m.entries[key] = current
	m.mu.Unlock()
	go func() {
		err := fn()
		m.mu.Lock()
		finished := m.entries[key]
		finished.UpdatedAt = time.Now().UTC()
		if err != nil {
			finished.State = "failed"
			finished.Error = err.Error()
		} else {
			finished.State = "synced"
		}
		m.entries[key] = finished
		m.mu.Unlock()
	}()
}

func (m *binanceAnalysisFillSyncManager) status(key string) binanceAnalysisFillSyncStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if status, ok := m.entries[key]; ok {
		return status
	}
	return binanceAnalysisFillSyncStatus{State: "idle"}
}

func (m *analysisRefreshManager) start(key string, fn func() (analysisResponse, error)) bool {
	m.mu.Lock()
	if _, ok := m.jobs[key]; ok {
		m.mu.Unlock()
		return false
	}
	done := make(chan analysisRefreshResult, 1)
	m.jobs[key] = done
	m.mu.Unlock()
	go func() {
		result, err := fn()
		done <- analysisRefreshResult{response: result, err: err}
		m.mu.Lock()
		delete(m.jobs, key)
		m.mu.Unlock()
	}()
	return true
}

func (m *analysisRefreshManager) run(ctx context.Context, key string, fn func() (analysisResponse, error)) (analysisResponse, error) {
	m.mu.Lock()
	if done, ok := m.jobs[key]; ok {
		m.mu.Unlock()
		select {
		case result := <-done:
			return result.response, result.err
		case <-ctx.Done():
			return analysisResponse{}, ctx.Err()
		}
	}
	done := make(chan analysisRefreshResult, 1)
	m.jobs[key] = done
	m.mu.Unlock()
	result, err := fn()
	done <- analysisRefreshResult{response: result, err: err}
	m.mu.Lock()
	delete(m.jobs, key)
	m.mu.Unlock()
	return result, err
}

type analysisResponse struct {
	OK                 bool                    `json:"ok"`
	APIID              string                  `json:"api_id"`
	BinanceAPIID       string                  `json:"binance_api_id,omitempty"`
	GateAPIID          string                  `json:"gate_api_id,omitempty"`
	Env                string                  `json:"env"`
	PriceDays          int                     `json:"price_days"`
	PNLDays            int                     `json:"pnl_days"`
	PNLMinutes         int                     `json:"pnl_minutes"`
	PriceInstID        string                  `json:"price_inst_id"`
	PriceBar           string                  `json:"price_bar"`
	RefreshedAt        time.Time               `json:"refreshed_at"`
	Cache              analysisCacheStatus     `json:"cache"`
	Source             analysisSourceStatus    `json:"source"`
	Balance            analysisBalance         `json:"balance"`
	PricePoints        []analysisPricePoint    `json:"price_points"`
	BalancePoints      []analysisBalancePoint  `json:"balance_points"`
	Summary            analysisSymbolStats     `json:"summary"`
	ExchangeSummaries  []analysisSymbolStats   `json:"exchange_summaries"`
	Symbols            []analysisSymbolStats   `json:"symbols"`
	Trades             []analysisTrade         `json:"trades"`
	RawTrades          []analysisTrade         `json:"raw_trades"`
	PositionTrades     []analysisPositionTrade `json:"position_trades"`
	OpenPositionTrades []analysisPositionTrade `json:"open_position_trades"`
}

type analysisSummaryResponse struct {
	OK                bool                   `json:"ok"`
	APIID             string                 `json:"api_id"`
	BinanceAPIID      string                 `json:"binance_api_id,omitempty"`
	GateAPIID         string                 `json:"gate_api_id,omitempty"`
	Env               string                 `json:"env"`
	PriceDays         int                    `json:"price_days"`
	PNLDays           int                    `json:"pnl_days"`
	PNLMinutes        int                    `json:"pnl_minutes"`
	PriceInstID       string                 `json:"price_inst_id"`
	PriceBar          string                 `json:"price_bar"`
	RefreshedAt       time.Time              `json:"refreshed_at"`
	Cache             analysisCacheStatus    `json:"cache"`
	Source            analysisSourceStatus   `json:"source"`
	Balance           analysisBalance        `json:"balance"`
	PricePoints       []analysisPricePoint   `json:"price_points"`
	BalancePoints     []analysisBalancePoint `json:"balance_points"`
	Summary           analysisSymbolStats    `json:"summary"`
	ExchangeSummaries []analysisSymbolStats  `json:"exchange_summaries"`
	Symbols           []analysisSymbolStats  `json:"symbols"`
}

type analysisTradeProjectionCache struct {
	OK                 bool                    `json:"ok"`
	APIID              string                  `json:"api_id"`
	BinanceAPIID       string                  `json:"binance_api_id,omitempty"`
	GateAPIID          string                  `json:"gate_api_id,omitempty"`
	Env                string                  `json:"env"`
	PriceDays          int                     `json:"price_days"`
	PNLDays            int                     `json:"pnl_days"`
	PNLMinutes         int                     `json:"pnl_minutes"`
	RefreshedAt        time.Time               `json:"refreshed_at"`
	Cache              analysisCacheStatus     `json:"cache"`
	Source             analysisSourceStatus    `json:"source"`
	RawTrades          []analysisTrade         `json:"raw_trades"`
	PositionTrades     []analysisPositionTrade `json:"position_trades"`
	OpenPositionTrades []analysisPositionTrade `json:"open_position_trades"`
}

type analysisTradesPageResponse struct {
	OK                bool                    `json:"ok"`
	APIID             string                  `json:"api_id"`
	BinanceAPIID      string                  `json:"binance_api_id,omitempty"`
	GateAPIID         string                  `json:"gate_api_id,omitempty"`
	Env               string                  `json:"env"`
	PriceDays         int                     `json:"price_days"`
	PNLDays           int                     `json:"pnl_days"`
	PNLMinutes        int                     `json:"pnl_minutes"`
	RefreshedAt       time.Time               `json:"refreshed_at"`
	Cache             analysisCacheStatus     `json:"cache"`
	Source            analysisSourceStatus    `json:"source"`
	Exchange          string                  `json:"exchange,omitempty"`
	Page              int                     `json:"page"`
	PageSize          int                     `json:"page_size"`
	Total             int                     `json:"total"`
	TotalPages        int                     `json:"total_pages"`
	Trades            []analysisPositionTrade `json:"trades"`
	ExchangeSummaries []analysisSymbolStats   `json:"exchange_summaries"`
	Symbols           []analysisSymbolStats   `json:"symbols"`
	SyncState         string                  `json:"sync_state,omitempty"`
	SyncUpdatedAt     *time.Time              `json:"sync_updated_at,omitempty"`
	SyncError         string                  `json:"sync_error,omitempty"`
}

type analysisIncomePageResponse struct {
	OK          bool                `json:"ok"`
	APIID       string              `json:"api_id"`
	Env         string              `json:"env"`
	PNLMinutes  int                 `json:"pnl_minutes"`
	StartTime   time.Time           `json:"start_time"`
	EndTime     time.Time           `json:"end_time"`
	RefreshedAt time.Time           `json:"refreshed_at"`
	Cache       analysisCacheStatus `json:"cache"`
	Page        int                 `json:"page"`
	PageSize    int                 `json:"page_size"`
	Total       int                 `json:"total"`
	TotalPages  int                 `json:"total_pages"`
	Incomes     []binance.Income    `json:"incomes"`
}

type analysisIncomeStorageError struct{ err error }

func (e *analysisIncomeStorageError) Error() string { return e.err.Error() }
func (e *analysisIncomeStorageError) Unwrap() error { return e.err }

func syncBinanceAnalysisIncome(ctx context.Context, orders *storage.OrderStore, client binance.Client, apiID, env string, since, now time.Time) ([]storage.BinanceIncomeRecord, error) {
	state, stateFound, err := orders.LoadBinanceIncomeSyncState(apiID, env)
	if err != nil {
		return nil, &analysisIncomeStorageError{err: err}
	}
	all := make([]binance.Income, 0)
	coveredSince := since.UnixMilli()
	if stateFound {
		coveredSince = state.CoveredSinceMS
		if since.UnixMilli() < state.CoveredSinceMS {
			backfillEnd := time.UnixMilli(state.CoveredSinceMS - 1).UTC()
			rows, fetchErr := fetchBinanceAnalysisIncome(ctx, client, since, backfillEnd)
			if fetchErr != nil {
				return nil, fetchErr
			}
			all = append(all, rows...)
			coveredSince = since.UnixMilli()
		}
		incrementalStart := state.LastSyncedMS - int64(time.Minute/time.Millisecond)
		if incrementalStart < coveredSince {
			incrementalStart = coveredSince
		}
		if incrementalStart <= now.UnixMilli() {
			rows, fetchErr := fetchBinanceAnalysisIncome(ctx, client, time.UnixMilli(incrementalStart).UTC(), now)
			if fetchErr != nil {
				return nil, fetchErr
			}
			all = append(all, rows...)
		}
	} else {
		all, err = fetchBinanceAnalysisIncome(ctx, client, since, now)
		if err != nil {
			return nil, err
		}
	}
	all = deduplicateBinanceIncome(all)
	stored := make([]storage.BinanceIncomeRecord, 0, len(all))
	for _, row := range all {
		stored = append(stored, storage.BinanceIncomeRecord{
			IncomeKey: binanceIncomeKey(row), Symbol: row.Symbol, IncomeType: row.IncomeType,
			Income: row.Income, Asset: row.Asset, Info: row.Info,
			TranID: strconv.FormatInt(row.TranID, 10), TradeID: row.TradeID, Time: row.Time,
		})
	}
	state = storage.BinanceIncomeSyncState{CoveredSinceMS: coveredSince, LastSyncedMS: now.UnixMilli(), UpdatedAt: now}
	if err := orders.SaveBinanceIncomeSync(apiID, env, stored, state, now); err != nil {
		return nil, &analysisIncomeStorageError{err: err}
	}
	persisted, err := orders.ListBinanceIncome(apiID, env, since, now)
	if err != nil {
		return nil, &analysisIncomeStorageError{err: err}
	}
	return persisted, nil
}

func allocateBinanceFunding(rows []analysisPositionTrade, incomes []binance.Income, apiID string, displaySince time.Time) []binance.Income {
	unallocated := make([]binance.Income, 0)
	for _, income := range incomes {
		if !strings.EqualFold(strings.TrimSpace(income.IncomeType), "FUNDING_FEE") {
			continue
		}
		amount, ok := parseAnyFloat(income.Income)
		if !ok || !strings.EqualFold(strings.TrimSpace(income.Asset), "USDT") {
			if time.UnixMilli(income.Time).Before(displaySince) {
				continue
			}
			unallocated = append(unallocated, income)
			continue
		}
		at := income.Time
		weights := make([]float64, len(rows))
		totalWeight := 0.0
		for i := range rows {
			row := &rows[i]
			if !strings.EqualFold(strings.TrimSpace(row.Exchange), trading.ExchangeBinance) ||
				(row.APIID != "" && apiID != "" && row.APIID != apiID) ||
				!strings.EqualFold(strings.TrimSpace(row.InstID), strings.TrimSpace(income.Symbol)) ||
				row.EntryTS > at || row.ExitTS < at {
				continue
			}
			qty, qtyOK := parsePositiveFloat(row.Qty)
			price, priceOK := parsePositiveFloat(row.EntryPx)
			if !qtyOK || !priceOK {
				continue
			}
			weight := qty * price
			if weight <= 0 || math.IsNaN(weight) || math.IsInf(weight, 0) {
				continue
			}
			weights[i] = weight
			totalWeight += weight
		}
		if totalWeight == 0 {
			if time.UnixMilli(income.Time).Before(displaySince) {
				continue
			}
			unallocated = append(unallocated, income)
			continue
		}
		for i, weight := range weights {
			if weight == 0 {
				continue
			}
			share := amount * weight / totalWeight
			rows[i].FundingFee = trading.NormalizeFloat(parseFloat(rows[i].FundingFee) + share)
			rows[i].NetPnL = trading.NormalizeFloat(parseFloat(rows[i].NetPnL) + share)
		}
	}
	return unallocated
}

type analysisOpenPositionsResponse struct {
	OK           bool                    `json:"ok"`
	APIID        string                  `json:"api_id"`
	BinanceAPIID string                  `json:"binance_api_id,omitempty"`
	GateAPIID    string                  `json:"gate_api_id,omitempty"`
	Env          string                  `json:"env"`
	PriceDays    int                     `json:"price_days"`
	PNLDays      int                     `json:"pnl_days"`
	PNLMinutes   int                     `json:"pnl_minutes"`
	RefreshedAt  time.Time               `json:"refreshed_at"`
	Cache        analysisCacheStatus     `json:"cache"`
	Source       analysisSourceStatus    `json:"source"`
	Total        int                     `json:"total"`
	Positions    []analysisPositionTrade `json:"positions"`
}

type analysisFillsResponse struct {
	OK           bool                 `json:"ok"`
	APIID        string               `json:"api_id"`
	BinanceAPIID string               `json:"binance_api_id,omitempty"`
	GateAPIID    string               `json:"gate_api_id,omitempty"`
	Env          string               `json:"env"`
	PriceDays    int                  `json:"price_days"`
	PNLDays      int                  `json:"pnl_days"`
	PNLMinutes   int                  `json:"pnl_minutes"`
	RefreshedAt  time.Time            `json:"refreshed_at"`
	Cache        analysisCacheStatus  `json:"cache"`
	Source       analysisSourceStatus `json:"source"`
	Total        int                  `json:"total"`
	Trades       []analysisTrade      `json:"trades"`
}

type analysisCacheStatus struct {
	Hit      bool      `json:"hit"`
	Stale    bool      `json:"stale"`
	CachedAt time.Time `json:"cached_at,omitempty"`
	CacheKey string    `json:"cache_key"`
}

type analysisSourceStatus struct {
	Balance string `json:"balance"`
	Price   string `json:"price"`
	Fills   string `json:"fills"`
	Funding string `json:"funding,omitempty"`
	Gate    string `json:"gate,omitempty"`
}

type analysisBalance struct {
	TotalEq   string                  `json:"total_eq"`
	AdjEq     string                  `json:"adj_eq,omitempty"`
	AvailEq   string                  `json:"avail_eq,omitempty"`
	Currency  string                  `json:"currency"`
	UpdatedAt string                  `json:"updated_at,omitempty"`
	EqSource  string                  `json:"eq_source,omitempty"`
	Details   []analysisBalanceDetail `json:"details"`
}

type analysisBalanceDetail struct {
	Ccy       string `json:"ccy"`
	Eq        string `json:"eq"`
	EqUsd     string `json:"eq_usd"`
	AvailBal  string `json:"avail_bal,omitempty"`
	AvailEq   string `json:"avail_eq,omitempty"`
	CashBal   string `json:"cash_bal,omitempty"`
	FrozenBal string `json:"frozen_bal,omitempty"`
	DisEq     string `json:"dis_eq,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type analysisPricePoint struct {
	Time    time.Time `json:"time"`
	TS      int64     `json:"ts"`
	Open    string    `json:"open"`
	High    string    `json:"high"`
	Low     string    `json:"low"`
	Close   string    `json:"close"`
	Confirm string    `json:"confirm,omitempty"`
}

type analysisBalancePoint struct {
	Time             time.Time `json:"time"`
	TS               int64     `json:"ts"`
	Value            float64   `json:"value"`
	Currency         string    `json:"currency,omitempty"`
	EqSource         string    `json:"eq_source,omitempty"`
	Eq               string    `json:"eq,omitempty"`
	EqUsd            string    `json:"eq_usd,omitempty"`
	AvailEq          string    `json:"avail_eq,omitempty"`
	AvailBal         string    `json:"avail_bal,omitempty"`
	CashBal          string    `json:"cash_bal,omitempty"`
	FrozenBal        string    `json:"frozen_bal,omitempty"`
	ObservedAt       time.Time `json:"observed_at"`
	BalanceUpdatedAt string    `json:"balance_updated_at,omitempty"`
}

type balanceOverviewResponse struct {
	OK          bool                      `json:"ok"`
	Env         string                    `json:"env"`
	Days        int                       `json:"days"`
	Minutes     int                       `json:"minutes"`
	RefreshedAt time.Time                 `json:"refreshed_at"`
	Exchanges   []exchangeBalanceOverview `json:"exchanges"`
}

type exchangeBalanceOverview struct {
	Exchange      string                 `json:"exchange"`
	Label         string                 `json:"label"`
	Env           string                 `json:"env"`
	Configured    bool                   `json:"configured"`
	Status        string                 `json:"status"`
	APIID         string                 `json:"api_id,omitempty"`
	Error         string                 `json:"error,omitempty"`
	Balance       analysisBalance        `json:"balance"`
	BalancePoints []analysisBalancePoint `json:"balance_points"`
	Window        analysisBalanceWindow  `json:"window"`
	PeriodPeak    *analysisEquityPeak    `json:"period_peak,omitempty"`
	AllTimePeak   *analysisEquityPeak    `json:"all_time_peak,omitempty"`
	RefreshedAt   time.Time              `json:"refreshed_at,omitempty"`
}

type analysisBalanceWindow struct {
	StartValue     float64   `json:"start_value"`
	CurrentValue   float64   `json:"current_value"`
	Change         float64   `json:"change"`
	ChangePct      float64   `json:"change_pct"`
	MaxDrawdown    float64   `json:"max_drawdown"`
	MaxDrawdownPct float64   `json:"max_drawdown_pct"`
	StartTime      time.Time `json:"start_time,omitempty"`
	CurrentTime    time.Time `json:"current_time,omitempty"`
	Warnings       []string  `json:"warnings,omitempty"`
}

type analysisSymbolStats struct {
	Exchange            string  `json:"exchange,omitempty"`
	InstID              string  `json:"inst_id"`
	TradeCount          int     `json:"trade_count"`
	Wins                int     `json:"wins"`
	Losses              int     `json:"losses"`
	Flats               int     `json:"flats"`
	GrossProfit         float64 `json:"gross_profit"`
	GrossLoss           float64 `json:"gross_loss"`
	Fees                float64 `json:"fees"`
	Turnover            float64 `json:"turnover"`
	NetPnL              float64 `json:"net_pnl"`
	ClosedFees          float64 `json:"closed_fees"`
	ClosedTurnover      float64 `json:"closed_turnover"`
	WinRate             float64 `json:"win_rate"`
	ProfitFactor        float64 `json:"profit_factor"`
	ProfitFactorText    string  `json:"profit_factor_text,omitempty"`
	PayoffRatio         float64 `json:"payoff_ratio"`
	AvgHoldingSeconds   float64 `json:"avg_holding_seconds,omitempty"`
	AvgLeverage         float64 `json:"avg_leverage,omitempty"`
	Strategy            string  `json:"strategy,omitempty"`
	Side                string  `json:"side,omitempty"`
	holdingSecondsTotal float64 `json:"-"`
	holdingSecondsCount int     `json:"-"`
	leverageTotal       float64 `json:"-"`
	leverageCount       int     `json:"-"`
	strategyMixed       bool    `json:"-"`
	sideMixed           bool    `json:"-"`
}

type analysisTrade struct {
	SourceConfirmed   bool                      `json:"source_confirmed,omitempty"`
	closingCycle      int                       `json:"-"`
	Exchange          string                    `json:"exchange"`
	APIID             string                    `json:"api_id,omitempty"`
	InstID            string                    `json:"inst_id"`
	TradeID           string                    `json:"trade_id"`
	OrdID             string                    `json:"ord_id,omitempty"`
	Side              string                    `json:"side,omitempty"`
	PosSide           string                    `json:"pos_side,omitempty"`
	PositionEffect    string                    `json:"position_effect,omitempty"`
	FillPx            string                    `json:"fill_px,omitempty"`
	EntryPx           string                    `json:"entry_px,omitempty"`
	EntrySide         string                    `json:"entry_side,omitempty"`
	FillSz            string                    `json:"fill_sz,omitempty"`
	Turnover          string                    `json:"turnover,omitempty"`
	FillPnl           string                    `json:"fill_pnl,omitempty"`
	Fee               string                    `json:"fee,omitempty"`
	FeeCcy            string                    `json:"fee_ccy,omitempty"`
	Margin            string                    `json:"margin"`
	PositionAmount    string                    `json:"position_amount,omitempty"`
	Leverage          int                       `json:"leverage"`
	FundingFee        string                    `json:"funding_fee"`
	NetPnL            string                    `json:"net_pnl"`
	Operation         string                    `json:"operation,omitempty"`
	OperationSource   string                    `json:"operation_source,omitempty"`
	Strategy          string                    `json:"strategy,omitempty"`
	SourceAction      string                    `json:"-"`
	GammaFlipSnapshot *domain.GammaFlipSnapshot `json:"gamma_flip_snapshot,omitempty"`
	FillTime          time.Time                 `json:"fill_time"`
	FillTS            int64                     `json:"fill_ts"`
	FillCount         int                       `json:"fill_count"`
}

type analysisPositionTrade struct {
	Exchange             string                    `json:"exchange"`
	APIID                string                    `json:"api_id,omitempty"`
	InstID               string                    `json:"inst_id"`
	Side                 string                    `json:"side"`
	EntryTime            time.Time                 `json:"entry_time"`
	EntryTS              int64                     `json:"entry_ts"`
	ExitTime             time.Time                 `json:"exit_time"`
	ExitTS               int64                     `json:"exit_ts"`
	EntryPx              string                    `json:"entry_px,omitempty"`
	ExitPx               string                    `json:"exit_px,omitempty"`
	Qty                  string                    `json:"qty,omitempty"`
	Margin               string                    `json:"margin,omitempty"`
	Leverage             int                       `json:"leverage,omitempty"`
	RealizedPnL          string                    `json:"realized_pnl,omitempty"`
	Fee                  string                    `json:"fee,omitempty"`
	FeeCcy               string                    `json:"fee_ccy,omitempty"`
	NetPnL               string                    `json:"net_pnl,omitempty"`
	FundingFee           string                    `json:"-"`
	Turnover             string                    `json:"turnover,omitempty"`
	GammaDirection       string                    `json:"gamma_direction,omitempty"`
	GammaFlipSnapshot    *domain.GammaFlipSnapshot `json:"gamma_flip_snapshot,omitempty"`
	Strategy             string                    `json:"strategy,omitempty"`
	EntryOperation       string                    `json:"entry_operation,omitempty"`
	EntryOperationSource string                    `json:"entry_operation_source,omitempty"`
	ExitOperation        string                    `json:"exit_operation,omitempty"`
	ExitOperationSource  string                    `json:"exit_operation_source,omitempty"`
	ExitSource           string                    `json:"exit_source,omitempty"`
	MinHoldingViolation  bool                      `json:"min_holding_violation,omitempty"`
	EntryOrdID           string                    `json:"entry_ord_id,omitempty"`
	ExitOrdID            string                    `json:"exit_ord_id,omitempty"`
	FillCount            int                       `json:"fill_count"`
	PricePrecision       *int                      `json:"price_precision,omitempty"`
	QuantityPrecision    *int                      `json:"quantity_precision,omitempty"`
}

type analysisGateContractMeta struct {
	Precision          symbolDisplayPrecision
	ContractMultiplier float64
}

func (s *Server) StartUSDTBalanceSampler(ctx context.Context) {
	if s.ConfigStore == nil || s.Orders == nil || (s.OKXCredentials == nil && s.OKXLiveCredentials == nil && s.BinanceCredentials == nil && s.BinanceLiveCredentials == nil && s.GateCredentials == nil && s.GateLiveCredentials == nil) {
		return
	}
	go s.runUSDTBalanceSampler(ctx, usdtSampleInterval)
}

func (s *Server) runUSDTBalanceSampler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = usdtSampleInterval
	}
	s.sampleConfiguredUSDTBalances(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.sampleConfiguredUSDTBalances(ctx)
		}
	}
}

func (s *Server) sampleConfiguredUSDTBalances(ctx context.Context) {
	if s.ConfigStore == nil {
		return
	}
	cfg := s.ConfigStore.Get()
	now := s.now()
	for _, envName := range []string{config.EnvDemo, config.EnvLive} {
		envCfg := configForTradeEnv(cfg, envName)
		for _, exchange := range []string{trading.ExchangeOKX, trading.ExchangeBinance, trading.ExchangeGate} {
			var apiIDs []string
			switch exchange {
			case trading.ExchangeOKX:
				if s.DisableOKX {
					continue
				}
				if store := s.okxCredentialsForSampling(envName); store != nil {
					apiIDs = configuredAPIIDs(store.Status())
				}
			case trading.ExchangeBinance:
				if store := s.binanceCredentialsForSampling(envName); store != nil {
					apiIDs = configuredBinanceAPIIDs(store.Status())
				}
			case trading.ExchangeGate:
				if store := s.gateCredentialsForSampling(envName); store != nil {
					apiIDs = configuredGateAPIIDs(store.Status())
				}
			}
			for _, requestedAPIID := range apiIDs {
				sampleCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := s.sampleConfiguredAccount(sampleCtx, envCfg, exchange, requestedAPIID, envName, now)
				cancel()
				if err != nil && s.Logger != nil {
					s.Logger.Warn("failed to sample account equity and positions", "exchange", exchange, "api_id", requestedAPIID, "env", envName, "error", err)
				}
			}
		}
	}
}

func (s *Server) sampleConfiguredAccount(ctx context.Context, cfg config.Config, exchange, apiID, envName string, now time.Time) error {
	var err error
	switch exchange {
	case trading.ExchangeOKX:
		err = s.sampleUSDTBalance(ctx, cfg, apiID, envName, now)
	case trading.ExchangeBinance:
		err = s.sampleBinanceUSDTBalance(ctx, cfg, apiID, envName, now)
	case trading.ExchangeGate:
		err = s.sampleGateUSDTBalance(ctx, cfg, apiID, envName, now)
	default:
		return fmt.Errorf("unsupported exchange %q", exchange)
	}
	if err != nil {
		return err
	}
	return s.capturePositionSnapshot(ctx, cfg, exchange, apiID, envName, now)
}

func (s *Server) okxCredentialsForSampling(env string) *okx.CredentialStore {
	if env == config.EnvLive {
		return s.OKXLiveCredentials
	}
	return s.OKXCredentials
}

func (s *Server) binanceCredentialsForSampling(env string) *binance.CredentialStore {
	if env == config.EnvLive {
		return s.BinanceLiveCredentials
	}
	return s.BinanceCredentials
}

func (s *Server) gateCredentialsForSampling(env string) *gate.CredentialStore {
	if env == config.EnvLive {
		return s.GateLiveCredentials
	}
	return s.GateCredentials
}

func configuredAPIIDs(status okx.CredentialStatus) []string {
	ids := make([]string, 0, len(status.Credentials))
	seen := map[string]bool{}
	for _, account := range status.Credentials {
		id := strings.TrimSpace(account.ID)
		if id == "" || !account.Configured || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	activeID := strings.TrimSpace(status.ActiveID)
	if len(ids) == 0 && status.Configured && activeID != "" {
		ids = append(ids, activeID)
	}
	return ids
}

func activeAPIIDs(configured bool, activeID string) []string {
	activeID = strings.TrimSpace(activeID)
	if !configured || activeID == "" {
		return nil
	}
	return []string{activeID}
}

func configuredBinanceAPIIDs(status binance.CredentialStatus) []string {
	ids := make([]string, 0, len(status.Credentials))
	seen := map[string]bool{}
	for _, account := range status.Credentials {
		id := strings.TrimSpace(account.ID)
		if id == "" || !account.Configured || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	activeID := strings.TrimSpace(status.ActiveID)
	if len(ids) == 0 && status.Configured && activeID != "" {
		ids = append(ids, activeID)
	}
	return ids
}

func configuredGateAPIIDs(status gate.CredentialStatus) []string {
	ids := make([]string, 0, len(status.Credentials))
	seen := map[string]bool{}
	for _, account := range status.Credentials {
		id := strings.TrimSpace(account.ID)
		if id == "" || !account.Configured || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	activeID := strings.TrimSpace(status.ActiveID)
	if len(ids) == 0 && status.Configured && activeID != "" {
		ids = append(ids, activeID)
	}
	return ids
}

func (s *Server) sampleUSDTBalance(ctx context.Context, cfg config.Config, requestedAPIID, envName string, now time.Time) error {
	store := s.okxCredentialsForSampling(envName)
	if store == nil {
		return errors.New("OKX credential store is not configured")
	}
	creds, apiID, err := store.OKXCredentials(requestedAPIID)
	if err != nil {
		return err
	}
	client := s.analysisOKXClient(cfg, creds)
	_, err = s.fetchAnalysisBalance(ctx, client, apiID, envName, now)
	return err
}

func (s *Server) sampleBinanceUSDTBalance(ctx context.Context, cfg config.Config, requestedAPIID, envName string, now time.Time) error {
	store := s.binanceCredentialsForSampling(envName)
	if store == nil {
		return errors.New("Binance credential store is not configured")
	}
	creds, apiID, err := store.BinanceCredentials(requestedAPIID)
	if err != nil {
		return err
	}
	client := s.analysisBinanceClient(cfg, creds)
	_, err = s.fetchBinanceAnalysisBalance(ctx, client, apiID, envName, now)
	return err
}

func (s *Server) sampleGateUSDTBalance(ctx context.Context, cfg config.Config, requestedAPIID, envName string, now time.Time) error {
	store := s.gateCredentialsForSampling(envName)
	if store == nil {
		return errors.New("Gate credential store is not configured")
	}
	creds, apiID, err := store.GateCredentials(requestedAPIID)
	if err != nil {
		return err
	}
	account, err := (gate.Client{BaseURL: cfg.GateBaseURL(), Credentials: creds, HTTPClient: s.GateHTTPClient}).Account(ctx)
	if err != nil {
		return err
	}
	balance := analysisBalanceFromGate(account, now)
	if err := s.recordGateUSDTBalanceSnapshot(apiID, envName, balance, now); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to write USDT balance snapshot", "exchange", trading.ExchangeGate, "api_id", apiID, "env", envName, "error", err)
	}
	return nil
}

func (s *Server) handleBalanceOverview(w http.ResponseWriter, r *http.Request) {
	metricWriter, finishMetric := s.trackTVBotReadEndpoint(w, r, "balances/overview")
	defer finishMetric()
	w = metricWriter
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	if s.Orders == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "order database is not configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	cfg, err := configForRequestedTradeEnv(s.ConfigStore.Get(), r.URL.Query().Get("env"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_environment", err.Error())
		return
	}
	minutes, days := balanceWindowQuery(r)
	now := s.now()
	envName := analysisEnvName(cfg)
	okxAPIID := strings.TrimSpace(r.URL.Query().Get("api_id"))
	binanceAPIID := strings.TrimSpace(r.URL.Query().Get("binance_api_id"))
	primary := s.primaryExchangeForConfig(cfg)
	response := balanceOverviewResponse{
		OK:          true,
		Env:         envName,
		Days:        days,
		Minutes:     minutes,
		RefreshedAt: now.UTC(),
		Exchanges: []exchangeBalanceOverview{
			balanceOverviewForExchange(ctx, s, cfg, primary, trading.ExchangeBinance, envName, binanceAPIID, minutes, now),
			balanceOverviewForExchange(ctx, s, cfg, primary, trading.ExchangeGate, envName, strings.TrimSpace(r.URL.Query().Get("gate_api_id")), minutes, now),
		},
	}
	if !s.DisableOKX {
		response.Exchanges = append([]exchangeBalanceOverview{balanceOverviewForExchange(ctx, s, cfg, primary, trading.ExchangeOKX, envName, okxAPIID, minutes, now)}, response.Exchanges...)
	}
	for _, exchange := range response.Exchanges {
		if exchange.Status == "stale" {
			metricWriter.staleData = true
			break
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func balanceOverviewForExchange(ctx context.Context, s *Server, cfg config.Config, primary, exchange, envName, requestedAPIID string, minutes int, now time.Time) exchangeBalanceOverview {
	if exchange != primary {
		return s.storedBalanceOverviewForExchange(exchange, envName, requestedAPIID, minutes, now)
	}
	switch exchange {
	case trading.ExchangeOKX:
		return s.balanceOverviewForOKX(ctx, cfg, envName, requestedAPIID, minutes, now)
	case trading.ExchangeBinance:
		return s.balanceOverviewForBinance(ctx, cfg, envName, requestedAPIID, minutes, now)
	default:
		return s.balanceOverviewForGate(ctx, cfg, envName, requestedAPIID, minutes, now)
	}
}

func (s *Server) storedBalanceOverviewForExchange(exchange, envName, requestedAPIID string, minutes int, now time.Time) exchangeBalanceOverview {
	out := exchangeBalanceOverview{
		Exchange:    exchange,
		Label:       primaryExchangeLabel(exchange),
		Env:         envName,
		Status:      "read_only",
		RefreshedAt: now.UTC(),
	}
	requestedAPIID = strings.TrimSpace(requestedAPIID)
	switch exchange {
	case trading.ExchangeOKX:
		store := s.okxCredentialsForSampling(envName)
		if store == nil {
			return out
		}
		status := store.Status()
		out.Configured = status.Configured
		out.APIID = requestedAPIID
		if out.APIID == "" {
			out.APIID = strings.TrimSpace(status.ActiveID)
		}
		if out.APIID == "" && len(configuredAPIIDs(status)) > 0 {
			out.APIID = configuredAPIIDs(status)[0]
		}
		if out.Configured {
			if _, _, err := store.OKXCredentials(out.APIID); err != nil {
				out.Status = "error"
				out.Error = "指定 OKX 账户未配置"
				return out
			}
		}
	case trading.ExchangeBinance:
		store := s.binanceCredentialsForSampling(envName)
		if store == nil {
			return out
		}
		status := store.Status()
		out.Configured = status.Configured
		out.APIID = requestedAPIID
		if out.APIID == "" {
			out.APIID = strings.TrimSpace(status.ActiveID)
		}
		if out.APIID == "" && len(configuredBinanceAPIIDs(status)) > 0 {
			out.APIID = configuredBinanceAPIIDs(status)[0]
		}
		if out.Configured {
			if _, _, err := store.BinanceCredentials(out.APIID); err != nil {
				out.Status = "error"
				out.Error = "指定 Binance 账户未配置"
				return out
			}
		}
	case trading.ExchangeGate:
		store := s.gateCredentialsForSampling(envName)
		if store == nil {
			return out
		}
		status := store.Status()
		out.Configured = status.Configured
		out.APIID = requestedAPIID
		if out.APIID == "" {
			out.APIID = strings.TrimSpace(status.ActiveID)
		}
		if out.APIID == "" && len(configuredGateAPIIDs(status)) > 0 {
			out.APIID = configuredGateAPIIDs(status)[0]
		}
		if out.Configured {
			if _, _, err := store.GateCredentials(out.APIID); err != nil {
				out.Status = "error"
				out.Error = "指定 Gate 账户未配置"
				return out
			}
		}
	}
	if !out.Configured || out.APIID == "" {
		out.Status = "not_configured"
		return out
	}
	var ignoredBalancePoints int
	out.BalancePoints, ignoredBalancePoints = s.balanceOverviewPoints(exchange, out.APIID, envName, minutes, now)
	if cached, ok := analysisBalanceFromLatestPoint(out.BalancePoints); ok {
		out.Balance = cached
	}
	out.Window = balanceWindowStats(out.BalancePoints, out.Balance)
	appendIgnoredBalancePointWarning(&out.Window, ignoredBalancePoints)
	s.attachBalancePeaks(&out, minutes, now)
	return out
}

func balanceWindowQuery(r *http.Request) (int, int) {
	if raw := strings.TrimSpace(r.URL.Query().Get("minutes")); raw != "" {
		minutes, err := strconv.Atoi(raw)
		if err != nil || minutes < 0 {
			minutes = defaultPriceDays * 24 * 60
		}
		if minutes > maxBalanceMinutes {
			minutes = maxBalanceMinutes
		}
		days := 0
		if minutes > 0 {
			days = int(math.Ceil(float64(minutes) / (24 * 60)))
		}
		return minutes, days
	}
	days := positiveIntQuery(r, "days", defaultPriceDays)
	minutes := days * 24 * 60
	if minutes > maxBalanceMinutes {
		minutes = maxBalanceMinutes
		days = maxBalanceMinutes / (24 * 60)
	}
	return minutes, days
}

func (s *Server) handleAnalysis(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	if s.Orders == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "order database is not configured")
		return
	}
	cfg := s.ConfigStore.Get()
	priceDays := positiveIntQuery(r, "price_days", defaultPriceDays)
	pnlDays := positiveIntQuery(r, "pnl_days", defaultPNLDays)
	pnlMinutes := analysisPNLMinutesFromQuery(r, pnlDays)
	refresh := strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	apiID := strings.TrimSpace(r.URL.Query().Get("api_id"))
	binanceAPIID := strings.TrimSpace(r.URL.Query().Get("binance_api_id"))
	gateAPIID := strings.TrimSpace(r.URL.Query().Get("gate_api_id"))
	resp, err := s.buildAnalysis(r.Context(), cfg, apiID, binanceAPIID, priceDays, pnlMinutes, refresh, gateAPIID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAnalysisSummary(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	metricWriter := &analysisMetricResponseWriter{ResponseWriter: w}
	var cacheStatus analysisCacheStatus
	defer func() { s.logAnalysisMetric(r, "summary", startedAt, metricWriter.bytes, cacheStatus) }()
	if r.Method != http.MethodGet {
		writeError(metricWriter, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	resp, err := s.loadAnalysisSummarySnapshot(r.Context(), r)
	if err != nil {
		writeError(metricWriter, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	cacheStatus = resp.Cache
	writeJSON(metricWriter, http.StatusOK, analysisSummaryResponseFrom(resp))
}

func (s *Server) handleAnalysisTrades(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	metricWriter := &analysisMetricResponseWriter{ResponseWriter: w}
	var cacheStatus analysisCacheStatus
	defer func() { s.logAnalysisMetric(r, "trades", startedAt, metricWriter.bytes, cacheStatus) }()
	if r.Method != http.MethodGet {
		writeError(metricWriter, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	resp, err := s.loadAnalysisTradeSnapshot(r.Context(), r)
	if err != nil {
		writeError(metricWriter, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	cacheStatus = resp.Cache
	page, pageSize := analysisPageQuery(r)
	rows := filterAnalysisPositionTrades(resp.PositionTrades, r)
	// Compute the displayed totals from the same filtered rows before pagination.
	_, exchangeSummaries, symbols := computeStats(config.Config{}, rows, nil, time.Time{})
	syncStatus := binanceAnalysisFillSyncStatus{State: "idle"}
	if normalizeAnalysisExchange(r.URL.Query().Get("exchange")) == trading.ExchangeBinance && strings.TrimSpace(resp.BinanceAPIID) != "" {
		if request, requestErr := s.analysisProjectionRequest(r); requestErr == nil {
			refreshKey := fmt.Sprintf("%p|%s", s.Orders, request.cacheKey)
			s.startAnalysisRefresh(refreshKey, request.cacheKey, request.cfg, request.requestedAPIID, request.requestedBinanceAPIID, request.requestedGateAPIID, request.priceDays, request.pnlMinutes)
			syncStatus = globalBinanceAnalysisFillSyncManager.status(binanceAnalysisFillSyncKey(s.Orders, resp.BinanceAPIID, resp.Env))
		}
	}
	var syncUpdatedAt *time.Time
	if !syncStatus.UpdatedAt.IsZero() {
		updatedAt := syncStatus.UpdatedAt
		syncUpdatedAt = &updatedAt
	}
	total := len(rows)
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	trades := append([]analysisPositionTrade(nil), rows[start:end]...)
	writeJSON(metricWriter, http.StatusOK, analysisTradesPageResponse{
		OK:                resp.OK,
		APIID:             resp.APIID,
		BinanceAPIID:      resp.BinanceAPIID,
		GateAPIID:         resp.GateAPIID,
		Env:               resp.Env,
		PriceDays:         resp.PriceDays,
		PNLDays:           resp.PNLDays,
		PNLMinutes:        resp.PNLMinutes,
		RefreshedAt:       resp.RefreshedAt,
		Cache:             resp.Cache,
		Source:            resp.Source,
		Exchange:          normalizeAnalysisExchange(r.URL.Query().Get("exchange")),
		Page:              page,
		PageSize:          pageSize,
		Total:             total,
		TotalPages:        totalPages,
		Trades:            trades,
		ExchangeSummaries: exchangeSummaries,
		Symbols:           symbols,
		SyncState:         syncStatus.State,
		SyncUpdatedAt:     syncUpdatedAt,
		SyncError:         syncStatus.Error,
	})
}

func (s *Server) handleAnalysisIncome(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	if s.Orders == nil || s.ConfigStore == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "order database is not configured")
		return
	}
	cfg := s.ConfigStore.Get()
	apiID := strings.TrimSpace(r.URL.Query().Get("binance_api_id"))
	creds, resolvedAPIID, ok := s.analysisBinanceCredentials(cfg, apiID)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "binance_not_configured", "Binance API is not configured")
		return
	}
	minutes := analysisPNLMinutesFromQuery(r, defaultPNLDays)
	now := s.now().UTC().Truncate(time.Minute)
	since := analysisPNLSince(now, minutes)
	env := analysisEnvName(cfg)
	client := s.analysisBinanceClient(cfg, creds)
	persisted, err := syncBinanceAnalysisIncome(r.Context(), s.Orders, client, resolvedAPIID, env, since, now)
	if err != nil {
		var storageErr *analysisIncomeStorageError
		if errors.As(err, &storageErr) {
			writeError(w, http.StatusInternalServerError, "binance_income_storage_failed", storageErr.Error())
		} else {
			writeError(w, http.StatusBadGateway, "binance_income_failed", err.Error())
		}
		return
	}
	incomes := make([]binance.Income, 0, len(persisted))
	for _, row := range persisted {
		tranID, _ := strconv.ParseInt(row.TranID, 10, 64)
		incomes = append(incomes, binance.Income{
			Symbol: row.Symbol, IncomeType: row.IncomeType, Income: row.Income,
			Asset: row.Asset, Info: row.Info, TranID: tranID, TradeID: row.TradeID, Time: row.Time,
		})
	}
	page, pageSize := analysisPageQuery(r)
	total := len(incomes)
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	incomes = append([]binance.Income(nil), incomes[start:end]...)
	writeJSON(w, http.StatusOK, analysisIncomePageResponse{
		OK: true, APIID: resolvedAPIID, Env: env, PNLMinutes: minutes,
		StartTime: since, EndTime: now, RefreshedAt: now,
		Cache: analysisCacheStatus{CachedAt: now, CacheKey: "binance_income|" + resolvedAPIID + "|" + env},
		Page:  page, PageSize: pageSize, Total: total, TotalPages: totalPages, Incomes: incomes,
	})
}

func (s *Server) handleAnalysisOpenPositions(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	metricWriter := &analysisMetricResponseWriter{ResponseWriter: w}
	var cacheStatus analysisCacheStatus
	defer func() { s.logAnalysisMetric(r, "open-positions", startedAt, metricWriter.bytes, cacheStatus) }()
	if r.Method != http.MethodGet {
		writeError(metricWriter, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	resp, err := s.loadAnalysisTradeSnapshot(r.Context(), r)
	if err != nil {
		writeError(metricWriter, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	cacheStatus = resp.Cache
	rows := filterAnalysisPositionTrades(resp.OpenPositionTrades, r)
	writeJSON(metricWriter, http.StatusOK, analysisOpenPositionsResponse{
		OK:           resp.OK,
		APIID:        resp.APIID,
		BinanceAPIID: resp.BinanceAPIID,
		GateAPIID:    resp.GateAPIID,
		Env:          resp.Env,
		PriceDays:    resp.PriceDays,
		PNLDays:      resp.PNLDays,
		PNLMinutes:   resp.PNLMinutes,
		RefreshedAt:  resp.RefreshedAt,
		Cache:        resp.Cache,
		Source:       resp.Source,
		Total:        len(rows),
		Positions:    rows,
	})
}

func (s *Server) handleAnalysisRecords(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	resp, err := s.loadAnalysisTradeSnapshot(r.Context(), r)
	if err != nil {
		writeError(w, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	rows := filterAnalysisFills(resp.RawTrades, r)
	if normalizeAnalysisExchange(r.URL.Query().Get("exchange")) == trading.ExchangeBinance {
		rows = binanceAnalysisClosingRecords(rows)
	}
	since := analysisPNLSince(s.now().UTC(), resp.PNLMinutes).UnixMilli()
	filtered := rows[:0]
	for _, row := range rows {
		if row.FillTS >= since {
			filtered = append(filtered, row)
		}
	}
	if normalizeAnalysisExchange(r.URL.Query().Get("exchange")) == trading.ExchangeBinance {
		filtered = aggregateBinanceSmallClosingRecords(filtered)
	}
	page, size := analysisPageQuery(r)
	total := len(filtered)
	pages := (total + size - 1) / size
	if pages > 0 && page > pages {
		page = pages
	}
	start := (page - 1) * size
	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}
	syncStatus := binanceAnalysisFillSyncStatus{State: "idle"}
	if normalizeAnalysisExchange(r.URL.Query().Get("exchange")) == trading.ExchangeBinance && strings.TrimSpace(resp.BinanceAPIID) != "" {
		if request, requestErr := s.analysisProjectionRequest(r); requestErr == nil {
			refreshKey := fmt.Sprintf("%p|%s", s.Orders, request.cacheKey)
			s.startAnalysisRefresh(refreshKey, request.cacheKey, request.cfg, request.requestedAPIID, request.requestedBinanceAPIID, request.requestedGateAPIID, request.priceDays, request.pnlMinutes)
			syncStatus = globalBinanceAnalysisFillSyncManager.status(binanceAnalysisFillSyncKey(s.Orders, resp.BinanceAPIID, resp.Env))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": resp.OK, "page": page, "page_size": size, "total": total, "total_pages": pages, "trades": filtered[start:end], "sync_state": syncStatus.State, "sync_error": syncStatus.Error})
}

// binanceAnalysisClosingRecords matches fills in chronological order before pagination.
// Hidden zero-PnL fill fees are carried to the last visible close of a completed position.
func binanceAnalysisClosingRecords(rows []analysisTrade) []analysisTrade {
	type lot struct {
		qty, price float64
		leverage   int
	}
	type book struct {
		lots  []lot
		fees  map[string]float64
		last  int
		cycle int
	}
	ordered := append([]analysisTrade(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].FillTS == ordered[j].FillTS {
			return ordered[i].TradeID < ordered[j].TradeID
		}
		return ordered[i].FillTS < ordered[j].FillTS
	})
	books := map[string]*book{}
	out := make([]analysisTrade, 0, len(rows))
	cycle := 0
	for _, row := range ordered {
		orderedFee := row
		pnl, parsed := parseAnyFloat(row.FillPnl)
		visible := !parsed || pnl != 0
		qty, qtyOK := parsePositiveFloat(row.FillSz)
		price, priceOK := parsePositiveFloat(row.FillPx)
		side := normalizeAnalysisPositionSide(row.PosSide)
		netMode := side == ""
		var matchedQty float64
		opening := analysisOpeningSideFromTradeSide(row.Side)
		closing := analysisClosingSideFromTradeSide(row.Side)
		base := strings.ToUpper(row.InstID) + "|" + row.APIID + "|"
		if side == "" {
			if b := books[base+closing]; b != nil && len(b.lots) > 0 {
				side = closing
			} else if visible {
				side = closing
			} else {
				side = opening
			}
		}
		key := base + side
		b := books[key]
		if b == nil {
			b = &book{fees: map[string]float64{}, last: -1}
			books[key] = b
		}
		isClose := side == closing
		if visible {
			if b.cycle == 0 {
				cycle++
				b.cycle = cycle
			}
			row.closingCycle = b.cycle
			row.EntrySide = side
			var matched, value, margin float64
			marginKnown := true
			left := qty
			if qtyOK && isClose {
				for left > positionEntrySizeEpsilon && len(b.lots) > 0 {
					l := &b.lots[0]
					n := math.Min(left, l.qty)
					matched += n
					matchedQty += n
					value += n * l.price
					if l.leverage > 0 {
						margin += n * l.price / float64(l.leverage)
					} else {
						marginKnown = false
					}
					l.qty -= n
					left -= n
					if l.qty <= positionEntrySizeEpsilon {
						b.lots = b.lots[1:]
					}
				}
			}
			if matched > 0 {
				row.EntryPx = trading.NormalizeFloat(value / matched)
			}
			row.Margin, row.PositionAmount = "", ""
			if qtyOK && math.Abs(matched-qty) <= positionEntrySizeEpsilon {
				row.PositionAmount = trading.NormalizeFloat(value)
				if marginKnown {
					row.Margin = trading.NormalizeFloat(margin)
				}
			}
			if b.last >= 0 {
				out[b.last].Fee, out[b.last].FeeCcy = "", ""
			}
			row.Fee, row.FeeCcy = "", ""
			out = append(out, row)
			b.last = len(out) - 1
		} else if isClose && qtyOK {
			left := qty
			for left > positionEntrySizeEpsilon && len(b.lots) > 0 {
				l := &b.lots[0]
				n := math.Min(left, l.qty)
				matchedQty += n
				l.qty -= n
				left -= n
				if l.qty <= positionEntrySizeEpsilon {
					b.lots = b.lots[1:]
				}
			}
		}
		fee, feeOK := parseAnyFloat(orderedFee.Fee)
		feeCurrency := strings.ToUpper(strings.TrimSpace(orderedFee.FeeCcy))
		reversal := netMode && isClose && matchedQty > positionEntrySizeEpsilon && qty-matchedQty > positionEntrySizeEpsilon && priceOK
		if feeOK {
			if reversal {
				b.fees[feeCurrency] += fee * matchedQty / qty
			} else {
				b.fees[feeCurrency] += fee
			}
		}
		if reversal {
			nextKey := base + opening
			next := books[nextKey]
			if next == nil {
				next = &book{fees: map[string]float64{}, last: -1}
				books[nextKey] = next
			}
			next.lots = append(next.lots, lot{qty - matchedQty, price, row.Leverage})
			if feeOK {
				next.fees[feeCurrency] += fee * (qty - matchedQty) / qty
			}
		}
		if !isClose && qtyOK && priceOK {
			b.lots = append(b.lots, lot{qty, price, row.Leverage})
		}
		if b.last >= 0 {
			target := &out[b.last]
			currencies := make([]string, 0, len(b.fees))
			for c := range b.fees {
				currencies = append(currencies, c)
			}
			sort.Strings(currencies)
			parts := make([]string, 0, len(currencies))
			for _, c := range currencies {
				parts = append(parts, strings.TrimSpace(trading.NormalizeFloat(b.fees[c])+" "+c))
			}
			if len(parts) > 0 {
				target.Fee = strings.Join(parts, " + ")
				target.FeeCcy = ""
			}
		}
		if isClose && len(b.lots) == 0 && b.last >= 0 {
			b.fees = map[string]float64{}
			b.last = -1
			b.cycle = 0
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].FillTS > out[j].FillTS })
	return out
}

// aggregateBinanceSmallClosingRecords merges small fills only within the same
// position cycle and selected display period, keeping larger earlier closes separate.
func aggregateBinanceSmallClosingRecords(rows []analysisTrade) []analysisTrade {
	groups := map[int][]int{}
	for i, row := range rows {
		if row.closingCycle != 0 {
			groups[row.closingCycle] = append(groups[row.closingCycle], i)
		}
	}
	removed := make([]bool, len(rows))
	for _, indices := range groups {
		if len(indices) < 2 {
			continue
		}
		// Rows are newest first. The newest close owns the cycle's accumulated fees.
		target := indices[0]
		members := []int{target}
		for _, i := range indices[1:] {
			pnl, ok := parseAnyFloat(rows[i].FillPnl)
			if ok && math.Abs(pnl) < 1 {
				members = append(members, i)
			}
		}
		if len(members) < 2 {
			continue
		}
		var qty, entryValue, exitValue, pnlTotal, totalMargin, totalPositionAmount float64
		marginComplete, amountComplete := true, true
		entryComplete, exitComplete, valid := true, true, true
		for _, i := range members {
			size, sizeOK := parsePositiveFloat(rows[i].FillSz)
			pnl, pnlOK := parseAnyFloat(rows[i].FillPnl)
			if !sizeOK || !pnlOK {
				valid = false
				break
			}
			qty += size
			pnlTotal += pnl
			if v, ok := parsePositiveFloat(rows[i].Margin); ok {
				totalMargin += v
			} else {
				marginComplete = false
			}
			if v, ok := parsePositiveFloat(rows[i].PositionAmount); ok {
				totalPositionAmount += v
			} else {
				amountComplete = false
			}
			if price, ok := parsePositiveFloat(rows[i].EntryPx); ok {
				entryValue += size * price
			} else {
				entryComplete = false
			}
			if price, ok := parsePositiveFloat(rows[i].FillPx); ok {
				exitValue += size * price
			} else {
				exitComplete = false
			}
		}
		if !valid {
			continue
		}
		row := &rows[target]
		row.FillSz = trading.NormalizeFloat(qty)
		row.Margin, row.PositionAmount = "", ""
		if marginComplete {
			row.Margin = trading.NormalizeFloat(totalMargin)
		}
		if amountComplete {
			row.PositionAmount = trading.NormalizeFloat(totalPositionAmount)
		}
		row.FillPnl = trading.NormalizeFloat(pnlTotal)
		row.EntryPx = ""
		if entryComplete {
			row.EntryPx = trading.NormalizeFloat(entryValue / qty)
		}
		row.FillPx = ""
		if exitComplete {
			row.FillPx = trading.NormalizeFloat(exitValue / qty)
		}
		for _, i := range members[1:] {
			removed[i] = true
		}
	}
	out := make([]analysisTrade, 0, len(rows))
	for i, row := range rows {
		if !removed[i] {
			out = append(out, row)
		}
	}
	return out
}

func (s *Server) handleAnalysisFills(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	metricWriter := &analysisMetricResponseWriter{ResponseWriter: w}
	var cacheStatus analysisCacheStatus
	defer func() { s.logAnalysisMetric(r, "fills", startedAt, metricWriter.bytes, cacheStatus) }()
	if r.Method != http.MethodGet {
		writeError(metricWriter, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	resp, err := s.loadAnalysisSnapshot(r.Context(), r)
	if err != nil {
		writeError(metricWriter, http.StatusBadGateway, "analysis_failed", err.Error())
		return
	}
	cacheStatus = resp.Cache
	rows := filterAnalysisFills(resp.Trades, r)
	_, pageSize := analysisPageQuery(r)
	if pageSize > 1000 {
		pageSize = 1000
	}
	if pageSize < 1 {
		pageSize = defaultAnalysisPageSize
	}
	if len(rows) > pageSize {
		rows = rows[:pageSize]
	}
	writeJSON(metricWriter, http.StatusOK, analysisFillsResponse{
		OK:           resp.OK,
		APIID:        resp.APIID,
		BinanceAPIID: resp.BinanceAPIID,
		GateAPIID:    resp.GateAPIID,
		Env:          resp.Env,
		PriceDays:    resp.PriceDays,
		PNLDays:      resp.PNLDays,
		PNLMinutes:   resp.PNLMinutes,
		RefreshedAt:  resp.RefreshedAt,
		Cache:        resp.Cache,
		Source:       resp.Source,
		Total:        len(filterAnalysisFills(resp.Trades, r)),
		Trades:       rows,
	})
}

type analysisMetricResponseWriter struct {
	http.ResponseWriter
	bytes int
}

func (w *analysisMetricResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

func (s *Server) logAnalysisMetric(r *http.Request, endpoint string, startedAt time.Time, bytes int, cache analysisCacheStatus) {
	if s.Logger == nil {
		return
	}
	s.Logger.Info("analysis endpoint completed",
		"endpoint", endpoint,
		"duration_ms", time.Since(startedAt).Milliseconds(),
		"response_bytes", bytes,
		"cache_hit", cache.Hit,
		"cache_stale", cache.Stale,
		"refresh_requested", strings.EqualFold(r.URL.Query().Get("refresh"), "true"),
	)
}

type analysisProjectionRequest struct {
	cfg                   config.Config
	priceDays             int
	pnlMinutes            int
	requestedAPIID        string
	requestedBinanceAPIID string
	requestedGateAPIID    string
	cacheKey              string
	refresh               bool
}

func (s *Server) analysisProjectionRequest(r *http.Request) (analysisProjectionRequest, error) {
	if s.Orders == nil || s.ConfigStore == nil {
		return analysisProjectionRequest{}, errors.New("order database is not configured")
	}
	cfg, err := configForRequestedTradeEnv(s.ConfigStore.Get(), r.URL.Query().Get("env"))
	if err != nil {
		return analysisProjectionRequest{}, err
	}
	priceDays := positiveIntQuery(r, "price_days", defaultPriceDays)
	pnlDays := positiveIntQuery(r, "pnl_days", defaultPNLDays)
	pnlMinutes := analysisPNLMinutesFromQuery(r, pnlDays)
	requestedAPIID := strings.TrimSpace(r.URL.Query().Get("api_id"))
	requestedBinanceAPIID := strings.TrimSpace(r.URL.Query().Get("binance_api_id"))
	requestedGateAPIID := strings.TrimSpace(r.URL.Query().Get("gate_api_id"))
	cacheKey, err := s.analysisCacheKeyForRequest(cfg, requestedAPIID, requestedBinanceAPIID, requestedGateAPIID, priceDays, pnlMinutes)
	if err != nil {
		return analysisProjectionRequest{}, err
	}
	return analysisProjectionRequest{
		cfg:                   cfg,
		priceDays:             priceDays,
		pnlMinutes:            pnlMinutes,
		requestedAPIID:        requestedAPIID,
		requestedBinanceAPIID: requestedBinanceAPIID,
		requestedGateAPIID:    requestedGateAPIID,
		cacheKey:              cacheKey,
		refresh:               strings.EqualFold(r.URL.Query().Get("refresh"), "true"),
	}, nil
}

func analysisSummaryProjectionKey(cacheKey string) string { return cacheKey + "|summary" }

func analysisTradeProjectionKey(cacheKey string) string { return cacheKey + "|trade-projection" }

func (s *Server) loadAnalysisSummarySnapshot(ctx context.Context, r *http.Request) (analysisResponse, error) {
	request, err := s.analysisProjectionRequest(r)
	if err != nil {
		return analysisResponse{}, err
	}
	if cached, ok, cacheErr := s.Orders.CachedPayload(analysisSummaryProjectionKey(request.cacheKey)); cacheErr != nil {
		return analysisResponse{}, cacheErr
	} else if ok {
		var projection analysisSummaryResponse
		if json.Unmarshal([]byte(cached.PayloadJSON), &projection) == nil && projection.OK {
			fresh := s.now().Sub(cached.RefreshedAt) < analysisCacheTTL
			if fresh && !request.refresh {
				return analysisResponseFromSummaryProjection(projection, request.cacheKey, cached.RefreshedAt, false), nil
			}
			stale := analysisResponseFromSummaryProjection(projection, request.cacheKey, cached.RefreshedAt, true)
			refreshKey := fmt.Sprintf("%p|%s", s.Orders, request.cacheKey)
			s.startAnalysisRefresh(refreshKey, request.cacheKey, request.cfg, request.requestedAPIID, request.requestedBinanceAPIID, request.requestedGateAPIID, request.priceDays, request.pnlMinutes)
			return stale, nil
		}
	}
	resp, err := s.loadAnalysisSnapshot(ctx, r)
	if err == nil {
		s.cacheAnalysisProjections(request.cacheKey, resp, analysisProjectionRefreshedAt(resp))
	}
	return resp, err
}

func (s *Server) loadAnalysisTradeSnapshot(ctx context.Context, r *http.Request) (analysisResponse, error) {
	request, err := s.analysisProjectionRequest(r)
	if err != nil {
		return analysisResponse{}, err
	}
	// Binance history can span thousands of positions. Keep the local-first
	// snapshot on the shared trade-projection cache so each pagination request
	// does not recompute the full history and exceed the reverse-proxy timeout.
	if cached, ok, cacheErr := s.Orders.CachedPayload(analysisTradeProjectionKey(request.cacheKey)); cacheErr != nil {
		return analysisResponse{}, cacheErr
	} else if ok {
		var projection analysisTradeProjectionCache
		if json.Unmarshal([]byte(cached.PayloadJSON), &projection) == nil && projection.OK {
			fresh := s.now().Sub(cached.RefreshedAt) < analysisCacheTTL
			if fresh && !request.refresh {
				return analysisResponseFromTradeProjection(projection, request.cacheKey, cached.RefreshedAt, false), nil
			}
			stale := analysisResponseFromTradeProjection(projection, request.cacheKey, cached.RefreshedAt, true)
			refreshKey := fmt.Sprintf("%p|%s", s.Orders, request.cacheKey)
			s.startAnalysisRefresh(refreshKey, request.cacheKey, request.cfg, request.requestedAPIID, request.requestedBinanceAPIID, request.requestedGateAPIID, request.priceDays, request.pnlMinutes)
			return stale, nil
		}
	}
	resp, err := s.loadAnalysisSnapshot(ctx, r)
	if err == nil {
		s.cacheAnalysisProjections(request.cacheKey, resp, analysisProjectionRefreshedAt(resp))
	}
	return resp, err
}

func analysisResponseFromSummaryProjection(projection analysisSummaryResponse, cacheKey string, cachedAt time.Time, stale bool) analysisResponse {
	resp := analysisResponse{
		OK:                projection.OK,
		APIID:             projection.APIID,
		BinanceAPIID:      projection.BinanceAPIID,
		GateAPIID:         projection.GateAPIID,
		Env:               projection.Env,
		PriceDays:         projection.PriceDays,
		PNLDays:           projection.PNLDays,
		PNLMinutes:        projection.PNLMinutes,
		PriceInstID:       projection.PriceInstID,
		PriceBar:          projection.PriceBar,
		RefreshedAt:       projection.RefreshedAt,
		Source:            projection.Source,
		Balance:           projection.Balance,
		PricePoints:       projection.PricePoints,
		BalancePoints:     projection.BalancePoints,
		Summary:           projection.Summary,
		ExchangeSummaries: projection.ExchangeSummaries,
		Symbols:           projection.Symbols,
	}
	resp.Cache = analysisCacheStatus{Hit: true, Stale: stale, CachedAt: cachedAt, CacheKey: cacheKey}
	if stale {
		resp.Source = analysisSourceStatus{Balance: "cache", Price: "cache", Fills: "cache", Funding: "cache", Gate: "cache"}
	}
	return resp
}

func analysisResponseFromTradeProjection(projection analysisTradeProjectionCache, cacheKey string, cachedAt time.Time, stale bool) analysisResponse {
	resp := analysisResponse{
		OK:                 projection.OK,
		APIID:              projection.APIID,
		BinanceAPIID:       projection.BinanceAPIID,
		GateAPIID:          projection.GateAPIID,
		Env:                projection.Env,
		PriceDays:          projection.PriceDays,
		PNLDays:            projection.PNLDays,
		PNLMinutes:         projection.PNLMinutes,
		RefreshedAt:        projection.RefreshedAt,
		Source:             projection.Source,
		RawTrades:          projection.RawTrades,
		PositionTrades:     projection.PositionTrades,
		OpenPositionTrades: projection.OpenPositionTrades,
	}
	resp.Cache = analysisCacheStatus{Hit: true, Stale: stale, CachedAt: cachedAt, CacheKey: cacheKey}
	if stale {
		resp.Source = analysisSourceStatus{Balance: "cache", Price: "cache", Fills: "cache", Funding: "cache", Gate: "cache"}
	}
	return resp
}

func analysisProjectionRefreshedAt(resp analysisResponse) time.Time {
	if !resp.Cache.CachedAt.IsZero() {
		return resp.Cache.CachedAt
	}
	return resp.RefreshedAt
}

func (s *Server) cacheAnalysisProjections(cacheKey string, resp analysisResponse, refreshedAt time.Time) {
	if !analysisResponseCacheable(resp) || s.Orders == nil {
		return
	}
	if refreshedAt.IsZero() {
		refreshedAt = resp.RefreshedAt
	}
	if err := s.Orders.CachePayload(analysisSummaryProjectionKey(cacheKey), analysisSummaryResponseFrom(resp), refreshedAt); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to write analysis summary projection", "error", err)
	}
	if err := s.Orders.CachePayload(analysisTradeProjectionKey(cacheKey), analysisTradeProjectionCache{
		OK:                 resp.OK,
		APIID:              resp.APIID,
		BinanceAPIID:       resp.BinanceAPIID,
		GateAPIID:          resp.GateAPIID,
		Env:                resp.Env,
		PriceDays:          resp.PriceDays,
		PNLDays:            resp.PNLDays,
		PNLMinutes:         resp.PNLMinutes,
		RefreshedAt:        resp.RefreshedAt,
		Cache:              resp.Cache,
		Source:             resp.Source,
		RawTrades:          resp.RawTrades,
		PositionTrades:     resp.PositionTrades,
		OpenPositionTrades: resp.OpenPositionTrades,
	}, refreshedAt); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to write analysis trade projection", "error", err)
	}
}

func analysisSummaryResponseFrom(resp analysisResponse) analysisSummaryResponse {
	return analysisSummaryResponse{
		OK:                resp.OK,
		APIID:             resp.APIID,
		BinanceAPIID:      resp.BinanceAPIID,
		GateAPIID:         resp.GateAPIID,
		Env:               resp.Env,
		PriceDays:         resp.PriceDays,
		PNLDays:           resp.PNLDays,
		PNLMinutes:        resp.PNLMinutes,
		PriceInstID:       resp.PriceInstID,
		PriceBar:          resp.PriceBar,
		RefreshedAt:       resp.RefreshedAt,
		Cache:             resp.Cache,
		Source:            resp.Source,
		Balance:           resp.Balance,
		PricePoints:       resp.PricePoints,
		BalancePoints:     resp.BalancePoints,
		Summary:           resp.Summary,
		ExchangeSummaries: resp.ExchangeSummaries,
		Symbols:           resp.Symbols,
	}
}

func (s *Server) loadAnalysisSnapshot(ctx context.Context, r *http.Request) (analysisResponse, error) {
	request, err := s.analysisProjectionRequest(r)
	if err != nil {
		return analysisResponse{}, err
	}
	cfg, cacheKey := request.cfg, request.cacheKey
	priceDays, pnlMinutes := request.priceDays, request.pnlMinutes
	requestedAPIID, requestedBinanceAPIID, requestedGateAPIID := request.requestedAPIID, request.requestedBinanceAPIID, request.requestedGateAPIID
	now := s.now().UTC()
	if cached, ok, cacheErr := s.Orders.CachedPayload(cacheKey); cacheErr != nil {
		return analysisResponse{}, cacheErr
	} else if ok {
		if resp, valid := analysisResponseFromCachedPayload(cached, cacheKey, false); valid {
			fresh := s.now().Sub(cached.RefreshedAt) < analysisCacheTTL
			if fresh && !request.refresh {
				return resp, nil
			}
			stale, staleValid := analysisResponseFromCachedPayload(cached, cacheKey, true)
			if staleValid {
				refreshKey := fmt.Sprintf("%p|%s", s.Orders, cacheKey)
				s.startAnalysisRefresh(refreshKey, cacheKey, cfg, requestedAPIID, requestedBinanceAPIID, requestedGateAPIID, priceDays, pnlMinutes)
				return stale, nil
			}
		}
	}
	if s.primaryExchangeForConfig(cfg) == trading.ExchangeBinance {
		local, localErr := s.localBinanceAnalysisSnapshot(cfg, requestedBinanceAPIID, priceDays, pnlMinutes, now)
		if localErr != nil {
			return analysisResponse{}, localErr
		}
		s.cacheAnalysisProjections(cacheKey, local, now)
		refreshKey := fmt.Sprintf("%p|%s", s.Orders, cacheKey)
		s.startAnalysisRefresh(refreshKey, cacheKey, cfg, requestedAPIID, requestedBinanceAPIID, requestedGateAPIID, priceDays, pnlMinutes)
		return local, nil
	}
	refreshKey := fmt.Sprintf("%p|%s", s.Orders, cacheKey)
	return globalAnalysisRefreshManager.run(ctx, refreshKey, func() (analysisResponse, error) {
		return s.buildAnalysis(ctx, cfg, requestedAPIID, requestedBinanceAPIID, priceDays, pnlMinutes, false, requestedGateAPIID)
	})
}

func (s *Server) localBinanceAnalysisSnapshot(cfg config.Config, requestedAPIID string, priceDays, pnlMinutes int, now time.Time) (analysisResponse, error) {
	_, apiID, configured := s.analysisBinanceCredentials(cfg, requestedAPIID)
	if !configured {
		return analysisResponse{}, errors.New("Binance API is not configured for local analysis")
	}
	env := analysisEnvName(cfg)
	since := analysisPositionSince(now, pnlMinutes)
	fills, err := s.Orders.ListBinanceFills(apiID, since)
	if err != nil {
		return analysisResponse{}, err
	}
	trades := make([]analysisTrade, 0, len(fills))
	for _, fill := range fills {
		if fill.FillTime > now.UnixMilli() {
			continue
		}
		if trade, ok := analysisTradeFromBinanceFill(fill); ok {
			trades = append(trades, trade)
		}
	}
	balancePoints, _ := s.balanceOverviewPoints(trading.ExchangeBinance, apiID, env, priceDays*24*60, now)
	resp := s.analysisFromExternalData(cfg, "", apiID, "", env, priceDays, pnlMinutes, now,
		analysisSourceStatus{Balance: "cache", Fills: "local", Funding: "cache", Price: "cache"}, balancePoints, trades, nil, nil)
	if incomes, incomeErr := s.Orders.ListBinanceIncome(apiID, env, since, now); incomeErr == nil {
		funding := make([]binance.Income, 0, len(incomes))
		for _, row := range incomes {
			tranID, _ := strconv.ParseInt(row.TranID, 10, 64)
			funding = append(funding, binance.Income{Symbol: row.Symbol, IncomeType: row.IncomeType, Income: row.Income, Asset: row.Asset, Info: row.Info, TranID: tranID, TradeID: row.TradeID, Time: row.Time})
		}
		if len(funding) > 0 {
			pnlSince := analysisPNLSince(now, pnlMinutes)
			allocateBinanceFunding(resp.PositionTrades, funding, apiID, pnlSince)
			resp.Summary, resp.ExchangeSummaries, resp.Symbols = computeStats(cfg, resp.PositionTrades, resp.Trades, pnlSince)
		}
	}
	if balance, ok := analysisBalanceFromLatestPoint(balancePoints); ok {
		resp.Balance = balance
	}
	return resp, nil
}

func (s *Server) startAnalysisRefresh(key, cacheKey string, cfg config.Config, requestedAPIID, requestedBinanceAPIID, requestedGateAPIID string, priceDays, pnlMinutes int) {
	if _, apiID, configured := s.analysisBinanceCredentials(cfg, requestedBinanceAPIID); configured && apiID != "" {
		env := analysisEnvName(cfg)
		syncKey := binanceAnalysisFillSyncKey(s.Orders, apiID, env)
		globalBinanceAnalysisFillSyncManager.start(syncKey, s.now().UTC(), func() error {
			ctx, cancel := context.WithTimeout(context.Background(), analysisRefreshTimeout)
			defer cancel()
			clientCreds, resolvedAPIID, ok := s.analysisBinanceCredentials(cfg, apiID)
			if !ok {
				return errors.New("Binance API is not configured for analysis fill sync")
			}
			now := s.now().UTC()
			syncErr := s.syncBinanceAnalysisFills(ctx, cfg, s.analysisBinanceClient(cfg, clientCreds), resolvedAPIID, env, pnlMinutes, now)
			resp, buildErr := s.localBinanceAnalysisSnapshot(cfg, resolvedAPIID, priceDays, pnlMinutes, s.now().UTC())
			if buildErr == nil {
				s.cacheAnalysisProjections(cacheKey, resp, resp.RefreshedAt)
			}
			if buildErr != nil {
				return errors.Join(syncErr, buildErr)
			}
			return syncErr
		})
		return
	}
	globalAnalysisRefreshManager.start(key, func() (analysisResponse, error) {
		ctx, cancel := context.WithTimeout(context.Background(), analysisRefreshTimeout)
		defer cancel()
		resp, err := s.buildAnalysis(ctx, cfg, requestedAPIID, requestedBinanceAPIID, priceDays, pnlMinutes, true, requestedGateAPIID)
		if err == nil {
			s.cacheAnalysisProjections(cacheKey, resp, resp.RefreshedAt)
		}
		if err != nil && s.Logger != nil {
			s.Logger.Warn("background analysis refresh failed", "error", err)
		}
		return resp, err
	})
}

func binanceAnalysisFillSyncKey(orders *storage.OrderStore, apiID, env string) string {
	return fmt.Sprintf("%p|%s|%s", orders, strings.TrimSpace(apiID), strings.TrimSpace(env))
}

func (s *Server) analysisCacheKeyForRequest(cfg config.Config, requestedAPIID, requestedBinanceAPIID, requestedGateAPIID string, priceDays, pnlMinutes int) (string, error) {
	envName := analysisEnvName(cfg)
	primary := s.primaryExchangeForConfig(cfg)
	if primary == "" {
		if !s.anyExchangeConfigured() {
			return readOnlyAnalysisCacheKey(envName, priceDays, pnlMinutes), nil
		}
		return "", errors.New("no primary trading exchange is selected")
	}
	_, apiID, okxConfigured := s.analysisOKXCredentials(cfg, requestedAPIID)
	_, binanceAPIID, binanceConfigured := s.analysisBinanceCredentials(cfg, requestedBinanceAPIID)
	_, gateAPIID, gateConfigured := s.analysisGateCredentials(cfg, requestedGateAPIID)
	if primary != trading.ExchangeOKX {
		apiID, okxConfigured = "", false
	}
	if primary != trading.ExchangeBinance {
		binanceAPIID, binanceConfigured = "", false
	}
	if primary != trading.ExchangeGate {
		gateAPIID, gateConfigured = "", false
	}
	if !okxConfigured && !binanceConfigured && !gateConfigured {
		return "", fmt.Errorf("primary exchange %s has no credentials configured for %s", primaryExchangeLabel(primary), envName)
	}
	return analysisCacheKey(apiID, binanceAPIID, envName, priceDays, normalizeAnalysisPNLMinutes(pnlMinutes), gateAPIID), nil
}

func analysisResponseFromCachedPayload(cached storage.CachedPayload, cacheKey string, stale bool) (analysisResponse, bool) {
	var resp analysisResponse
	if err := json.Unmarshal([]byte(cached.PayloadJSON), &resp); err != nil || !analysisResponseCacheable(resp) {
		return analysisResponse{}, false
	}
	resp.Cache.Hit = true
	resp.Cache.Stale = stale
	resp.Cache.CachedAt = cached.RefreshedAt
	resp.Cache.CacheKey = cacheKey
	if stale {
		resp.Source = analysisSourceStatus{Balance: "cache", Price: "cache", Fills: "cache", Funding: "cache", Gate: "cache"}
	}
	return resp, true
}

func analysisPageQuery(r *http.Request) (int, int) {
	page := positiveIntQuery(r, "page", 1)
	pageSize := positiveIntQuery(r, "page_size", defaultAnalysisPageSize)
	if pageSize > maxAnalysisPageSize {
		pageSize = maxAnalysisPageSize
	}
	return page, pageSize
}

func normalizeAnalysisExchange(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case trading.ExchangeBinance:
		return trading.ExchangeBinance
	case trading.ExchangeGate:
		return trading.ExchangeGate
	case trading.ExchangeOKX:
		return trading.ExchangeOKX
	default:
		return ""
	}
}

func filterAnalysisPositionTrades(rows []analysisPositionTrade, r *http.Request) []analysisPositionTrade {
	exchange := normalizeAnalysisExchange(r.URL.Query().Get("exchange"))
	apiID := strings.TrimSpace(r.URL.Query().Get("api_id"))
	if exchange == trading.ExchangeBinance {
		apiID = firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("binance_api_id")), apiID)
	} else if exchange == trading.ExchangeGate {
		apiID = firstNonEmpty(strings.TrimSpace(r.URL.Query().Get("gate_api_id")), apiID)
	}
	instID := strings.TrimSpace(r.URL.Query().Get("inst_id"))
	result := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("result")))
	filtered := make([]analysisPositionTrade, 0, len(rows))
	for _, row := range rows {
		if exchange != "" && normalizeAnalysisExchange(row.Exchange) != exchange {
			continue
		}
		if apiID != "" && row.APIID != "" && row.APIID != apiID {
			continue
		}
		if instID != "" && !strings.EqualFold(row.InstID, instID) {
			continue
		}
		pnl, err := strconv.ParseFloat(strings.TrimSpace(row.NetPnL), 64)
		if result == "win" && (err != nil || pnl <= 0) || result == "loss" && (err != nil || pnl >= 0) || result == "flat" && (err != nil || pnl != 0) {
			continue
		}
		filtered = append(filtered, row)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].ExitTS > filtered[j].ExitTS })
	return filtered
}

func filterAnalysisFills(rows []analysisTrade, r *http.Request) []analysisTrade {
	exchange := normalizeAnalysisExchange(r.URL.Query().Get("exchange"))
	apiID := strings.TrimSpace(r.URL.Query().Get("api_id"))
	instID := strings.TrimSpace(r.URL.Query().Get("inst_id"))
	filtered := make([]analysisTrade, 0, len(rows))
	for _, row := range rows {
		if exchange != "" && normalizeAnalysisExchange(row.Exchange) != exchange {
			continue
		}
		if apiID != "" && row.APIID != "" && row.APIID != apiID {
			continue
		}
		if instID != "" && !strings.EqualFold(row.InstID, instID) {
			continue
		}
		filtered = append(filtered, row)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].FillTS > filtered[j].FillTS })
	return filtered
}

func (s *Server) buildAnalysis(ctx context.Context, cfg config.Config, requestedAPIID, requestedBinanceAPIID string, priceDays, pnlMinutes int, refresh bool, requestedGateAPIIDs ...string) (analysisResponse, error) {
	pnlMinutes = normalizeAnalysisPNLMinutes(pnlMinutes)
	requestedGateAPIID := ""
	if len(requestedGateAPIIDs) > 0 {
		requestedGateAPIID = strings.TrimSpace(requestedGateAPIIDs[0])
	}
	now := s.now()
	envName := analysisEnvName(cfg)
	primary := s.primaryExchangeForConfig(cfg)
	if primary == "" {
		if !s.anyExchangeConfigured() {
			return emptyReadOnlyAnalysisResponse(envName, priceDays, pnlMinutes, now), nil
		}
		return analysisResponse{}, errors.New("no primary trading exchange is selected")
	}
	okxCreds, apiID, okxConfigured := s.analysisOKXCredentials(cfg, requestedAPIID)
	binanceCreds, binanceAPIID, binanceConfigured := s.analysisBinanceCredentials(cfg, requestedBinanceAPIID)
	gateCreds, gateAPIID, gateConfigured := s.analysisGateCredentials(cfg, requestedGateAPIID)
	if primary != trading.ExchangeOKX {
		okxCreds, apiID, okxConfigured = okx.Credentials{}, "", false
	}
	if primary != trading.ExchangeBinance {
		binanceCreds, binanceAPIID, binanceConfigured = binance.Credentials{}, "", false
	}
	if primary != trading.ExchangeGate {
		gateCreds, gateAPIID, gateConfigured = gate.Credentials{}, "", false
	}
	if !okxConfigured && !binanceConfigured && !gateConfigured {
		return analysisResponse{}, fmt.Errorf("primary exchange %s has no credentials configured for %s", primaryExchangeLabel(primary), envName)
	}
	cacheKey := analysisCacheKey(apiID, binanceAPIID, envName, priceDays, pnlMinutes, gateAPIID)
	if !refresh {
		if cached, ok, err := s.Orders.CachedPayload(cacheKey); err != nil {
			return analysisResponse{}, err
		} else if ok && now.Sub(cached.RefreshedAt) < analysisCacheTTL {
			var resp analysisResponse
			if err := json.Unmarshal([]byte(cached.PayloadJSON), &resp); err != nil {
				return analysisResponse{}, err
			}
			if analysisResponseCacheable(resp) {
				resp.Cache.Hit = true
				resp.Cache.Stale = false
				resp.Cache.CachedAt = cached.RefreshedAt
				resp.Cache.CacheKey = cacheKey
				return resp, nil
			}
		}
	}
	var balance analysisBalance
	balanceReady := false
	source := analysisSourceStatus{}
	setBalance := func(value analysisBalance, sourceName string) {
		if balanceReady {
			return
		}
		balance = value
		balanceReady = true
		source.Balance = sourceName
	}
	fillSources := []string{}
	if okxConfigured {
		fillSources = append(fillSources, "okx")
	}
	if binanceConfigured {
		fillSources = append(fillSources, "binance")
	}
	if gateConfigured {
		fillSources = append(fillSources, "gate")
	}
	source.Fills = strings.Join(fillSources, "+")

	var okxClient okx.Client
	analysisCfg := cfg
	okxAnalysisPrecisions := map[string]symbolDisplayPrecision{}
	binanceAnalysisPrecisions := map[string]symbolDisplayPrecision{}
	gateAnalysisContracts := map[string]analysisGateContractMeta{}
	if okxConfigured {
		okxClient = s.analysisOKXClient(cfg, okxCreds)
		balanceValue, balanceErr := s.fetchAnalysisBalance(ctx, okxClient, apiID, envName, now)
		if balanceErr != nil {
			source.Balance = "okx_error"
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch OKX analysis balance", "api_id", apiID, "env", envName, "error", balanceErr)
			}
			if !binanceConfigured && !gateConfigured {
				if stale, ok := s.staleAnalysisFromCache(cacheKey); ok {
					return stale, nil
				}
				return analysisResponse{}, balanceErr
			}
		} else {
			setBalance(balanceValue, "okx")
			source.Balance = "okx"
			if snapshotErr := s.capturePositionSnapshot(ctx, cfg, trading.ExchangeOKX, apiID, envName, now); snapshotErr != nil && s.Logger != nil {
				s.Logger.Warn("failed to capture OKX analysis position snapshot", "api_id", apiID, "env", envName, "error", snapshotErr)
			}
		}
		if _, fundingErr := s.fetchOKXAnalysisFunding(ctx, okxClient, pnlMinutes, now); fundingErr != nil {
			source.Funding = "okx_error"
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch OKX analysis funding fees", "api_id", apiID, "env", envName, "error", fundingErr)
			}
		} else {
			source.Funding = "okx"
		}
		if refreshErr := s.refreshAnalysisData(ctx, okxClient, apiID, priceDays, pnlMinutes, now); refreshErr != nil {
			source.Price = "okx_error"
			if s.Logger != nil {
				s.Logger.Warn("failed to refresh OKX analysis data", "api_id", apiID, "env", envName, "error", refreshErr)
			}
		} else {
			source.Price = "okx"
		}
		if instruments, _, instrumentErr := okxClient.SwapInstruments(ctx); instrumentErr != nil {
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch OKX instruments for analysis contract values", "api_id", apiID, "env", envName, "error", instrumentErr)
			}
		} else {
			analysisCfg = analysisConfigWithOKXCtVals(cfg, instruments)
			okxAnalysisPrecisions = analysisDisplayPrecisionsFromOKXInstruments(instruments)
		}
	}

	binanceTrades := []analysisTrade{}
	var binanceFunding []binance.Income
	binanceDataReady := false
	if binanceConfigured {
		binanceClient := s.analysisBinanceClient(cfg, binanceCreds)
		binanceAnalysisPrecisions = s.binanceDisplayPrecisions(ctx, binanceClient)
		var binanceErr error
		binanceTrades, binanceErr = s.fetchBinanceAnalysisTrades(ctx, binanceClient, binanceAPIID, cfg, pnlMinutes, now)
		binanceDataReady = binanceErr == nil
		if binanceErr != nil {
			source.Fills = strings.ReplaceAll(source.Fills, "binance", "binance_error")
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch Binance analysis trades", "api_id", binanceAPIID, "env", envName, "error", binanceErr)
			}
		}
		if funding, fundingErr := s.fetchBinanceAnalysisFunding(ctx, binanceClient, pnlMinutes, now); fundingErr != nil {
			if source.Funding == "" {
				source.Funding = "binance_error"
			} else {
				source.Funding += "+binance_error"
			}
		} else {
			binanceFunding = funding
			if source.Funding == "" {
				source.Funding = "binance"
			} else {
				source.Funding += "+binance"
			}
		}
		if !balanceReady {
			if balanceValue, balanceErr := s.fetchBinanceAnalysisBalance(ctx, binanceClient, binanceAPIID, envName, now); balanceErr == nil {
				setBalance(balanceValue, "binance")
				if snapshotErr := s.capturePositionSnapshot(ctx, cfg, trading.ExchangeBinance, binanceAPIID, envName, now); snapshotErr != nil && s.Logger != nil {
					s.Logger.Warn("failed to capture Binance analysis position snapshot", "api_id", binanceAPIID, "env", envName, "error", snapshotErr)
				}
			} else if s.Logger != nil {
				s.Logger.Warn("failed to fetch Binance analysis balance", "api_id", binanceAPIID, "env", envName, "error", balanceErr)
			}
		}
	}

	gateTrades := []analysisTrade{}
	gatePositions := []analysisPositionTrade{}
	gateDataReady := false
	if gateConfigured {
		gateClient := s.analysisGateClient(cfg, gateCreds)
		if contracts, contractsErr := gateClient.Contracts(ctx); contractsErr != nil {
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch Gate contracts for analysis display data", "api_id", gateAPIID, "env", envName, "error", contractsErr)
			}
		} else {
			gateAnalysisContracts = analysisGateContractMetaFromContracts(contracts)
		}
		if account, accountErr := gateClient.Account(ctx); accountErr == nil {
			balanceValue := analysisBalanceFromGate(account, now)
			if !balanceReady {
				setBalance(balanceValue, "gate")
			}
			if snapshotErr := s.recordGateUSDTBalanceSnapshot(gateAPIID, envName, balanceValue, now); snapshotErr != nil && s.Logger != nil {
				s.Logger.Warn("failed to write Gate analysis balance snapshot", "api_id", gateAPIID, "env", envName, "error", snapshotErr)
			}
			if snapshotErr := s.capturePositionSnapshot(ctx, cfg, trading.ExchangeGate, gateAPIID, envName, now); snapshotErr != nil && s.Logger != nil {
				s.Logger.Warn("failed to capture Gate analysis position snapshot", "api_id", gateAPIID, "env", envName, "error", snapshotErr)
			}
			if source.Balance == "" {
				source.Balance = "gate"
			}
		} else {
			source.Balance = "gate_error"
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch Gate analysis balance", "api_id", gateAPIID, "env", envName, "error", accountErr)
			}
		}
		var gateErr error
		gateTrades, gatePositions, gateErr = s.fetchGateAnalysisData(ctx, cfg, gateClient, gateAPIID, pnlMinutes, now)
		gateDataReady = gateErr == nil || len(gateTrades) > 0 || len(gatePositions) > 0
		source.Gate = "gate"
		if gateErr != nil {
			source.Gate = "gate_error"
			if s.Logger != nil {
				s.Logger.Warn("failed to fetch Gate analysis data", "api_id", gateAPIID, "env", envName, "error", gateErr)
			}
		}
		gateFundingSource := "gate"
		if gateErr != nil {
			gateFundingSource = "gate_error"
		}
		if source.Funding == "" {
			source.Funding = gateFundingSource
		} else {
			source.Funding += "+" + gateFundingSource
		}
	}

	var resp analysisResponse
	var buildErr error
	if okxConfigured {
		resp, buildErr = s.analysisFromStore(analysisCfg, apiID, binanceAPIID, gateAPIID, envName, priceDays, pnlMinutes, now, source, binanceTrades, gateTrades, gatePositions)
	}
	if !okxConfigured || buildErr != nil {
		if !binanceDataReady && !gateDataReady {
			if stale, ok := s.staleAnalysisFromCache(cacheKey); ok {
				return stale, nil
			}
			if buildErr != nil {
				return analysisResponse{}, buildErr
			}
		}
		balancePoints := []analysisBalancePoint{}
		if balanceReady {
			primaryExchange := trading.ExchangeOKX
			primaryAPIID := apiID
			if !okxConfigured || strings.TrimSpace(apiID) == "" {
				if binanceDataReady {
					primaryExchange, primaryAPIID = trading.ExchangeBinance, binanceAPIID
				} else {
					primaryExchange, primaryAPIID = trading.ExchangeGate, gateAPIID
				}
			}
			balancePoints, _ = s.balanceOverviewPoints(primaryExchange, primaryAPIID, envName, priceDays*24*60, now)
		}
		resp = s.analysisFromExternalData(analysisCfg, apiID, binanceAPIID, gateAPIID, envName, priceDays, pnlMinutes, now, source, balancePoints, binanceTrades, gateTrades, gatePositions)
	}
	if !resp.OK {
		if stale, ok := s.staleAnalysisFromCache(cacheKey); ok {
			return stale, nil
		}
		if buildErr != nil {
			return analysisResponse{}, buildErr
		}
		return analysisResponse{}, errors.New("no exchange analysis data is available")
	}
	if len(binanceFunding) > 0 {
		pnlSince := analysisPNLSince(now, pnlMinutes)
		allocateBinanceFunding(resp.PositionTrades, binanceFunding, binanceAPIID, pnlSince)
		resp.Summary, resp.ExchangeSummaries, resp.Symbols = computeStats(analysisCfg, resp.PositionTrades, resp.Trades, pnlSince)
	}
	applyAnalysisPositionDisplayData(&resp, analysisCfg, okxAnalysisPrecisions, binanceAnalysisPrecisions, gateAnalysisContracts)
	resp.Balance = balance
	resp.Cache.CacheKey = cacheKey
	if analysisResponseCacheable(resp) {
		if err := s.Orders.CachePayload(cacheKey, resp, now); err != nil && s.Logger != nil {
			s.Logger.Warn("failed to write analysis cache", "error", err)
		}
	}
	return resp, nil
}

func readOnlyAnalysisCacheKey(envName string, priceDays, pnlMinutes int) string {
	return analysisCacheKey("read-only-no-exchange", "", envName, priceDays, pnlMinutes)
}

func emptyReadOnlyAnalysisResponse(envName string, priceDays, pnlMinutes int, now time.Time) analysisResponse {
	return analysisResponse{
		OK:                 true,
		Env:                envName,
		PriceDays:          priceDays,
		PNLDays:            analysisPNLDaysForMinutes(pnlMinutes),
		PNLMinutes:         pnlMinutes,
		RefreshedAt:        now.UTC(),
		Cache:              analysisCacheStatus{CacheKey: readOnlyAnalysisCacheKey(envName, priceDays, pnlMinutes)},
		Source:             analysisSourceStatus{Fills: "read_only"},
		PricePoints:        []analysisPricePoint{},
		BalancePoints:      []analysisBalancePoint{},
		ExchangeSummaries:  []analysisSymbolStats{},
		Symbols:            []analysisSymbolStats{},
		Trades:             []analysisTrade{},
		PositionTrades:     []analysisPositionTrade{},
		OpenPositionTrades: []analysisPositionTrade{},
	}
}

func (s *Server) staleAnalysisFromCache(cacheKey string) (analysisResponse, bool) {
	cached, ok, err := s.Orders.CachedPayload(cacheKey)
	if err != nil || !ok {
		return analysisResponse{}, false
	}
	var resp analysisResponse
	if err := json.Unmarshal([]byte(cached.PayloadJSON), &resp); err != nil {
		return analysisResponse{}, false
	}
	if !analysisResponseCacheable(resp) {
		return analysisResponse{}, false
	}
	resp.Cache.Hit = true
	resp.Cache.Stale = true
	resp.Cache.CachedAt = cached.RefreshedAt
	resp.Cache.CacheKey = cacheKey
	resp.Source = analysisSourceStatus{Balance: "cache", Price: "cache", Fills: "cache", Funding: "cache", Gate: "cache"}
	return resp, true
}

func analysisResponseCacheable(resp analysisResponse) bool {
	return resp.OK && !analysisSourceHasError(resp.Source)
}

func analysisSourceHasError(source analysisSourceStatus) bool {
	for _, value := range []string{source.Balance, source.Price, source.Fills, source.Funding, source.Gate} {
		for _, part := range strings.Split(strings.ToLower(value), "+") {
			if strings.HasSuffix(strings.TrimSpace(part), "_error") {
				return true
			}
		}
	}
	return false
}

func (s *Server) analysisOKXCredentials(cfg config.Config, requestedAPIID string) (okx.Credentials, string, bool) {
	store := s.okxCredentialStore(cfg.Trading.Env)
	if store == nil {
		return okx.Credentials{}, "", false
	}
	status := store.Status()
	if !status.Configured {
		return okx.Credentials{}, strings.TrimSpace(status.ActiveID), false
	}
	creds, apiID, err := store.OKXCredentials(requestedAPIID)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("failed to resolve OKX analysis credentials", "error", err)
		}
		return okx.Credentials{}, strings.TrimSpace(status.ActiveID), false
	}
	return creds, apiID, true
}

func (s *Server) analysisBinanceCredentials(cfg config.Config, requestedAPIID string) (binance.Credentials, string, bool) {
	store := s.binanceCredentialStore(cfg.Trading.Env)
	if store == nil {
		return binance.Credentials{}, "", false
	}
	status := store.Status()
	if !status.Configured {
		return binance.Credentials{}, strings.TrimSpace(status.ActiveID), false
	}
	creds, apiID, err := store.BinanceCredentials(requestedAPIID)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("failed to resolve Binance analysis credentials", "error", err)
		}
		return binance.Credentials{}, strings.TrimSpace(status.ActiveID), false
	}
	return creds, apiID, true
}

func (s *Server) analysisOKXClient(cfg config.Config, creds okx.Credentials) okx.Client {
	return okx.Client{
		BaseURL:     cfg.OKXBaseURL(),
		Credentials: creds,
		Demo:        cfg.DemoTradingHeaderEnabled(),
		HTTPClient:  s.okxHTTPClient(),
	}
}

func (s *Server) analysisBinanceClient(cfg config.Config, creds binance.Credentials) binance.Client {
	return binance.Client{
		BaseURL:     cfg.BinanceBaseURL(),
		Credentials: creds,
		HTTPClient:  s.binanceHTTPClient(),
	}
}

func analysisEnvName(cfg config.Config) string {
	envName := strings.ToLower(strings.TrimSpace(cfg.Trading.Env))
	if envName == "" {
		return config.EnvDemo
	}
	return envName
}

func analysisPNLMinutesFromQuery(r *http.Request, pnlDays int) int {
	raw := strings.TrimSpace(r.URL.Query().Get("pnl_minutes"))
	if raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err == nil && parsed > 0 {
			return normalizeAnalysisPNLMinutes(parsed)
		}
	}
	return normalizeAnalysisPNLMinutes(pnlDays * 24 * 60)
}

func normalizeAnalysisPNLMinutes(minutes int) int {
	if minutes <= 0 {
		return defaultPNLMinutes
	}
	if minutes > maxAnalysisPNLMinutes {
		return maxAnalysisPNLMinutes
	}
	return minutes
}

func analysisPNLDaysForMinutes(minutes int) int {
	minutes = normalizeAnalysisPNLMinutes(minutes)
	days := (minutes + 24*60 - 1) / (24 * 60)
	if days < 1 {
		return 1
	}
	if days > maxAnalysisPNLDays {
		return maxAnalysisPNLDays
	}
	return days
}

func analysisPNLSince(now time.Time, pnlMinutes int) time.Time {
	return now.UTC().Add(-time.Duration(normalizeAnalysisPNLMinutes(pnlMinutes)) * time.Minute)
}

func analysisPositionLookbackMinutes(pnlMinutes int) int {
	pnlMinutes = normalizeAnalysisPNLMinutes(pnlMinutes)
	if pnlMinutes < minPositionLookbackMinutes {
		return minPositionLookbackMinutes
	}
	return pnlMinutes
}

func analysisPositionSince(now time.Time, pnlMinutes int) time.Time {
	return now.UTC().Add(-time.Duration(analysisPositionLookbackMinutes(pnlMinutes)) * time.Minute)
}

func analysisCacheKey(apiID, binanceAPIID, envName string, priceDays, pnlMinutes int, gateAPIIDs ...string) string {
	gateAPIID := ""
	if len(gateAPIIDs) > 0 {
		gateAPIID = strings.TrimSpace(gateAPIIDs[0])
	}
	return "analysis|v7|" + apiID + "|binance:" + binanceAPIID + "|gate:" + gateAPIID + "|" + envName + "|" + strconv.Itoa(priceDays) + "|pnlm:" + strconv.Itoa(normalizeAnalysisPNLMinutes(pnlMinutes))
}

func (s *Server) refreshAnalysisData(ctx context.Context, client okx.Client, apiID string, priceDays, pnlMinutes int, now time.Time) error {
	priceLimit := priceDays * 24
	if priceLimit <= 0 {
		priceLimit = defaultPriceDays * 24
	}
	candles, _, err := client.MarketCandles(ctx, analysisPriceInstID, analysisPriceBar, priceLimit)
	if err != nil {
		return err
	}
	storageCandles := make([]storage.MarketCandle, 0, len(candles))
	for _, candle := range candles {
		ts, err := strconv.ParseInt(strings.TrimSpace(candle.TS), 10, 64)
		if err != nil {
			continue
		}
		storageCandles = append(storageCandles, storage.MarketCandle{
			InstID:  analysisPriceInstID,
			Bar:     analysisPriceBar,
			TS:      ts,
			Open:    candle.Open,
			High:    candle.High,
			Low:     candle.Low,
			Close:   candle.Close,
			Volume:  candle.Volume,
			Confirm: candle.Confirm,
		})
	}
	if err := s.Orders.UpsertMarketCandles(storageCandles, now); err != nil {
		return err
	}
	return s.refreshFillsSince(ctx, client, apiID, analysisPositionSince(now, pnlMinutes), now)
}

func (s *Server) fetchAnalysisBalance(ctx context.Context, client okx.Client, apiID, envName string, now time.Time) (analysisBalance, error) {
	balance, _, err := client.AccountBalanceSnapshot(ctx)
	if err != nil {
		return analysisBalance{}, err
	}
	out := analysisBalanceFromOKX(balance)
	if err := s.recordUSDTBalanceSnapshot(apiID, envName, balance, now); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to write USDT balance snapshot", "api_id", apiID, "env", envName, "error", err)
	}
	return out, nil
}

func (s *Server) fetchOKXAnalysisFunding(ctx context.Context, client okx.Client, pnlMinutes int, now time.Time) ([]okx.AccountBill, error) {
	since := analysisPNLSince(now, pnlMinutes)
	bills, _, err := client.AccountBillsArchive(ctx, "SWAP", since, now.UTC(), "", 100)
	if err != nil {
		return nil, err
	}
	out := make([]okx.AccountBill, 0, len(bills))
	for _, bill := range bills {
		if isOKXFundingBill(bill) {
			out = append(out, bill)
		}
	}
	return out, nil
}

func isOKXFundingBill(bill okx.AccountBill) bool {
	subType := strings.TrimSpace(bill.SubType)
	if subType == "173" {
		return true
	}
	text := strings.ToLower(strings.Join([]string{bill.Type, bill.SubType, bill.RawJSON}, " "))
	return strings.Contains(text, "funding")
}

func (s *Server) fetchBinanceAnalysisBalance(ctx context.Context, client binance.Client, apiID, envName string, now time.Time) (analysisBalance, error) {
	account, err := client.AccountInformation(ctx)
	if err != nil {
		return analysisBalance{}, err
	}
	out := analysisBalanceFromBinanceAccount(account)
	if analysisBalanceHasNegativeEquityWithPositiveAvailable(out) {
		return analysisBalance{}, errors.New("Binance returned negative equity with positive available balance")
	}
	if err := s.recordBinanceUSDTBalanceSnapshot(apiID, envName, out, now); err != nil && s.Logger != nil {
		s.Logger.Warn("failed to write USDT balance snapshot", "exchange", trading.ExchangeBinance, "api_id", apiID, "env", envName, "error", err)
	}
	return out, nil
}

func (s *Server) fetchBinanceAnalysisFunding(ctx context.Context, client binance.Client, pnlMinutes int, now time.Time) ([]binance.Income, error) {
	since := analysisPNLSince(now, pnlMinutes)
	incomes, err := client.IncomeHistory(ctx, "", "FUNDING_FEE", since, now.UTC(), 1000)
	if err != nil {
		return nil, err
	}
	out := make([]binance.Income, 0, len(incomes))
	for _, income := range incomes {
		if strings.EqualFold(strings.TrimSpace(income.IncomeType), "FUNDING_FEE") {
			out = append(out, income)
		}
	}
	return out, nil
}

func fetchBinanceAnalysisIncome(ctx context.Context, client binance.Client, since, until time.Time) ([]binance.Income, error) {
	const maxIncomeQueryWindow = 7 * 24 * time.Hour
	const maxIncomePage = 1000
	all := make([]binance.Income, 0)
	for start := since.UTC(); !start.After(until); {
		end := start.Add(maxIncomeQueryWindow - time.Millisecond)
		if end.After(until) {
			end = until
		}
		rows, err := fetchBinanceAnalysisIncomeWindow(ctx, client, start, end, maxIncomePage, 0)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		start = end.Add(time.Millisecond)
	}
	return deduplicateBinanceIncome(all), nil
}

func deduplicateBinanceIncome(all []binance.Income) []binance.Income {
	seen := make(map[string]struct{}, len(all))
	unique := all[:0]
	for _, row := range all {
		key := binanceIncomeKey(row)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, row)
	}
	sort.SliceStable(unique, func(i, j int) bool {
		if unique[i].Time == unique[j].Time {
			if unique[i].IncomeType == unique[j].IncomeType {
				return unique[i].TranID > unique[j].TranID
			}
			return unique[i].IncomeType < unique[j].IncomeType
		}
		return unique[i].Time > unique[j].Time
	})
	return unique
}

func binanceIncomeKey(row binance.Income) string {
	key := strings.ToUpper(strings.TrimSpace(row.IncomeType)) + "|" + strconv.FormatInt(row.TranID, 10)
	if row.TranID == 0 {
		key += "|" + row.Symbol + "|" + row.TradeID + "|" + strconv.FormatInt(row.Time, 10) + "|" + row.Income
	}
	return key
}

func fetchBinanceAnalysisIncomeWindow(ctx context.Context, client binance.Client, start, end time.Time, limit, depth int) ([]binance.Income, error) {
	rows, err := client.IncomeHistory(ctx, "", "", start, end, limit)
	if err != nil {
		return nil, err
	}
	if len(rows) < limit || depth >= 20 || end.Sub(start) <= time.Millisecond {
		return rows, nil
	}
	mid := start.Add(end.Sub(start) / 2).Truncate(time.Millisecond)
	left, err := fetchBinanceAnalysisIncomeWindow(ctx, client, start, mid, limit, depth+1)
	if err != nil {
		return nil, err
	}
	right, err := fetchBinanceAnalysisIncomeWindow(ctx, client, mid.Add(time.Millisecond), end, limit, depth+1)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

func analysisBalanceFromOKX(balance okx.AccountBalanceData) analysisBalance {
	out := analysisBalance{
		TotalEq:   strings.TrimSpace(balance.TotalEq),
		AdjEq:     strings.TrimSpace(balance.AdjEq),
		AvailEq:   strings.TrimSpace(balance.AvailEq),
		Currency:  "USD",
		UpdatedAt: okxMillisToRFC3339(balance.UTime),
		Details:   make([]analysisBalanceDetail, 0, len(balance.Details)),
	}
	for _, detail := range balance.Details {
		row := analysisBalanceDetail{
			Ccy:       strings.TrimSpace(detail.Ccy),
			Eq:        strings.TrimSpace(detail.Eq),
			EqUsd:     strings.TrimSpace(detail.EqUsd),
			AvailBal:  strings.TrimSpace(detail.AvailBal),
			AvailEq:   strings.TrimSpace(detail.AvailEq),
			CashBal:   strings.TrimSpace(detail.CashBal),
			FrozenBal: strings.TrimSpace(detail.FrozenBal),
			DisEq:     strings.TrimSpace(detail.DisEq),
			UpdatedAt: okxMillisToRFC3339(detail.UTime),
		}
		if row.Ccy == "" {
			continue
		}
		if row.UpdatedAt == "" {
			row.UpdatedAt = out.UpdatedAt
		}
		out.Details = append(out.Details, row)
	}
	sortBalanceDetails(out.Details)
	return out
}

func analysisBalanceFromBinanceAccount(account binance.AccountInformation) analysisBalance {
	currency := "USDT"
	if account.MultiAssetsMargin {
		currency = "USD"
	}
	out := analysisBalance{Currency: currency, EqSource: "binance_account_v3"}
	var asset *binance.AccountAsset
	for i := range account.Assets {
		if strings.EqualFold(strings.TrimSpace(account.Assets[i].Asset), "USDT") {
			asset = &account.Assets[i]
			break
		}
	}
	if account.MultiAssetsMargin {
		updatedAt := binanceMillisToRFC3339(account.UpdateTime)
		if updatedAt == "" && asset != nil {
			updatedAt = binanceMillisToRFC3339(asset.UpdateTime)
		}
		out.TotalEq = strings.TrimSpace(account.TotalMarginBalance)
		out.AvailEq = strings.TrimSpace(account.AvailableBalance)
		out.UpdatedAt = updatedAt
		out.Details = []analysisBalanceDetail{{
			Ccy:       currency,
			Eq:        strings.TrimSpace(account.TotalMarginBalance),
			EqUsd:     strings.TrimSpace(account.TotalMarginBalance),
			AvailBal:  strings.TrimSpace(account.AvailableBalance),
			AvailEq:   strings.TrimSpace(account.AvailableBalance),
			CashBal:   strings.TrimSpace(account.TotalWalletBalance),
			UpdatedAt: updatedAt,
		}}
		return out
	}
	if asset == nil {
		return out
	}
	updatedAt := binanceMillisToRFC3339(asset.UpdateTime)
	if updatedAt == "" {
		updatedAt = binanceMillisToRFC3339(account.UpdateTime)
	}
	equity := binanceUSDTEquity(*asset)
	available := strings.TrimSpace(asset.AvailableBalance)
	if available == "" {
		available = strings.TrimSpace(account.AvailableBalance)
	}
	out.TotalEq = equity
	out.AvailEq = available
	out.UpdatedAt = updatedAt
	out.Details = []analysisBalanceDetail{{
		Ccy:       currency,
		Eq:        equity,
		EqUsd:     equity,
		AvailBal:  available,
		AvailEq:   available,
		CashBal:   strings.TrimSpace(asset.WalletBalance),
		UpdatedAt: updatedAt,
	}}
	return out
}

// binanceUSDTEquity is mark-to-market equity. Binance's marginBalance already
// includes unrealizedProfit; compute that same value explicitly when the
// response omits marginBalance so open positions remain visible on the chart.
func binanceUSDTEquity(asset binance.AccountAsset) string {
	if value := strings.TrimSpace(asset.MarginBalance); value != "" {
		return value
	}
	wallet := strings.TrimSpace(asset.WalletBalance)
	unrealized := strings.TrimSpace(asset.UnrealizedProfit)
	if wallet == "" {
		return ""
	}
	walletValue, walletErr := strconv.ParseFloat(wallet, 64)
	unrealizedValue, unrealizedErr := strconv.ParseFloat(unrealized, 64)
	if unrealized == "" {
		unrealizedValue, unrealizedErr = 0, nil
	}
	if walletErr != nil || unrealizedErr != nil {
		return wallet
	}
	return strconv.FormatFloat(walletValue+unrealizedValue, 'f', -1, 64)
}

func sortBalanceDetails(details []analysisBalanceDetail) {
	for i := 0; i < len(details); i++ {
		for j := i + 1; j < len(details); j++ {
			if parseFloat(details[j].EqUsd) > parseFloat(details[i].EqUsd) {
				details[i], details[j] = details[j], details[i]
			}
		}
	}
}

func (s *Server) recordUSDTBalanceSnapshot(apiID, envName string, balance okx.AccountBalanceData, observedAt time.Time) error {
	if s.Orders == nil {
		return nil
	}
	for _, detail := range balance.Details {
		if !strings.EqualFold(strings.TrimSpace(detail.Ccy), "USDT") {
			continue
		}
		updatedAt := okxMillisToRFC3339(detail.UTime)
		if updatedAt == "" {
			updatedAt = okxMillisToRFC3339(balance.UTime)
		}
		return s.Orders.UpsertUSDTBalanceSnapshot(storage.USDTBalanceSnapshot{
			Exchange:         trading.ExchangeOKX,
			APIID:            apiID,
			Env:              envName,
			ObservedAt:       observedAt.UTC(),
			Currency:         "USDT",
			EqSource:         "okx_account",
			TotalEq:          strings.TrimSpace(balance.TotalEq),
			Eq:               strings.TrimSpace(detail.Eq),
			EqUsd:            strings.TrimSpace(detail.EqUsd),
			AvailEq:          strings.TrimSpace(detail.AvailEq),
			AvailBal:         strings.TrimSpace(detail.AvailBal),
			CashBal:          strings.TrimSpace(detail.CashBal),
			FrozenBal:        strings.TrimSpace(detail.FrozenBal),
			DisEq:            strings.TrimSpace(detail.DisEq),
			BalanceUpdatedAt: updatedAt,
		})
	}
	return nil
}

func (s *Server) recordBinanceUSDTBalanceSnapshot(apiID, envName string, balance analysisBalance, observedAt time.Time) error {
	if s.Orders == nil {
		return nil
	}
	if analysisBalanceHasNegativeEquityWithPositiveAvailable(balance) {
		return errors.New("refusing Binance equity snapshot with negative equity and positive available balance")
	}
	detail, ok := analysisBalanceDetailForCurrency(balance)
	if !ok {
		return nil
	}
	updatedAt := detail.UpdatedAt
	if updatedAt == "" {
		updatedAt = balance.UpdatedAt
	}
	return s.Orders.UpsertUSDTBalanceSnapshot(storage.USDTBalanceSnapshot{
		Exchange:         trading.ExchangeBinance,
		APIID:            apiID,
		Env:              envName,
		ObservedAt:       observedAt.UTC(),
		Currency:         strings.ToUpper(strings.TrimSpace(balance.Currency)),
		EqSource:         strings.TrimSpace(balance.EqSource),
		TotalEq:          strings.TrimSpace(balance.TotalEq),
		Eq:               strings.TrimSpace(detail.Eq),
		EqUsd:            strings.TrimSpace(detail.EqUsd),
		AvailEq:          strings.TrimSpace(detail.AvailEq),
		AvailBal:         strings.TrimSpace(detail.AvailBal),
		CashBal:          strings.TrimSpace(detail.CashBal),
		FrozenBal:        strings.TrimSpace(detail.FrozenBal),
		DisEq:            strings.TrimSpace(detail.DisEq),
		BalanceUpdatedAt: updatedAt,
	})
}

func (s *Server) recordGateUSDTBalanceSnapshot(apiID, envName string, balance analysisBalance, observedAt time.Time) error {
	if s.Orders == nil {
		return nil
	}
	detail, ok := analysisBalanceDetailForCurrency(balance)
	if !ok {
		return nil
	}
	updatedAt := detail.UpdatedAt
	if updatedAt == "" {
		updatedAt = balance.UpdatedAt
	}
	return s.Orders.UpsertUSDTBalanceSnapshot(storage.USDTBalanceSnapshot{
		Exchange:         trading.ExchangeGate,
		APIID:            apiID,
		Env:              envName,
		ObservedAt:       observedAt.UTC(),
		Currency:         strings.ToUpper(strings.TrimSpace(balance.Currency)),
		EqSource:         "gate_account",
		TotalEq:          strings.TrimSpace(balance.TotalEq),
		Eq:               strings.TrimSpace(detail.Eq),
		EqUsd:            strings.TrimSpace(detail.EqUsd),
		AvailEq:          strings.TrimSpace(detail.AvailEq),
		AvailBal:         strings.TrimSpace(detail.AvailBal),
		CashBal:          strings.TrimSpace(detail.CashBal),
		FrozenBal:        strings.TrimSpace(detail.FrozenBal),
		DisEq:            strings.TrimSpace(detail.DisEq),
		BalanceUpdatedAt: updatedAt,
	})
}

func analysisBalanceDetailForCurrency(balance analysisBalance) (analysisBalanceDetail, bool) {
	currency := strings.TrimSpace(balance.Currency)
	if currency == "" {
		currency = "USDT"
	}
	for _, detail := range balance.Details {
		if strings.EqualFold(strings.TrimSpace(detail.Ccy), currency) {
			return detail, true
		}
	}
	if len(balance.Details) == 1 {
		return balance.Details[0], true
	}
	return analysisBalanceDetail{}, false
}

func okxMillisToRFC3339(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func binanceMillisToRFC3339(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func (s *Server) refreshFills(ctx context.Context, client okx.Client, apiID string, pnlMinutes int, now time.Time) error {
	return s.refreshFillsSince(ctx, client, apiID, analysisPNLSince(now, pnlMinutes), now)
}

func (s *Server) refreshFillsSince(ctx context.Context, client okx.Client, apiID string, cutoff time.Time, now time.Time) error {
	cutoff = cutoff.UTC()
	after := ""
	for page := 0; page < 20; page++ {
		fills, _, err := client.FillsHistory(ctx, "SWAP", after, 100)
		if err != nil {
			return err
		}
		if len(fills) == 0 {
			return nil
		}
		stored := make([]storage.OKXFill, 0, len(fills))
		var oldest time.Time
		for i, fill := range fills {
			fillTimeMS, err := strconv.ParseInt(strings.TrimSpace(fill.FillTime), 10, 64)
			if err != nil {
				continue
			}
			fillTime := time.UnixMilli(fillTimeMS).UTC()
			if oldest.IsZero() || fillTime.Before(oldest) {
				oldest = fillTime
			}
			stored = append(stored, storage.OKXFill{
				APIID:    apiID,
				InstType: fill.InstType,
				InstID:   fill.InstID,
				TradeID:  fill.TradeID,
				OrdID:    fill.OrdID,
				ClOrdID:  fill.ClOrdID,
				Side:     fill.Side,
				FillPx:   fill.FillPx,
				FillSz:   fill.FillSz,
				FillPnl:  fill.FillPnl,
				Fee:      fill.Fee,
				FeeCcy:   fill.FeeCcy,
				FillTime: fillTimeMS,
				RawJSON:  fill.RawJSON,
			})
			if i == len(fills)-1 {
				after = fill.TradeID
				if after == "" {
					after = fill.OrdID
				}
			}
		}
		if err := s.Orders.UpsertOKXFills(stored, now); err != nil {
			return err
		}
		if oldest.IsZero() || oldest.Before(cutoff) || len(fills) < 100 || after == "" {
			return nil
		}
	}
	return nil
}

func (s *Server) fetchBinanceAnalysisTrades(ctx context.Context, client binance.Client, apiID string, cfg config.Config, pnlMinutes int, now time.Time) ([]analysisTrade, error) {
	since := analysisPositionSince(now, pnlMinutes)
	if s.Orders != nil {
		fills, err := s.Orders.ListBinanceFills(apiID, since)
		if err != nil {
			return nil, err
		}
		trades := make([]analysisTrade, 0, len(fills))
		for _, fill := range fills {
			if trade, ok := analysisTradeFromBinanceFill(fill); ok {
				trades = append(trades, trade)
			}
		}
		return trades, nil
	}
	out := []analysisTrade{}
	symbols := s.analysisBinanceSymbols(cfg, apiID, analysisEnvName(cfg), since, true)
	if len(symbols) == 0 {
		if len(out) > 0 {
			return aggregateAnalysisTrades(out), nil
		}
		return nil, nil
	}
	symbolErrs := []error{}
	invalidSymbols := []string{}
	successfulSymbols := 0
	for _, symbol := range symbols {
		if until, blocked := binance.RateLimitPauseUntil(now); blocked {
			symbolErrs = append(symbolErrs, fmt.Errorf("Binance analysis trades paused until %s after REST rate limiting", until.Format(time.RFC3339)))
			break
		}
		trades, err := s.fetchBinanceAnalysisSymbolTrades(ctx, client, apiID, symbol, since, now.UTC())
		out = append(out, trades...)
		if err != nil {
			// The durable symbol catalog can retain contracts that Binance has
			// since delisted or removed from the current environment.  A -1121
			// response for one such symbol must not make otherwise valid recent
			// analysis stale; keep processing the remaining symbols.
			if binance.IsAPIErrorCode(err, -1121) {
				invalidSymbols = append(invalidSymbols, symbol)
				continue
			}
			symbolErr := fmt.Errorf("Binance %s analysis trades: %w", symbol, err)
			symbolErrs = append(symbolErrs, symbolErr)
			if _, blocked := binance.RateLimitPauseUntil(now); blocked {
				break
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return out, errors.Join(symbolErrs...)
			}
		} else {
			successfulSymbols++
		}
	}
	if len(symbolErrs) == 0 && successfulSymbols == 0 && len(invalidSymbols) > 0 && len(out) == 0 {
		return out, fmt.Errorf("Binance analysis symbols are unavailable: %s", strings.Join(invalidSymbols, ", "))
	}
	return out, errors.Join(symbolErrs...)
}

func (s *Server) syncBinanceAnalysisFills(ctx context.Context, cfg config.Config, client binance.Client, apiID, env string, pnlMinutes int, now time.Time) error {
	if s.Orders == nil {
		return errors.New("order database is not configured")
	}
	since := analysisPNLSince(now, pnlMinutes)
	symbols := s.analysisBinanceSymbols(cfg, apiID, env, since, true)
	var syncErrors []error
	for _, symbol := range symbols {
		if until, paused := binance.RateLimitPauseUntil(now); paused {
			syncErrors = append(syncErrors, fmt.Errorf("Binance fill sync paused until %s after REST rate limiting", until.Format(time.RFC3339)))
			break
		}
		state, found, err := s.Orders.LoadBinanceAnalysisFillSyncState(apiID, symbol)
		if err != nil {
			syncErrors = append(syncErrors, fmt.Errorf("load Binance fill sync state for %s: %w", symbol, err))
			continue
		}
		coveredSince := since.UnixMilli()
		fetchRanges := make([][2]time.Time, 0, 2)
		incrementalStart := since
		if found {
			coveredSince = state.CoveredSinceMS
			if since.UnixMilli() < state.CoveredSinceMS {
				fetchRanges = append(fetchRanges, [2]time.Time{since, time.UnixMilli(state.CoveredSinceMS - 1).UTC()})
				coveredSince = since.UnixMilli()
			}
			if state.LastSyncedMS > 0 {
				incrementalStart = time.UnixMilli(state.LastSyncedMS).UTC().Add(-binanceAnalysisFillSyncOverlap)
			}
			if incrementalStart.Before(time.UnixMilli(coveredSince).UTC()) {
				incrementalStart = time.UnixMilli(coveredSince).UTC()
			}
		}
		if incrementalStart.After(now) {
			incrementalStart = now
		}
		fetchRanges = append(fetchRanges, [2]time.Time{incrementalStart, now})
		var symbolErr error
		for _, fetchRange := range fetchRanges {
			if fetchRange[1].Before(fetchRange[0]) {
				continue
			}
			trades, fetchErr := s.fetchBinanceAnalysisSymbolTrades(ctx, client, apiID, symbol, fetchRange[0], fetchRange[1])
			fills := make([]storage.BinanceFill, 0, len(trades))
			for _, trade := range trades {
				fills = append(fills, storage.BinanceFill{
					APIID: apiID, Symbol: trade.InstID, TradeID: trade.TradeID, OrderID: trade.OrdID,
					Side: trade.Side, PositionSide: trade.PosSide, Price: trade.FillPx, Qty: trade.FillSz,
					RealizedPnl: trade.FillPnl, Commission: trade.Fee, CommissionAsset: trade.FeeCcy,
					FillTime: trade.FillTS,
				})
			}
			if _, saveErr := s.Orders.UpsertBinanceFills(fills, now); saveErr != nil {
				symbolErr = errors.Join(fetchErr, fmt.Errorf("save Binance fills for %s: %w", symbol, saveErr))
				break
			}
			if tradeFillMonitorBinanceEnabled(cfg) {
				if reconcileErr := s.processBinanceFills(ctx, cfg, client, fills, now); reconcileErr != nil {
					symbolErr = errors.Join(fetchErr, fmt.Errorf("reconcile Binance fills for %s: %w", symbol, reconcileErr))
					break
				}
			}
			if fetchErr != nil {
				// Local order history can contain contracts Binance has since
				// delisted. Treat -1121 as a completed no-data range so one stale
				// symbol does not mark the account-wide incremental sync as failed.
				if binance.IsAPIErrorCode(fetchErr, -1121) {
					break
				}
				symbolErr = fetchErr
				break
			}
		}
		if symbolErr != nil {
			syncErrors = append(syncErrors, fmt.Errorf("Binance %s incremental fills: %w", symbol, symbolErr))
			continue
		}
		if err := s.Orders.SaveBinanceAnalysisFillSyncState(storage.BinanceAnalysisFillSyncState{
			APIID: apiID, Symbol: symbol, CoveredSinceMS: coveredSince, LastSyncedMS: now.UnixMilli(), UpdatedAt: now,
		}); err != nil {
			syncErrors = append(syncErrors, fmt.Errorf("save Binance fill sync state for %s: %w", symbol, err))
		}
	}
	return errors.Join(syncErrors...)
}

func (s *Server) fetchBinanceAnalysisSymbolTrades(ctx context.Context, client binance.Client, apiID, symbol string, since, until time.Time) ([]analysisTrade, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if symbol == "" {
		return nil, nil
	}
	out := []analysisTrade{}
	windowEnd := until.UTC()
	if windowEnd.IsZero() {
		windowEnd = time.Now().UTC()
	}
	for windowEnd.After(since) {
		windowStart := windowEnd.Add(-binanceAnalysisTradeWindow)
		if windowStart.Before(since) {
			windowStart = since
		}
		trades, err := client.UserTrades(ctx, symbol, windowStart, windowEnd, binanceAnalysisTradeLimit)
		if err != nil {
			return out, err
		}
		for _, trade := range trades {
			row, ok := analysisTradeFromBinanceTrade(apiID, trade)
			if !ok || row.FillTime.Before(since) || row.FillTime.After(until) {
				continue
			}
			out = append(out, row)
		}
		if len(trades) >= binanceAnalysisTradeLimit {
			return out, fmt.Errorf("Binance %s 7d trades reached %d limit; analysis trade history may be incomplete", symbol, binanceAnalysisTradeLimit)
		}
		windowEnd = windowStart.Add(-time.Millisecond)
	}
	return out, nil
}

func (s *Server) analysisBinanceSymbols(cfg config.Config, apiID, tradeEnv string, since time.Time, includeConfigured bool) []string {
	seen := map[string]bool{}
	add := func(symbol string) {
		symbol = strings.ToUpper(strings.TrimSpace(symbol))
		if symbol == "" || seen[symbol] || !analysisBinanceSymbolSupported(symbol) {
			return
		}
		seen[symbol] = true
	}
	// cfg.Symbols is the global UI/trading catalog and can contain hundreds of
	// instruments. It is not evidence that this account has traded every one.
	// Keep the config fallback for small/test installations, while production
	// analysis uses durable order/lifecycle symbols below.
	if includeConfigured && len(cfg.Symbols) <= maxAnalysisConfiguredSymbols {
		for key, sym := range cfg.Symbols {
			if symbol, ok := deriveBinanceAnalysisSymbol(sym.Coinpair, key, ""); ok {
				add(symbol)
			}
		}
	}
	if s.Orders != nil {
		if apiID != "" {
			if fills, err := s.Orders.ListBinanceFills(apiID, since); err == nil {
				for _, fill := range fills {
					add(fill.Symbol)
				}
			}
			if instIDs, err := s.Orders.ListExchangeOrderInstIDs(trading.ExchangeBinance, apiID, tradeEnv); err == nil {
				for _, instID := range instIDs {
					if symbol, ok := deriveBinanceAnalysisSymbol(instID); ok {
						add(symbol)
					}
				}
			}
		}
		for _, rec := range s.Orders.List(10000) {
			if rec.AcceptedAt.Before(since) && rec.UpdatedAt.Before(since) {
				continue
			}
			if trading.NormalizeExchange(rec.TargetExchange) != trading.ExchangeBinance {
				continue
			}
			if symbol, ok := deriveBinanceAnalysisSymbol(rec.Result.InstID, rec.Coinpair, rec.Ticker); ok {
				add(symbol)
			}
		}
	}
	symbols := make([]string, 0, len(seen))
	for symbol := range seen {
		symbols = append(symbols, symbol)
	}
	sort.Strings(symbols)
	return symbols
}

func deriveBinanceAnalysisSymbol(candidates ...string) (string, bool) {
	for _, candidate := range candidates {
		raw := strings.ToUpper(strings.TrimSpace(candidate))
		if raw == "" {
			continue
		}
		if strings.Contains(raw, "-") {
			parts := strings.Split(raw, "-")
			if len(parts) >= 2 && analysisBinanceQuoteAsset(parts[1]) {
				raw = parts[0] + parts[1]
			}
		}
		symbol, err := binance.DeriveUSDMSymbol(raw, raw)
		if err != nil {
			continue
		}
		symbol = strings.ToUpper(strings.TrimSpace(symbol))
		if analysisBinanceSymbolSupported(symbol) {
			return symbol, true
		}
	}
	return "", false
}

func analysisBinanceSymbolSupported(symbol string) bool {
	for _, quote := range []string{"USDT", "USDC"} {
		if strings.HasSuffix(symbol, quote) && len(symbol) > len(quote) {
			return true
		}
	}
	return false
}

func analysisBinanceQuoteAsset(quote string) bool {
	for _, supported := range []string{"USDT", "USDC"} {
		if quote == supported {
			return true
		}
	}
	return false
}

func analysisTradeFromOKXFill(fill storage.OKXFill) (analysisTrade, bool) {
	instID := strings.ToUpper(strings.TrimSpace(fill.InstID))
	if instID == "" || fill.FillTime <= 0 {
		return analysisTrade{}, false
	}
	return analysisTrade{
		Exchange:  trading.ExchangeOKX,
		APIID:     strings.TrimSpace(fill.APIID),
		InstID:    instID,
		TradeID:   strings.TrimSpace(fill.TradeID),
		OrdID:     strings.TrimSpace(fill.OrdID),
		Side:      strings.TrimSpace(fill.Side),
		PosSide:   analysisOKXFillPosSide(fill),
		FillPx:    strings.TrimSpace(fill.FillPx),
		FillSz:    strings.TrimSpace(fill.FillSz),
		FillPnl:   strings.TrimSpace(fill.FillPnl),
		Fee:       strings.TrimSpace(fill.Fee),
		FeeCcy:    strings.TrimSpace(fill.FeeCcy),
		FillTime:  time.UnixMilli(fill.FillTime).UTC(),
		FillTS:    fill.FillTime,
		FillCount: 1,
	}, true
}

func analysisOKXFillPosSide(fill storage.OKXFill) string {
	var payload struct {
		PosSide string `json:"posSide"`
	}
	if strings.TrimSpace(fill.RawJSON) != "" && json.Unmarshal([]byte(fill.RawJSON), &payload) == nil {
		return normalizeAnalysisPositionSide(payload.PosSide)
	}
	return ""
}

func analysisTradeFromBinanceTrade(apiID string, trade binance.UserTrade) (analysisTrade, bool) {
	instID := strings.ToUpper(strings.TrimSpace(trade.Symbol))
	if instID == "" || trade.Time <= 0 {
		return analysisTrade{}, false
	}
	fee := normalizedBinanceFee(trade.Commission)
	return analysisTrade{
		Exchange:  trading.ExchangeBinance,
		APIID:     strings.TrimSpace(apiID),
		InstID:    instID,
		TradeID:   strconv.FormatInt(trade.ID, 10),
		OrdID:     strconv.FormatInt(trade.OrderID, 10),
		Side:      strings.TrimSpace(trade.Side),
		PosSide:   normalizeAnalysisPositionSide(trade.PositionSide),
		FillPx:    strings.TrimSpace(trade.Price),
		FillSz:    strings.TrimSpace(trade.Qty),
		FillPnl:   strings.TrimSpace(trade.RealizedPnl),
		Fee:       fee,
		FeeCcy:    strings.TrimSpace(trade.CommissionAsset),
		FillTime:  time.UnixMilli(trade.Time).UTC(),
		FillTS:    trade.Time,
		FillCount: 1,
	}, true
}

func analysisTradeFromBinanceFill(fill storage.BinanceFill) (analysisTrade, bool) {
	if strings.TrimSpace(fill.Symbol) == "" || fill.FillTime <= 0 {
		return analysisTrade{}, false
	}
	return analysisTrade{
		Exchange:  trading.ExchangeBinance,
		APIID:     strings.TrimSpace(fill.APIID),
		InstID:    strings.ToUpper(strings.TrimSpace(fill.Symbol)),
		TradeID:   strings.TrimSpace(fill.TradeID),
		OrdID:     strings.TrimSpace(fill.OrderID),
		Side:      strings.TrimSpace(fill.Side),
		PosSide:   normalizeAnalysisPositionSide(fill.PositionSide),
		FillPx:    strings.TrimSpace(fill.Price),
		FillSz:    strings.TrimSpace(fill.Qty),
		FillPnl:   strings.TrimSpace(fill.RealizedPnl),
		Fee:       normalizedBinanceFee(fill.Commission),
		FeeCcy:    strings.TrimSpace(fill.CommissionAsset),
		FillTime:  time.UnixMilli(fill.FillTime).UTC(),
		FillTS:    fill.FillTime,
		FillCount: 1,
	}, true
}

const binanceAnalysisADLPriceWindow = 10 * time.Second

// correctBinanceAnalysisADLPrices repairs the synthetic price returned for an
// ADL order. Binance exposes the ADL client order as "adl_autoclose" and can
// report its placeholder price (for example 1000) even when the corresponding
// autoclose order in the same execution has the real average price. Keep the
// fill in the position history, but use the real sibling close price for
// matching and P&L calculation.
func correctBinanceAnalysisADLPrices(trades []analysisTrade, orders []storage.ExchangeOrder) int {
	if len(trades) == 0 || len(orders) == 0 {
		return 0
	}
	byOrderID := make(map[string]storage.ExchangeOrder, len(orders))
	for _, order := range orders {
		if trading.NormalizeExchange(order.Exchange) != trading.ExchangeBinance {
			continue
		}
		remoteID := strings.TrimSpace(order.RemoteOrderID)
		if remoteID == "" {
			continue
		}
		byOrderID[remoteID] = order
	}
	corrected := 0
	for i := range trades {
		trade := &trades[i]
		if trading.NormalizeExchange(trade.Exchange) != trading.ExchangeBinance {
			continue
		}
		adl, ok := byOrderID[strings.TrimSpace(trade.OrdID)]
		if !ok || !strings.EqualFold(strings.TrimSpace(adl.ClientOrderID), "adl_autoclose") {
			continue
		}
		adlTime := adl.FinishedAt
		if adlTime.IsZero() {
			adlTime = adl.UpdatedAt
		}
		if adlTime.IsZero() {
			adlTime = adl.CreatedAt
		}
		if adlTime.IsZero() {
			adlTime = trade.FillTime
		}
		bestDistance := binanceAnalysisADLPriceWindow + time.Second
		bestPrice := ""
		for _, sibling := range orders {
			if trading.NormalizeExchange(sibling.Exchange) != trading.ExchangeBinance ||
				!strings.EqualFold(strings.TrimSpace(sibling.InstID), strings.TrimSpace(adl.InstID)) ||
				!strings.EqualFold(strings.TrimSpace(sibling.Status), "FILLED") ||
				strings.EqualFold(strings.TrimSpace(sibling.ClientOrderID), "adl_autoclose") ||
				!strings.EqualFold(strings.TrimSpace(sibling.Side), strings.TrimSpace(adl.Side)) {
				continue
			}
			price, priceOK := parsePositiveFloat(sibling.AveragePrice)
			if !priceOK {
				continue
			}
			siblingTime := sibling.FinishedAt
			if siblingTime.IsZero() {
				siblingTime = sibling.UpdatedAt
			}
			if siblingTime.IsZero() {
				siblingTime = sibling.CreatedAt
			}
			distance := siblingTime.Sub(adlTime)
			if distance < 0 {
				distance = -distance
			}
			if distance > binanceAnalysisADLPriceWindow || distance >= bestDistance {
				continue
			}
			bestDistance = distance
			bestPrice = trading.NormalizeFloat(price)
		}
		if bestPrice == "" || strings.TrimSpace(trade.FillPx) == bestPrice {
			continue
		}
		trade.FillPx = bestPrice
		corrected++
	}
	return corrected
}

func (s *Server) correctBinanceAnalysisADLPrices(apiID, tradeEnv string, trades []analysisTrade) {
	if s == nil || s.Orders == nil || strings.TrimSpace(apiID) == "" || len(trades) == 0 {
		return
	}
	orderSymbols := map[string]struct{}{}
	var from, to time.Time
	for _, trade := range trades {
		if trading.NormalizeExchange(trade.Exchange) != trading.ExchangeBinance || trade.FillTime.IsZero() {
			continue
		}
		symbol := strings.ToUpper(strings.TrimSpace(trade.InstID))
		if symbol == "" {
			continue
		}
		orderSymbols[symbol] = struct{}{}
		if from.IsZero() || trade.FillTime.Before(from) {
			from = trade.FillTime
		}
		if to.IsZero() || trade.FillTime.After(to) {
			to = trade.FillTime
		}
	}
	if len(orderSymbols) == 0 {
		return
	}
	from = from.Add(-binanceAnalysisADLPriceWindow)
	to = to.Add(binanceAnalysisADLPriceWindow)
	orders := []storage.ExchangeOrder{}
	for symbol := range orderSymbols {
		for offset := 0; ; offset += 200 {
			page, err := s.Orders.ListExchangeOrders(storage.ExchangeOrderFilter{
				Exchange: trading.ExchangeBinance,
				APIID:    apiID,
				TradeEnv: tradeEnv,
				InstID:   symbol,
				From:     from,
				To:       to,
				Limit:    200,
				Offset:   offset,
			})
			if err != nil {
				return
			}
			orders = append(orders, page.Orders...)
			if len(page.Orders) == 0 || offset+len(page.Orders) >= page.Total {
				break
			}
		}
	}
	correctBinanceAnalysisADLPrices(trades, orders)
}

func normalizedBinanceFee(commission string) string {
	raw := strings.TrimSpace(commission)
	if raw == "" || raw == "0" {
		return raw
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		if strings.HasPrefix(raw, "-") {
			return raw
		}
		return "-" + raw
	}
	if value > 0 {
		value = -value
	}
	return trading.NormalizeFloat(value)
}

type analysisTradeAggregate struct {
	trade            analysisTrade
	totalSize        float64
	totalQuote       float64
	totalTurnover    float64
	turnoverComplete bool
	totalPnl         float64
	totalFee         float64
	feeParsed        bool
	pnlParsed        bool
}

func aggregateAnalysisTrades(trades []analysisTrade) []analysisTrade {
	if len(trades) == 0 {
		return nil
	}
	order := []string{}
	groups := map[string]*analysisTradeAggregate{}
	for _, trade := range trades {
		trade.Exchange = trading.NormalizeExchange(trade.Exchange)
		trade.APIID = strings.TrimSpace(trade.APIID)
		trade.InstID = strings.ToUpper(strings.TrimSpace(trade.InstID))
		trade.OrdID = strings.TrimSpace(trade.OrdID)
		trade.TradeID = strings.TrimSpace(trade.TradeID)
		trade.Side = strings.TrimSpace(trade.Side)
		trade.PosSide = normalizeAnalysisPositionSide(trade.PosSide)
		trade.PositionEffect = normalizeAnalysisPositionEffect(trade.PositionEffect)
		trade.Operation = normalizeAnalysisTradeOperation(trade.Operation, trade.PositionEffect)
		trade.OperationSource = normalizeAnalysisTradeSource(trade.OperationSource)
		if trade.OperationSource == "" && trade.Operation != "" {
			trade.OperationSource = "exchange"
		}
		if trade.InstID == "" || trade.FillTS <= 0 {
			continue
		}
		if trade.FillCount <= 0 {
			trade.FillCount = 1
		}
		key := analysisTradeGroupKey(trade)
		group := groups[key]
		if group == nil {
			group = &analysisTradeAggregate{trade: trade, turnoverComplete: true}
			group.trade.FillCount = 0
			groups[key] = group
			order = append(order, key)
		} else {
			mergeAnalysisTradeText(&group.trade, trade)
		}
		group.trade.FillCount += trade.FillCount
		size, sizeOK := parsePositiveFloat(trade.FillSz)
		price, priceOK := parsePositiveFloat(trade.FillPx)
		if sizeOK {
			group.totalSize += size
			if priceOK {
				group.totalQuote += price * size
			}
		}
		if turnover, turnoverOK := parsePositiveFloat(trade.Turnover); turnoverOK {
			group.totalTurnover += turnover
		} else {
			group.turnoverComplete = false
		}
		if pnl, ok := parseAnyFloat(trade.FillPnl); ok {
			group.totalPnl += pnl
			group.pnlParsed = true
		}
		if fee, ok := parseAnyFloat(trade.Fee); ok {
			group.totalFee += fee
			group.feeParsed = true
		}
		if trade.FillTS > group.trade.FillTS {
			group.trade.FillTS = trade.FillTS
			group.trade.FillTime = trade.FillTime
			group.trade.TradeID = trade.TradeID
		}
	}
	out := make([]analysisTrade, 0, len(groups))
	for _, key := range order {
		group := groups[key]
		if group == nil {
			continue
		}
		trade := group.trade
		if trade.FillCount <= 0 {
			trade.FillCount = 1
		}
		if group.totalSize > 0 {
			trade.FillSz = trading.NormalizeFloat(group.totalSize)
			if group.totalQuote > 0 {
				trade.FillPx = trading.NormalizeFloat(group.totalQuote / group.totalSize)
			}
		}
		if group.turnoverComplete && group.totalTurnover > 0 {
			trade.Turnover = trading.NormalizeFloat(group.totalTurnover)
		}
		if group.pnlParsed {
			trade.FillPnl = trading.NormalizeFloat(group.totalPnl)
		}
		if group.feeParsed {
			trade.Fee = trading.NormalizeFloat(group.totalFee)
		}
		out = append(out, trade)
	}
	return out
}

func analysisTradeGroupKey(trade analysisTrade) string {
	orderID := strings.TrimSpace(trade.OrdID)
	if orderID == "" {
		orderID = "trade:" + strings.TrimSpace(trade.TradeID)
	}
	return trading.NormalizeExchange(trade.Exchange) + "|" +
		strings.TrimSpace(trade.APIID) + "|" +
		strings.ToUpper(strings.TrimSpace(trade.InstID)) + "|" +
		strings.ToLower(strings.TrimSpace(trade.Side)) + "|" +
		orderID
}

func mergeAnalysisTradeText(dst *analysisTrade, src analysisTrade) {
	if dst.OrdID == "" {
		dst.OrdID = src.OrdID
	}
	if dst.Side == "" {
		dst.Side = src.Side
	}
	if dst.PosSide == "" {
		dst.PosSide = src.PosSide
	}
	if dst.PositionEffect == "" {
		dst.PositionEffect = src.PositionEffect
	}
	if dst.Operation == "" {
		dst.Operation = src.Operation
	}
	if dst.OperationSource == "" {
		dst.OperationSource = src.OperationSource
	}
	mergeAnalysisStrategy(&dst.Strategy, src.Strategy)
	if dst.SourceAction == "" {
		dst.SourceAction = src.SourceAction
	}
	if dst.FillPx == "" {
		dst.FillPx = src.FillPx
	}
	if dst.FillSz == "" {
		dst.FillSz = src.FillSz
	}
	if dst.FillPnl == "" {
		dst.FillPnl = src.FillPnl
	}
	if dst.Fee == "" {
		dst.Fee = src.Fee
	}
	if dst.FeeCcy == "" {
		dst.FeeCcy = src.FeeCcy
	} else if src.FeeCcy != "" && !strings.EqualFold(dst.FeeCcy, src.FeeCcy) {
		dst.FeeCcy = ""
	}
}

type analysisOrderMeta struct {
	SourceConfirmed   bool
	Leverage          int
	PositionEffect    string
	PositionSide      string
	Operation         string
	OperationSource   string
	Strategy          string
	SourceAction      string
	GammaFlipSnapshot *domain.GammaFlipSnapshot
}

func enrichAnalysisTrades(cfg config.Config, trades []analysisTrade, records []storage.OrderRecord) {
	enrichAnalysisTradesWithEvents(cfg, trades, records, nil)
}

func (s *Server) analysisTradeMonitorEvents() []storage.TradeMonitorEvent {
	if s == nil || s.Orders == nil {
		return nil
	}
	events, err := s.Orders.ListTradeMonitorEvents(storage.TradeMonitorFilter{}, 1000)
	if err != nil {
		return nil
	}
	return events
}

func enrichAnalysisTradesWithEvents(cfg config.Config, trades []analysisTrade, records []storage.OrderRecord, events []storage.TradeMonitorEvent) {
	orderIndex := analysisOrderMetaIndex(records)
	eventIndex := analysisTradeMonitorEventIndex(events)
	for i := range trades {
		trade := &trades[i]
		if meta, ok := orderIndex[analysisOrderKey(trade.Exchange, trade.APIID, trade.InstID, trade.OrdID)]; ok {
			if meta.Leverage > 0 {
				trade.Leverage = meta.Leverage
			}
			if meta.PositionEffect != "" {
				trade.PositionEffect = meta.PositionEffect
			}
			if meta.PositionSide != "" {
				trade.PosSide = meta.PositionSide
			}
			if meta.Operation != "" {
				trade.Operation = meta.Operation
			}
			if meta.OperationSource != "" {
				trade.OperationSource = meta.OperationSource
				trade.SourceConfirmed = meta.SourceConfirmed
			}
			if meta.Strategy != "" {
				trade.Strategy = meta.Strategy
			}
			if meta.SourceAction != "" {
				trade.SourceAction = meta.SourceAction
			}
			if meta.GammaFlipSnapshot != nil {
				trade.GammaFlipSnapshot = meta.GammaFlipSnapshot
			}
		}
		if meta, ok := eventIndex[analysisOrderKey(trade.Exchange, trade.APIID, trade.InstID, trade.OrdID)]; ok {
			if trade.Operation == "" && meta.Operation != "" {
				trade.Operation = meta.Operation
			}
			if trade.OperationSource == "" && meta.OperationSource != "" {
				trade.OperationSource = meta.OperationSource
				trade.SourceConfirmed = meta.SourceConfirmed
			}
		}
		// OKX fill history does not include leverage. Keep the recorded order
		// leverage when available, and otherwise use the configured OKX leverage
		// so an account fill without a local order record can still show ROI.
		if trade.Leverage <= 0 && trading.NormalizeExchange(trade.Exchange) == trading.ExchangeOKX && cfg.Trading.Leverage > 0 {
			trade.Leverage = cfg.Trading.Leverage
		}
		trade.PosSide = normalizeAnalysisPositionSide(trade.PosSide)
		trade.PositionEffect = normalizeAnalysisPositionEffect(trade.PositionEffect)
		trade.Operation = normalizeAnalysisTradeOperation(trade.Operation, trade.PositionEffect)
		trade.OperationSource = normalizeAnalysisTradeSource(trade.OperationSource)
		if trade.OperationSource == "" && trade.Operation != "" {
			trade.OperationSource = "exchange"
		}
		if trade.Leverage > 0 {
			if margin, ok := analysisTradeMargin(cfg, *trade); ok {
				trade.Margin = margin
			}
		}
		if strings.TrimSpace(trade.Turnover) == "" {
			if turnover := analysisTradeTurnoverValue(cfg, *trade); turnover > 0 {
				trade.Turnover = trading.NormalizeFloat(turnover)
			}
		}
		trade.NetPnL = analysisTradeNetPnL(*trade)
	}
}

func analysisOrderMetaIndex(records []storage.OrderRecord) map[string]analysisOrderMeta {
	out := map[string]analysisOrderMeta{}
	for _, rec := range records {
		exchange := trading.NormalizeExchange(rec.TargetExchange)
		if strings.TrimSpace(rec.Result.TargetExchange) != "" {
			exchange = trading.NormalizeExchange(rec.Result.TargetExchange)
		}
		instID := strings.ToUpper(strings.TrimSpace(rec.Result.InstID))
		if instID == "" {
			instID = analysisRecordInstID(exchange, rec)
		}
		leverage := rec.Result.Leverage
		if leverage <= 0 {
			leverage = rec.Leverage
		}
		if exchange == "" || instID == "" || leverage <= 0 {
			if exchange == "" || instID == "" {
				continue
			}
		}
		positionEffect := normalizeAnalysisPositionEffect(firstNonEmptyString(rec.Result.PositionEffect, rec.PositionEffect))
		positionSide := normalizeAnalysisPositionSide(firstNonEmptyString(rec.Result.PositionSide, rec.PositionSide))
		operation, operationSource, confirmed := analysisOrderOrigin(rec, positionEffect)
		for _, ordID := range splitAnalysisOrderIDs(rec.Result.OrdID) {
			for _, apiID := range analysisRecordAPIIDs(rec) {
				key := analysisOrderKey(exchange, apiID, instID, ordID)
				if key == "" {
					continue
				}
				if _, exists := out[key]; !exists {
					out[key] = analysisOrderMeta{
						SourceConfirmed:   confirmed,
						Leverage:          leverage,
						PositionEffect:    positionEffect,
						PositionSide:      positionSide,
						Operation:         operation,
						OperationSource:   operationSource,
						Strategy:          analysisOrderStrategy(rec),
						SourceAction:      string(rec.SourceAction),
						GammaFlipSnapshot: rec.GammaFlipSnapshot,
					}
				}
			}
		}
	}
	return out
}

func enrichAnalysisPositionTradesWithGamma(positions []analysisPositionTrade, trades []analysisTrade) {
	byEntryOrder := make(map[string]*domain.GammaFlipSnapshot)
	for _, trade := range trades {
		if trade.GammaFlipSnapshot == nil || normalizeAnalysisPositionEffect(trade.PositionEffect) != trading.PositionEffectOpen {
			continue
		}
		key := analysisOrderKey(trade.Exchange, trade.APIID, trade.InstID, trade.OrdID)
		if key != "" && byEntryOrder[key] == nil {
			byEntryOrder[key] = trade.GammaFlipSnapshot
		}
	}
	for i := range positions {
		key := analysisOrderKey(positions[i].Exchange, positions[i].APIID, positions[i].InstID, positions[i].EntryOrdID)
		if snapshot := byEntryOrder[key]; snapshot != nil {
			positions[i].GammaFlipSnapshot = snapshot
		}
	}
}

func analysisOrderStrategy(rec storage.OrderRecord) string {
	if strategy := strings.ToLower(strings.TrimSpace(rec.MarketStrategy)); strategy != "" {
		return strategy
	}
	var payload struct {
		Condition string `json:"condition"`
		Source    string `json:"source"`
	}
	if strings.TrimSpace(rec.RawJSON) != "" && json.Unmarshal([]byte(rec.RawJSON), &payload) == nil {
		condition := strings.ToLower(strings.TrimSpace(payload.Condition))
		source := strings.ToLower(strings.TrimSpace(payload.Source))
		switch {
		case strings.HasPrefix(condition, "value_area_") || strings.Contains(source, "value_area"):
			// Keep the analysis label aligned with the order-history label while
			// preserving the position-gate meaning of value_area_manual.
			return "value_area"
		case source == "tradingview":
			return "tradingview"
		case source == "position_monitor":
			return "position_monitor"
		case source == "stop_loss_webhook":
			return "stop_loss_webhook"
		case source == "take_profit_webhook":
			return "take_profit_webhook"
		case source == "analysis_manual":
			return "analysis_manual"
		}
	}
	return orderRecordSignalKind(rec)
}

func mergeAnalysisStrategy(dst *string, src string) {
	if dst == nil {
		return
	}
	src = strings.ToLower(strings.TrimSpace(src))
	if src == "" {
		return
	}
	current := strings.ToLower(strings.TrimSpace(*dst))
	if current == "" {
		*dst = src
		return
	}
	if current != src {
		*dst = "mixed"
	}
}

func analysisOrderOperation(rec storage.OrderRecord, positionEffect string) (string, string) {
	op, source, _ := analysisOrderOrigin(rec, positionEffect)
	return op, source
}

func analysisOrderOrigin(rec storage.OrderRecord, positionEffect string) (string, string, bool) {
	var raw struct {
		Condition   string `json:"condition"`
		Text        string `json:"text"`
		OrderIntent string `json:"order_intent"`
		Source      string `json:"source"`
	}
	if strings.TrimSpace(rec.RawJSON) != "" {
		_ = json.Unmarshal([]byte(rec.RawJSON), &raw)
	}
	intent := strings.Join([]string{
		rec.OrderIntent,
		raw.OrderIntent,
		raw.Condition,
		raw.Text,
	}, " ")
	operation := normalizeAnalysisTradeOperation(intent, positionEffect)
	source := normalizeAnalysisTradeSource(strings.Join([]string{raw.Source, raw.Condition, raw.Text}, " "))
	if source == "" && operation != "" {
		return operation, "auto", false
	}
	return operation, source, true
}

func normalizeAnalysisTradeOperation(raw, positionEffect string) string {
	text := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(text, "stop_loss"), strings.Contains(text, "stop-loss"), strings.Contains(text, "stop loss"), strings.Contains(text, "stoploss"), strings.Contains(text, "止损"), strings.Contains(text, "止損"), strings.Contains(text, "sl"):
		return "stop_loss"
	case strings.Contains(text, "take_profit"), strings.Contains(text, "take-profit"), strings.Contains(text, "take profit"), strings.Contains(text, "takeprofit"), strings.Contains(text, "止盈"), strings.Contains(text, "tp"):
		return "take_profit"
	case strings.Contains(text, "close"), strings.Contains(text, "exit"), strings.Contains(text, "reduce"), strings.Contains(text, "平仓"), strings.Contains(text, "平倉"), strings.Contains(text, "离场"), strings.Contains(text, "離場"):
		return "close"
	case strings.Contains(text, "open"), strings.Contains(text, "entry"), strings.Contains(text, "enter"), strings.Contains(text, "开仓"), strings.Contains(text, "開倉"), strings.Contains(text, "入场"), strings.Contains(text, "入場"):
		return "open"
	}
	switch normalizeAnalysisPositionEffect(positionEffect) {
	case trading.PositionEffectOpen:
		return "open"
	case trading.PositionEffectClose:
		return "close"
	default:
		return ""
	}
}

func normalizeAnalysisTradeSource(raw string) string {
	text := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(text, "manual"), strings.Contains(text, "手动"), strings.Contains(text, "手動"):
		return "manual"
	case text == "monitor", strings.Contains(text, "trade_monitor"), strings.Contains(text, "lifecycle"), strings.Contains(text, "成交监听"):
		return "monitor"
	case strings.Contains(text, "auto"), strings.Contains(text, "automated"), strings.Contains(text, "自动"), strings.Contains(text, "自動"), strings.Contains(text, "tradingview"), strings.Contains(text, "liquidation_alert"), strings.Contains(text, "position_monitor"), strings.Contains(text, "reentry"):
		return "auto"
	case text != "":
		return "exchange"
	default:
		return ""
	}
}

func analysisTradeMonitorEventIndex(events []storage.TradeMonitorEvent) map[string]analysisOrderMeta {
	out := map[string]analysisOrderMeta{}
	for _, event := range events {
		if strings.ToLower(strings.TrimSpace(event.EventType)) != "lifecycle_exit" && strings.ToLower(strings.TrimSpace(event.EventType)) != "lifecycle_open" {
			continue
		}
		var fill storage.BinanceFill
		if strings.TrimSpace(event.RawJSON) == "" || json.Unmarshal([]byte(event.RawJSON), &fill) != nil {
			continue
		}
		operation := ""
		switch strings.ToLower(strings.TrimSpace(event.Status)) {
		case storage.TradeLifecycleTPHit:
			operation = "take_profit"
		case storage.TradeLifecycleSLHit:
			operation = "stop_loss"
		case storage.TradeLifecycleExited:
			operation = "close"
		default:
			if strings.EqualFold(event.EventType, "lifecycle_open") {
				operation = "open"
			}
		}
		key := analysisOrderKey(event.Exchange, event.APIID, fill.Symbol, fill.OrderID)
		if key == "" || operation == "" {
			continue
		}
		if _, exists := out[key]; exists {
			continue
		}
		out[key] = analysisOrderMeta{Operation: operation, OperationSource: "monitor"}
	}
	return out
}

func analysisRecordInstID(exchange string, rec storage.OrderRecord) string {
	switch trading.NormalizeExchange(exchange) {
	case trading.ExchangeBinance:
		if symbol, ok := deriveBinanceAnalysisSymbol(rec.Result.InstID, rec.Coinpair, rec.Ticker); ok {
			return symbol
		}
	case trading.ExchangeOKX:
		candidates := []string{rec.Result.InstID, rec.Coinpair, rec.Ticker}
		for _, candidate := range candidates {
			instID := strings.ToUpper(strings.TrimSpace(candidate))
			if strings.Contains(instID, "-USDT-SWAP") {
				return instID
			}
		}
	}
	return ""
}

func analysisRecordAPIIDs(rec storage.OrderRecord) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	add(rec.Result.APIID)
	add(rec.APIID)
	if rec.Result.APIID == "" && rec.APIID == "" {
		add("default")
	}
	return out
}

func analysisOrderKey(exchange, apiID, instID, ordID string) string {
	exchange = trading.NormalizeExchange(exchange)
	apiID = strings.TrimSpace(apiID)
	instID = strings.ToUpper(strings.TrimSpace(instID))
	ordID = strings.TrimSpace(ordID)
	if exchange == "" || instID == "" || ordID == "" {
		return ""
	}
	return exchange + "|" + apiID + "|" + instID + "|" + ordID
}

func splitAnalysisOrderIDs(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == ',' || r == ';' || r == ' '
	})
	out := []string{}
	seen := map[string]bool{}
	for _, field := range fields {
		id := strings.TrimSpace(field)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func analysisTradeMargin(cfg config.Config, trade analysisTrade) (string, bool) {
	price, priceOK := parsePositiveFloat(trade.FillPx)
	size, sizeOK := parsePositiveFloat(trade.FillSz)
	if !priceOK || !sizeOK || trade.Leverage <= 0 {
		return "", false
	}
	notional := price * size
	if trading.NormalizeExchange(trade.Exchange) == trading.ExchangeOKX {
		ctVal := analysisOKXCtVal(cfg, trade.InstID)
		if ctVal <= 0 {
			return "", false
		}
		notional *= ctVal
	}
	margin := notional / float64(trade.Leverage)
	if margin <= 0 || math.IsNaN(margin) || math.IsInf(margin, 0) {
		return "", false
	}
	return trading.NormalizeFloat(margin), true
}

func analysisDisplayPrecisionsFromOKXInstruments(instruments []okx.Instrument) map[string]symbolDisplayPrecision {
	out := make(map[string]symbolDisplayPrecision, len(instruments))
	for _, instrument := range instruments {
		instID := strings.ToUpper(strings.TrimSpace(instrument.InstID))
		if instID == "" {
			continue
		}
		out[instID] = analysisDisplayPrecision(precisionFromOKXInstrument(instrument))
	}
	return out
}

func analysisGateContractMetaFromContracts(contracts []gate.Contract) map[string]analysisGateContractMeta {
	out := make(map[string]analysisGateContractMeta, len(contracts))
	for _, contract := range contracts {
		name := strings.ToUpper(strings.TrimSpace(contract.Name))
		if name == "" {
			continue
		}
		multiplier, _ := parsePositiveFloat(contract.QuantoMultiplier)
		out[name] = analysisGateContractMeta{
			Precision:          analysisDisplayPrecision(analysisGatePricePrecision(contract.OrderPriceRound)),
			ContractMultiplier: multiplier,
		}
	}
	return out
}

func analysisGatePricePrecision(orderPriceRound string) symbolDisplayPrecision {
	return symbolDisplayPrecision{PricePrecision: boundedPrecision(decimalPlacesForDisplay(orderPriceRound))}
}

func analysisDisplayPrecision(precision symbolDisplayPrecision) symbolDisplayPrecision {
	precision.PricePrecision = analysisMinimumPricePrecision(precision.PricePrecision)
	precision.QuantityPrecision = cloneIntPtr(precision.QuantityPrecision)
	return precision
}

func analysisMinimumPricePrecision(value *int) *int {
	if value == nil {
		return nil
	}
	digits := *value
	if digits < 2 {
		digits = 2
	}
	return boundedPrecision(digits)
}

func applyAnalysisPositionDisplayData(resp *analysisResponse, cfg config.Config, okxPrecisions, binancePrecisions map[string]symbolDisplayPrecision, gateContracts map[string]analysisGateContractMeta) {
	if resp == nil {
		return
	}
	apply := func(position *analysisPositionTrade) {
		exchange := trading.NormalizeExchange(position.Exchange)
		var precision symbolDisplayPrecision
		var found bool
		switch exchange {
		case trading.ExchangeOKX:
			precision, found = okxPrecisions[strings.ToUpper(strings.TrimSpace(position.InstID))]
		case trading.ExchangeBinance:
			precision, found = binancePrecisions[strings.ToUpper(strings.TrimSpace(position.InstID))]
		case trading.ExchangeGate:
			if meta, ok := gateContracts[strings.ToUpper(strings.TrimSpace(position.InstID))]; ok {
				precision, found = meta.Precision, true
			}
		}
		if found {
			position.PricePrecision = cloneIntPtr(precision.PricePrecision)
			position.QuantityPrecision = cloneIntPtr(precision.QuantityPrecision)
		}
		if position.Leverage <= 0 && cfg.Trading.Leverage > 0 {
			position.Leverage = cfg.Trading.Leverage
		}
		if strings.TrimSpace(position.Margin) == "" && position.Leverage > 0 {
			if qty, qtyOK := parsePositiveFloat(position.Qty); qtyOK {
				if entry, entryOK := parsePositiveFloat(position.EntryPx); entryOK {
					multiplier := 1.0
					switch exchange {
					case trading.ExchangeOKX:
						if ctVal := analysisOKXCtVal(cfg, position.InstID); ctVal > 0 {
							multiplier = ctVal
						}
					case trading.ExchangeGate:
						if meta, ok := gateContracts[strings.ToUpper(strings.TrimSpace(position.InstID))]; ok && meta.ContractMultiplier > 0 {
							multiplier = meta.ContractMultiplier
						}
					}
					margin := qty * entry * multiplier / float64(position.Leverage)
					if margin > 0 && !math.IsNaN(margin) && !math.IsInf(margin, 0) {
						position.Margin = trading.NormalizeFloat(margin)
					}
				}
			}
		}
	}
	for i := range resp.PositionTrades {
		apply(&resp.PositionTrades[i])
	}
	for i := range resp.OpenPositionTrades {
		apply(&resp.OpenPositionTrades[i])
	}
}

func analysisOKXCtVal(cfg config.Config, instID string) float64 {
	instID = strings.ToUpper(strings.TrimSpace(instID))
	for _, sym := range cfg.Symbols {
		if strings.ToUpper(strings.TrimSpace(sym.InstID)) == instID && sym.CtVal > 0 {
			return sym.CtVal
		}
	}
	return 0
}

// analysisConfigWithOKXCtVals preserves configured symbols and adds the current
// OKX contract values for historical fills whose symbols are no longer in the
// bot configuration. The returned config owns a copied Symbols map.
func analysisConfigWithOKXCtVals(cfg config.Config, instruments []okx.Instrument) config.Config {
	if len(instruments) == 0 {
		return cfg
	}
	cloned := make(map[string]config.SymbolConfig, len(cfg.Symbols)+len(instruments))
	byInstID := make(map[string]string, len(cfg.Symbols))
	for key, sym := range cfg.Symbols {
		cloned[key] = sym
		instID := strings.ToUpper(strings.TrimSpace(sym.InstID))
		if instID != "" {
			byInstID[instID] = key
		}
	}
	for _, instrument := range instruments {
		instID := strings.ToUpper(strings.TrimSpace(instrument.InstID))
		ctVal, ok := parsePositiveFloat(instrument.CtVal)
		if instID == "" || !ok {
			continue
		}
		if key, exists := byInstID[instID]; exists {
			sym := cloned[key]
			if sym.CtVal <= 0 {
				sym.CtVal = ctVal
				cloned[key] = sym
			}
			continue
		}
		cloned["analysis:"+instID] = config.SymbolConfig{InstID: instID, CtVal: ctVal}
	}
	cfg.Symbols = cloned
	return cfg
}

func analysisTradeNetPnL(trade analysisTrade) string {
	total := 0.0
	ok := false
	if pnl, parsed := parseAnyFloat(trade.FillPnl); parsed {
		total += pnl
		ok = true
	}
	if fee, parsed := parseAnyFloat(trade.Fee); parsed && (trade.FeeCcy == "" || strings.EqualFold(trade.FeeCcy, "USDT")) {
		total += fee
		ok = true
	}
	if funding, parsed := parseAnyFloat(trade.FundingFee); parsed {
		total += funding
		ok = true
	}
	if !ok {
		return ""
	}
	return trading.NormalizeFloat(total)
}

func normalizeAnalysisPositionEffect(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case trading.PositionEffectOpen, "entry", "enter":
		return trading.PositionEffectOpen
	case trading.PositionEffectClose, "exit", "reduce", "tp", "sl", "take_profit", "stop_loss":
		return trading.PositionEffectClose
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func normalizeAnalysisPositionSide(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case trading.PositionSideLong:
		return trading.PositionSideLong
	case trading.PositionSideShort:
		return trading.PositionSideShort
	case "both", "net":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func analysisOpeningSideFromTradeSide(side string) string {
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "buy":
		return trading.PositionSideLong
	case "sell":
		return trading.PositionSideShort
	default:
		return ""
	}
}

func analysisClosingSideFromTradeSide(side string) string {
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "buy":
		return trading.PositionSideShort
	case "sell":
		return trading.PositionSideLong
	default:
		return ""
	}
}

func analysisGammaDirection(sourceAction, positionSide string) string {
	source := normalizeAnalysisPositionSide(sourceAction)
	actual := normalizeAnalysisPositionSide(positionSide)
	if source == "" || actual == "" {
		return ""
	}
	if source == actual {
		return "forward"
	}
	if (source == trading.PositionSideLong || source == trading.PositionSideShort) &&
		(actual == trading.PositionSideLong || actual == trading.PositionSideShort) {
		return "reverse"
	}
	return ""
}

type analysisOpenLot struct {
	exchange          string
	apiID             string
	instID            string
	side              string
	gammaDirection    string
	strategy          string
	entryGroupKey     string
	entryTime         time.Time
	entryTS           int64
	entryPx           float64
	qty               float64
	remaining         float64
	feeRemaining      float64
	turnoverRemaining float64
	ordID             string
	entryOperation    string
	entrySource       string
	leverage          int
	fillCount         int
}

type analysisPositionTradeAccumulator struct {
	Exchange       string
	APIID          string
	InstID         string
	Side           string
	GammaDirection string
	Strategy       string
	EntryOperation string
	EntrySource    string
	ExitOperation  string
	ExitSourceMeta string
	ExitSource     string
	EntryTime      time.Time
	EntryTS        int64
	ExitTime       time.Time
	ExitTS         int64
	EntryPxQty     float64
	ExitPxQty      float64
	Qty            float64
	Margin         float64
	Leverage       int
	RealizedPnL    float64
	Fee            float64
	NetPnL         float64
	Turnover       float64
	EntryOrdID     string
	ExitOrdIDs     []string
	seenExitOrdIDs map[string]bool
	seenCloseFills map[string]bool
	EntryFillCount int
	CloseFillCount int
	Remaining      float64
}

func buildAnalysisPositionTrades(cfg config.Config, trades []analysisTrade, closeSince time.Time) []analysisPositionTrade {
	closed, _ := buildAnalysisPositionTradesWithOpen(cfg, trades, closeSince)
	return closed
}

func buildAnalysisPositionTradesWithOpen(cfg config.Config, trades []analysisTrade, closeSince time.Time) ([]analysisPositionTrade, []analysisPositionTrade) {
	if len(trades) == 0 {
		return []analysisPositionTrade{}, []analysisPositionTrade{}
	}
	ordered := append([]analysisTrade(nil), trades...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].FillTS == ordered[j].FillTS {
			return ordered[i].TradeID < ordered[j].TradeID
		}
		return ordered[i].FillTS < ordered[j].FillTS
	})
	books := map[string][]*analysisOpenLot{}
	pending := map[string]*analysisPositionTradeAccumulator{}
	out := []analysisPositionTrade{}
	for _, trade := range ordered {
		qty, qtyOK := parsePositiveFloat(trade.FillSz)
		price, priceOK := parsePositiveFloat(trade.FillPx)
		if !qtyOK || !priceOK {
			continue
		}
		trade.PosSide = normalizeAnalysisPositionSide(trade.PosSide)
		trade.PositionEffect = normalizeAnalysisPositionEffect(trade.PositionEffect)
		switch trade.PositionEffect {
		case trading.PositionEffectOpen:
			positionSide := trade.PosSide
			if positionSide == "" {
				positionSide = analysisOpeningSideFromTradeSide(trade.Side)
			}
			addAnalysisOpenLot(cfg, books, pending, trade, positionSide, qty, price)
		case trading.PositionEffectClose:
			positionSide := trade.PosSide
			if positionSide == "" {
				positionSide = analysisClosingSideFromTradeSide(trade.Side)
			}
			closeAnalysisOpenLots(cfg, books, pending, trade, positionSide, qty, price, closeSince, &out)
		default:
			applyAnalysisTradeByPositionSide(cfg, books, pending, trade, qty, price, closeSince, &out)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ExitTS == out[j].ExitTS {
			if out[i].Exchange == out[j].Exchange {
				return out[i].InstID < out[j].InstID
			}
			return out[i].Exchange < out[j].Exchange
		}
		return out[i].ExitTS > out[j].ExitTS
	})
	return out, buildOpenAnalysisPositionTrades(books)
}

type analysisOpenPositionAccumulator struct {
	exchange       string
	apiID          string
	instID         string
	side           string
	gammaDirection string
	strategy       string
	entryTime      time.Time
	entryTS        int64
	entryPxQty     float64
	qty            float64
	margin         float64
	fee            float64
	turnover       float64
	entryOrdID     string
	entryOperation string
	entrySource    string
	leverage       int
	fillCount      int
}

func buildOpenAnalysisPositionTrades(books map[string][]*analysisOpenLot) []analysisPositionTrade {
	groups := map[string]*analysisOpenPositionAccumulator{}
	for _, lots := range books {
		for _, lot := range lots {
			if lot == nil || lot.remaining <= positionEntrySizeEpsilon || strings.TrimSpace(lot.entryGroupKey) == "" {
				continue
			}
			acc := groups[lot.entryGroupKey]
			if acc == nil {
				acc = &analysisOpenPositionAccumulator{
					exchange:       lot.exchange,
					apiID:          lot.apiID,
					instID:         lot.instID,
					side:           lot.side,
					gammaDirection: lot.gammaDirection,
					strategy:       lot.strategy,
					entryOperation: lot.entryOperation,
					entrySource:    lot.entrySource,
					entryTime:      lot.entryTime,
					entryTS:        lot.entryTS,
					entryOrdID:     lot.ordID,
					leverage:       lot.leverage,
				}
				groups[lot.entryGroupKey] = acc
			}
			if acc.entryTime.IsZero() || (!lot.entryTime.IsZero() && lot.entryTime.Before(acc.entryTime)) {
				acc.entryTime = lot.entryTime
				acc.entryTS = lot.entryTS
			}
			if acc.leverage <= 0 && lot.leverage > 0 {
				acc.leverage = lot.leverage
			}
			if acc.gammaDirection == "" {
				acc.gammaDirection = lot.gammaDirection
			}
			mergeAnalysisStrategy(&acc.strategy, lot.strategy)
			mergeAnalysisOperation(&acc.entryOperation, lot.entryOperation)
			mergeAnalysisSource(&acc.entrySource, lot.entrySource)
			acc.entryPxQty += lot.entryPx * lot.remaining
			acc.qty += lot.remaining
			acc.margin += analysisPositionMarginValue(lot.turnoverRemaining, lot.leverage)
			acc.fee += lot.feeRemaining
			acc.turnover += lot.turnoverRemaining
			acc.fillCount += maxInt(1, lot.fillCount)
		}
	}
	rows := make([]analysisPositionTrade, 0, len(groups))
	for _, acc := range groups {
		if acc == nil || acc.qty <= positionEntrySizeEpsilon {
			continue
		}
		entryPx := ""
		if acc.entryPxQty > 0 {
			entryPx = trading.NormalizeFloat(acc.entryPxQty / acc.qty)
		}
		margin := ""
		if acc.margin > 0 {
			margin = trading.NormalizeFloat(acc.margin)
		}
		fee := ""
		if acc.fee != 0 {
			fee = trading.NormalizeFloat(acc.fee)
		}
		turnover := ""
		if acc.turnover > 0 {
			turnover = trading.NormalizeFloat(acc.turnover)
		}
		rows = append(rows, analysisPositionTrade{
			Exchange:             acc.exchange,
			APIID:                acc.apiID,
			InstID:               acc.instID,
			Side:                 acc.side,
			EntryTime:            acc.entryTime,
			EntryTS:              acc.entryTS,
			EntryPx:              entryPx,
			Qty:                  trading.NormalizeFloat(acc.qty),
			Margin:               margin,
			Leverage:             acc.leverage,
			Fee:                  fee,
			FeeCcy:               "USDT",
			Turnover:             turnover,
			GammaDirection:       acc.gammaDirection,
			Strategy:             acc.strategy,
			EntryOperation:       acc.entryOperation,
			EntryOperationSource: acc.entrySource,
			EntryOrdID:           acc.entryOrdID,
			FillCount:            maxInt(1, acc.fillCount),
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].EntryTS == rows[j].EntryTS {
			if rows[i].Exchange == rows[j].Exchange {
				return rows[i].InstID < rows[j].InstID
			}
			return rows[i].Exchange < rows[j].Exchange
		}
		return rows[i].EntryTS > rows[j].EntryTS
	})
	return rows
}

func applyAnalysisTradeByPositionSide(cfg config.Config, books map[string][]*analysisOpenLot, pending map[string]*analysisPositionTradeAccumulator, trade analysisTrade, qty, price float64, closeSince time.Time, out *[]analysisPositionTrade) {
	switch trade.PosSide {
	case trading.PositionSideLong:
		if strings.EqualFold(trade.Side, "sell") {
			closeAnalysisOpenLots(cfg, books, pending, trade, trading.PositionSideLong, qty, price, closeSince, out)
			return
		}
		addAnalysisOpenLot(cfg, books, pending, trade, trading.PositionSideLong, qty, price)
	case trading.PositionSideShort:
		if strings.EqualFold(trade.Side, "buy") {
			closeAnalysisOpenLots(cfg, books, pending, trade, trading.PositionSideShort, qty, price, closeSince, out)
			return
		}
		addAnalysisOpenLot(cfg, books, pending, trade, trading.PositionSideShort, qty, price)
	default:
		applyAnalysisNetTrade(cfg, books, pending, trade, qty, price, closeSince, out)
	}
}

func applyAnalysisNetTrade(cfg config.Config, books map[string][]*analysisOpenLot, pending map[string]*analysisPositionTradeAccumulator, trade analysisTrade, qty, price float64, closeSince time.Time, out *[]analysisPositionTrade) {
	switch strings.ToLower(strings.TrimSpace(trade.Side)) {
	case "buy":
		remaining := closeAnalysisOpenLots(cfg, books, pending, trade, trading.PositionSideShort, qty, price, closeSince, out)
		if remaining > positionEntrySizeEpsilon {
			addAnalysisOpenLot(cfg, books, pending, trade, trading.PositionSideLong, remaining, price)
		}
	case "sell":
		remaining := closeAnalysisOpenLots(cfg, books, pending, trade, trading.PositionSideLong, qty, price, closeSince, out)
		if remaining > positionEntrySizeEpsilon {
			addAnalysisOpenLot(cfg, books, pending, trade, trading.PositionSideShort, remaining, price)
		}
	}
}

func addAnalysisOpenLot(cfg config.Config, books map[string][]*analysisOpenLot, pending map[string]*analysisPositionTradeAccumulator, trade analysisTrade, positionSide string, qty, price float64) {
	positionSide = normalizeAnalysisPositionSide(positionSide)
	if positionSide == "" || qty <= 0 {
		return
	}
	fee := analysisTradeUSDTFeeValue(trade)
	turnover := analysisTradeTurnoverValue(cfg, trade)
	totalQty := analysisTradeSizeValue(trade)
	if totalQty > 0 && math.Abs(qty-totalQty) > positionEntrySizeEpsilon {
		ratio := qty / totalQty
		fee *= ratio
		turnover *= ratio
	}
	key := analysisPositionBookKey(trade.Exchange, trade.APIID, trade.InstID, positionSide)
	entryGroupKey := analysisPositionEntryGroupKey(trade, positionSide)
	ensureAnalysisPositionAccumulator(pending, entryGroupKey, trade, positionSide, qty)
	books[key] = append(books[key], &analysisOpenLot{
		exchange:          trading.NormalizeExchange(trade.Exchange),
		apiID:             strings.TrimSpace(trade.APIID),
		instID:            strings.ToUpper(strings.TrimSpace(trade.InstID)),
		side:              positionSide,
		entryGroupKey:     entryGroupKey,
		entryTime:         trade.FillTime,
		entryTS:           trade.FillTS,
		entryPx:           price,
		qty:               qty,
		remaining:         qty,
		feeRemaining:      fee,
		turnoverRemaining: turnover,
		ordID:             strings.TrimSpace(trade.OrdID),
		leverage:          trade.Leverage,
		fillCount:         maxInt(1, trade.FillCount),
		gammaDirection:    analysisGammaDirection(trade.SourceAction, positionSide),
		strategy:          strings.ToLower(strings.TrimSpace(trade.Strategy)),
		entryOperation:    analysisPositionOperation(trade, trading.PositionEffectOpen),
		entrySource:       analysisPositionOperationSource(trade),
	})
}

func closeAnalysisOpenLots(cfg config.Config, books map[string][]*analysisOpenLot, pending map[string]*analysisPositionTradeAccumulator, trade analysisTrade, positionSide string, closeQty, exitPx float64, closeSince time.Time, out *[]analysisPositionTrade) float64 {
	positionSide = normalizeAnalysisPositionSide(positionSide)
	if positionSide == "" || closeQty <= 0 {
		return closeQty
	}
	key := analysisPositionBookKey(trade.Exchange, trade.APIID, trade.InstID, positionSide)
	lots := books[key]
	if len(lots) == 0 {
		return closeQty
	}
	closeFee := analysisTradeUSDTFeeValue(trade)
	closePnL := parseFloat(trade.FillPnl)
	closeTurnover := analysisTradeTurnoverValue(cfg, trade)
	remainingCloseQty := closeQty
	for remainingCloseQty > positionEntrySizeEpsilon && len(lots) > 0 {
		lot := lots[0]
		if lot.remaining <= positionEntrySizeEpsilon {
			lots = lots[1:]
			continue
		}
		matchedQty := math.Min(remainingCloseQty, lot.remaining)
		lotRatio := matchedQty / lot.remaining
		closeRatio := matchedQty / closeQty
		entryFee := lot.feeRemaining * lotRatio
		entryTurnover := lot.turnoverRemaining * lotRatio
		realizedPnL := closePnL * closeRatio
		if trading.NormalizeExchange(trade.Exchange) == trading.ExchangeBinance {
			if pricePnL, ok := binanceAnalysisPricePnL(lot.side, lot.entryPx, exitPx, matchedQty); ok {
				// Binance USDⓈ-M symbols used by analysis are linear contracts. The
				// exchange's realizedPnl can be a synthetic value for ADL fills;
				// once the execution price is repaired, derive P&L from the matched
				// entry and exit prices instead of carrying that placeholder value.
				realizedPnL = pricePnL
			}
		}
		matchedCloseFee := closeFee * closeRatio
		matchedCloseTurnover := closeTurnover * closeRatio
		totalFee := entryFee + matchedCloseFee
		totalTurnover := entryTurnover + matchedCloseTurnover
		netPnL := realizedPnL + totalFee
		applyAnalysisPositionCloseMatch(pending, lot, trade, matchedQty, exitPx, entryTurnover, realizedPnL, totalFee, netPnL, totalTurnover)
		lot.remaining -= matchedQty
		lot.feeRemaining -= entryFee
		lot.turnoverRemaining -= entryTurnover
		remainingCloseQty -= matchedQty
		finalizeAnalysisPositionAccumulator(cfg, pending, lot.entryGroupKey, closeSince, out)
		if lot.remaining <= positionEntrySizeEpsilon {
			lots = lots[1:]
		}
	}
	books[key] = lots
	return remainingCloseQty
}

func binanceAnalysisPricePnL(positionSide string, entryPx, exitPx, qty float64) (float64, bool) {
	if entryPx <= 0 || exitPx <= 0 || qty <= 0 {
		return 0, false
	}
	switch normalizeAnalysisPositionSide(positionSide) {
	case trading.PositionSideLong:
		return (exitPx - entryPx) * qty, true
	case trading.PositionSideShort:
		return (entryPx - exitPx) * qty, true
	default:
		return 0, false
	}
}

func ensureAnalysisPositionAccumulator(pending map[string]*analysisPositionTradeAccumulator, entryGroupKey string, trade analysisTrade, positionSide string, qty float64) *analysisPositionTradeAccumulator {
	if pending == nil || entryGroupKey == "" || qty <= 0 {
		return nil
	}
	acc := pending[entryGroupKey]
	if acc == nil {
		acc = &analysisPositionTradeAccumulator{
			Exchange:       trading.NormalizeExchange(trade.Exchange),
			APIID:          strings.TrimSpace(trade.APIID),
			InstID:         strings.ToUpper(strings.TrimSpace(trade.InstID)),
			Side:           normalizeAnalysisPositionSide(positionSide),
			GammaDirection: analysisGammaDirection(trade.SourceAction, positionSide),
			Strategy:       strings.ToLower(strings.TrimSpace(trade.Strategy)),
			EntryTime:      trade.FillTime,
			EntryTS:        trade.FillTS,
			Leverage:       trade.Leverage,
			EntryOrdID:     strings.TrimSpace(trade.OrdID),
			EntryOperation: analysisPositionOperation(trade, trading.PositionEffectOpen),
			EntrySource:    analysisPositionOperationSource(trade),
			seenExitOrdIDs: map[string]bool{},
			seenCloseFills: map[string]bool{},
		}
		pending[entryGroupKey] = acc
	}
	if acc.EntryTime.IsZero() || (trade.FillTS > 0 && (acc.EntryTS <= 0 || trade.FillTS < acc.EntryTS)) {
		acc.EntryTime = trade.FillTime
		acc.EntryTS = trade.FillTS
	}
	if acc.Leverage <= 0 && trade.Leverage > 0 {
		acc.Leverage = trade.Leverage
	}
	if acc.GammaDirection == "" {
		acc.GammaDirection = analysisGammaDirection(trade.SourceAction, positionSide)
	}
	mergeAnalysisStrategy(&acc.Strategy, trade.Strategy)
	mergeAnalysisOperation(&acc.EntryOperation, analysisPositionOperation(trade, trading.PositionEffectOpen))
	mergeAnalysisSource(&acc.EntrySource, analysisPositionOperationSource(trade))
	acc.Remaining += qty
	acc.EntryFillCount += maxInt(1, trade.FillCount)
	return acc
}

func applyAnalysisPositionCloseMatch(pending map[string]*analysisPositionTradeAccumulator, lot *analysisOpenLot, trade analysisTrade, matchedQty, exitPx, entryTurnover, realizedPnL, totalFee, netPnL, totalTurnover float64) {
	if pending == nil || lot == nil || lot.entryGroupKey == "" || matchedQty <= 0 {
		return
	}
	acc := pending[lot.entryGroupKey]
	if acc == nil {
		acc = &analysisPositionTradeAccumulator{
			Exchange:       lot.exchange,
			APIID:          lot.apiID,
			InstID:         lot.instID,
			Side:           lot.side,
			GammaDirection: lot.gammaDirection,
			Strategy:       lot.strategy,
			EntryTime:      lot.entryTime,
			EntryTS:        lot.entryTS,
			Leverage:       lot.leverage,
			EntryOrdID:     lot.ordID,
			seenExitOrdIDs: map[string]bool{},
			seenCloseFills: map[string]bool{},
			EntryFillCount: maxInt(1, lot.fillCount),
			Remaining:      lot.remaining,
			EntryOperation: lot.entryOperation,
			EntrySource:    lot.entrySource,
		}
		pending[lot.entryGroupKey] = acc
	}
	if acc.EntryTime.IsZero() || (lot.entryTS > 0 && (acc.EntryTS <= 0 || lot.entryTS < acc.EntryTS)) {
		acc.EntryTime = lot.entryTime
		acc.EntryTS = lot.entryTS
	}
	if acc.Leverage <= 0 && lot.leverage > 0 {
		acc.Leverage = lot.leverage
	}
	mergeAnalysisOperation(&acc.EntryOperation, lot.entryOperation)
	mergeAnalysisSource(&acc.EntrySource, lot.entrySource)
	mergeAnalysisOperation(&acc.ExitOperation, analysisPositionOperation(trade, trading.PositionEffectClose))
	mergeAnalysisSource(&acc.ExitSourceMeta, analysisPositionOperationSource(trade))
	mergeAnalysisExitSource(&acc.ExitSource, analysisExitSource(trade))
	acc.Qty += matchedQty
	acc.EntryPxQty += lot.entryPx * matchedQty
	acc.ExitPxQty += exitPx * matchedQty
	acc.Margin += analysisPositionMarginValue(entryTurnover, lot.leverage)
	acc.RealizedPnL += realizedPnL
	acc.Fee += totalFee
	acc.NetPnL += netPnL
	acc.Turnover += totalTurnover
	if acc.ExitTime.IsZero() || trade.FillTS >= acc.ExitTS {
		acc.ExitTime = trade.FillTime
		acc.ExitTS = trade.FillTS
	}
	analysisAddExitOrdIDs(acc, trade.OrdID)
	closeFillKey := analysisPositionCloseFillKey(trade)
	if closeFillKey != "" && !acc.seenCloseFills[closeFillKey] {
		acc.seenCloseFills[closeFillKey] = true
		acc.CloseFillCount += maxInt(1, trade.FillCount)
	}
	acc.Remaining -= matchedQty
	if acc.Remaining < positionEntrySizeEpsilon {
		acc.Remaining = 0
	}
}

func finalizeAnalysisPositionAccumulator(cfg config.Config, pending map[string]*analysisPositionTradeAccumulator, entryGroupKey string, closeSince time.Time, out *[]analysisPositionTrade) {
	if pending == nil || entryGroupKey == "" {
		return
	}
	acc := pending[entryGroupKey]
	if acc == nil || acc.Remaining > positionEntrySizeEpsilon {
		return
	}
	delete(pending, entryGroupKey)
	if acc.Qty <= positionEntrySizeEpsilon || acc.ExitTime.IsZero() || acc.ExitTime.Before(closeSince) {
		return
	}
	entryPx := ""
	if acc.EntryPxQty > 0 {
		entryPx = trading.NormalizeFloat(acc.EntryPxQty / acc.Qty)
	}
	exitPx := ""
	if acc.ExitPxQty > 0 {
		exitPx = trading.NormalizeFloat(acc.ExitPxQty / acc.Qty)
	}
	margin := ""
	if acc.Margin > 0 {
		margin = trading.NormalizeFloat(acc.Margin)
	}
	minHoldingViolation := analysisMinHoldingViolation(cfg, acc.EntryTime, acc.ExitTime)
	entryOperation := acc.EntryOperation
	if entryOperation == "" {
		entryOperation = "open"
	}
	entrySource := acc.EntrySource
	if entrySource == "" {
		entrySource = "exchange"
	}
	exitOperation := acc.ExitOperation
	if exitOperation == "" {
		exitOperation = "close"
	}
	exitSource := acc.ExitSourceMeta
	if exitSource == "" {
		exitSource = acc.ExitSource
	}
	if exitSource == "" {
		exitSource = "exchange"
	}
	*out = append(*out, analysisPositionTrade{
		Exchange:             acc.Exchange,
		APIID:                acc.APIID,
		InstID:               acc.InstID,
		Side:                 acc.Side,
		GammaDirection:       acc.GammaDirection,
		Strategy:             acc.Strategy,
		EntryOperation:       entryOperation,
		EntryOperationSource: entrySource,
		ExitOperation:        exitOperation,
		ExitOperationSource:  exitSource,
		ExitSource:           exitSource,
		MinHoldingViolation:  minHoldingViolation,
		EntryTime:            acc.EntryTime,
		EntryTS:              acc.EntryTS,
		ExitTime:             acc.ExitTime,
		ExitTS:               acc.ExitTS,
		EntryPx:              entryPx,
		ExitPx:               exitPx,
		Qty:                  trading.NormalizeFloat(acc.Qty),
		Margin:               margin,
		Leverage:             acc.Leverage,
		RealizedPnL:          trading.NormalizeFloat(acc.RealizedPnL),
		Fee:                  trading.NormalizeFloat(acc.Fee),
		FeeCcy:               "USDT",
		NetPnL:               trading.NormalizeFloat(acc.NetPnL),
		Turnover:             trading.NormalizeFloat(acc.Turnover),
		EntryOrdID:           acc.EntryOrdID,
		ExitOrdID:            strings.Join(acc.ExitOrdIDs, " / "),
		FillCount:            maxInt(1, acc.EntryFillCount+acc.CloseFillCount),
	})
}

func analysisPositionEntryGroupKey(trade analysisTrade, positionSide string) string {
	entryID := strings.TrimSpace(trade.OrdID)
	prefix := "order"
	if entryID == "" {
		prefix = "lot"
		entryID = strings.TrimSpace(trade.TradeID)
		if entryID == "" {
			entryID = strings.Join([]string{
				strconv.FormatInt(trade.FillTS, 10),
				strings.TrimSpace(trade.FillPx),
				strings.TrimSpace(trade.FillSz),
			}, ":")
		}
	}
	return trading.NormalizeExchange(trade.Exchange) + "|" +
		strings.TrimSpace(trade.APIID) + "|" +
		strings.ToUpper(strings.TrimSpace(trade.InstID)) + "|" +
		normalizeAnalysisPositionSide(positionSide) + "|" +
		prefix + ":" + entryID
}

func analysisPositionCloseFillKey(trade analysisTrade) string {
	return strings.Join([]string{
		strings.TrimSpace(trade.OrdID),
		strings.TrimSpace(trade.TradeID),
		strconv.FormatInt(trade.FillTS, 10),
	}, "|")
}

func analysisExitSource(trade analysisTrade) string {
	return analysisPositionOperationSource(trade)
}

func analysisPositionOperation(trade analysisTrade, positionEffect string) string {
	return normalizeAnalysisTradeOperation(trade.Operation, positionEffect)
}

func analysisPositionOperationSource(trade analysisTrade) string {
	source := normalizeAnalysisTradeSource(trade.OperationSource)
	if source != "" {
		return source
	}
	// A fill without a local order/event record is still a real exchange fill.
	// Keep it separate from TVBot automatic/manual exits instead of inheriting
	// the entry strategy and making the analysis row look like a local close.
	return "exchange"
}

func mergeAnalysisOperation(dst *string, src string) {
	if dst == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(src), "mixed") {
		*dst = "mixed"
		return
	}
	src = normalizeAnalysisTradeOperation(src, "")
	if src == "" {
		return
	}
	current := strings.ToLower(strings.TrimSpace(*dst))
	if current == "" {
		*dst = src
		return
	}
	if current != src {
		*dst = "mixed"
	}
}

func mergeAnalysisSource(dst *string, src string) {
	if dst == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(src), "mixed") {
		*dst = "mixed"
		return
	}
	src = normalizeAnalysisTradeSource(src)
	if src == "" {
		return
	}
	current := strings.ToLower(strings.TrimSpace(*dst))
	if current == "" {
		*dst = src
		return
	}
	if current != src {
		*dst = "mixed"
	}
}

func analysisMinHoldingViolation(cfg config.Config, entryTime, exitTime time.Time) bool {
	minimumHoldingMinutes := cfg.Trading.PositionMonitor.MinHoldingMinutes
	if minimumHoldingMinutes < config.MinimumAutomaticHoldingMinutes {
		minimumHoldingMinutes = config.MinimumAutomaticHoldingMinutes
	}
	return minimumHoldingMinutes > 0 && !entryTime.IsZero() && !exitTime.IsZero() &&
		exitTime.Sub(entryTime) < time.Duration(minimumHoldingMinutes)*time.Minute
}

func mergeAnalysisExitSource(dst *string, src string) {
	mergeAnalysisSource(dst, src)
}

func analysisAddExitOrdIDs(acc *analysisPositionTradeAccumulator, raw string) {
	if acc == nil {
		return
	}
	for _, ordID := range splitAnalysisOrderIDs(raw) {
		if acc.seenExitOrdIDs[ordID] {
			continue
		}
		acc.seenExitOrdIDs[ordID] = true
		acc.ExitOrdIDs = append(acc.ExitOrdIDs, ordID)
	}
}

func analysisPositionMarginValue(entryTurnover float64, leverage int) float64 {
	if entryTurnover <= 0 || leverage <= 0 {
		return 0
	}
	return entryTurnover / float64(leverage)
}

func analysisPositionMarginText(entryTurnover float64, leverage int) string {
	margin := analysisPositionMarginValue(entryTurnover, leverage)
	if margin <= 0 {
		return ""
	}
	return trading.NormalizeFloat(margin)
}

func analysisPositionBookKey(exchange, apiID, instID, positionSide string) string {
	return trading.NormalizeExchange(exchange) + "|" +
		strings.TrimSpace(apiID) + "|" +
		strings.ToUpper(strings.TrimSpace(instID)) + "|" +
		normalizeAnalysisPositionSide(positionSide)
}

func analysisTradeSizeValue(trade analysisTrade) float64 {
	size, ok := parsePositiveFloat(trade.FillSz)
	if !ok {
		return 0
	}
	return size
}

func analysisTradeUSDTFeeValue(trade analysisTrade) float64 {
	if !(strings.EqualFold(strings.TrimSpace(trade.FeeCcy), "USDT") || strings.TrimSpace(trade.FeeCcy) == "") {
		return 0
	}
	return parseFloat(trade.Fee)
}

func analysisTradeTurnoverValue(cfg config.Config, trade analysisTrade) float64 {
	if trading.NormalizeExchange(trade.Exchange) == trading.ExchangeGate {
		if turnover, ok := parsePositiveFloat(trade.Turnover); ok {
			return turnover
		}
	}
	price, priceOK := parsePositiveFloat(trade.FillPx)
	size, sizeOK := parsePositiveFloat(trade.FillSz)
	if !priceOK || !sizeOK {
		return 0
	}
	notional := price * size
	if trading.NormalizeExchange(trade.Exchange) == trading.ExchangeOKX {
		ctVal := analysisOKXCtVal(cfg, trade.InstID)
		if ctVal <= 0 {
			return 0
		}
		notional *= ctVal
	}
	if notional <= 0 || math.IsNaN(notional) || math.IsInf(notional, 0) {
		return 0
	}
	return notional
}

func parseAnyFloat(v string) (float64, bool) {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return parsed, err == nil
}

func parsePositiveFloat(v string) (float64, bool) {
	parsed, ok := parseAnyFloat(v)
	return parsed, ok && parsed > 0
}

func (s *Server) analysisFromStore(cfg config.Config, apiID, binanceAPIID, gateAPIID, envName string, priceDays, pnlMinutes int, now time.Time, source analysisSourceStatus, binanceTrades, gateTrades []analysisTrade, gatePositions []analysisPositionTrade) (analysisResponse, error) {
	priceLimit := priceDays * 24
	balanceLimit := priceDays*24*60 + 1
	priceSince := now.AddDate(0, 0, -priceDays)
	pnlMinutes = normalizeAnalysisPNLMinutes(pnlMinutes)
	pnlDays := analysisPNLDaysForMinutes(pnlMinutes)
	pnlSince := analysisPNLSince(now, pnlMinutes)
	positionSince := analysisPositionSince(now, pnlMinutes)
	candles, err := s.Orders.ListMarketCandles(analysisPriceInstID, analysisPriceBar, priceSince, priceLimit)
	if err != nil {
		return analysisResponse{}, err
	}
	points := make([]analysisPricePoint, 0, len(candles))
	for _, candle := range candles {
		points = append(points, analysisPricePoint{
			Time:    time.UnixMilli(candle.TS).UTC(),
			TS:      candle.TS,
			Open:    candle.Open,
			High:    candle.High,
			Low:     candle.Low,
			Close:   candle.Close,
			Confirm: candle.Confirm,
		})
	}
	snapshots, err := s.Orders.ListExchangeUSDTBalanceSnapshots(trading.ExchangeOKX, apiID, envName, priceSince, balanceLimit)
	if err != nil {
		return analysisResponse{}, err
	}
	balancePoints := balancePointsFromSnapshots(snapshots)
	fills, err := s.Orders.ListOKXFills(apiID, positionSince)
	if err != nil {
		return analysisResponse{}, err
	}
	s.correctBinanceAnalysisADLPrices(binanceAPIID, envName, binanceTrades)
	trades := make([]analysisTrade, 0, len(fills)+len(binanceTrades)+len(gateTrades))
	for _, fill := range fills {
		trade, ok := analysisTradeFromOKXFill(fill)
		if ok {
			trades = append(trades, trade)
		}
	}
	trades = append(trades, binanceTrades...)
	positionTradesInput := append([]analysisTrade(nil), trades...)
	trades = append(trades, gateTrades...)
	rawTrades := append([]analysisTrade(nil), trades...)
	trades = aggregateAnalysisTrades(trades)
	records := s.Orders.List(10000)
	events := s.analysisTradeMonitorEvents()
	enrichAnalysisTradesWithEvents(cfg, trades, records, events)
	enrichAnalysisTradesWithEvents(cfg, rawTrades, records, events)
	enrichAnalysisTradesWithEvents(cfg, positionTradesInput, records, events)
	enrichAnalysisTradesWithEvents(cfg, gateTrades, records, events)
	applyGatePositionStrategies(gatePositions, gateTrades)
	sortAnalysisTrades(trades)
	positionTrades, openPositionTrades := buildAnalysisPositionTradesWithOpen(cfg, positionTradesInput, pnlSince)
	_, gateOpenPositionTrades := buildAnalysisPositionTradesWithOpen(cfg, gateTrades, pnlSince)
	openPositionTrades = append(openPositionTrades, gateOpenPositionTrades...)
	positionTrades = append(positionTrades, gatePositions...)
	positionGammaTrades := append(append([]analysisTrade(nil), positionTradesInput...), gateTrades...)
	enrichAnalysisPositionTradesWithGamma(positionTrades, positionGammaTrades)
	enrichAnalysisPositionTradesWithGamma(openPositionTrades, positionGammaTrades)
	sortAnalysisPositionTrades(positionTrades)
	summary, exchangeSummaries, symbols := computeStats(cfg, positionTrades, trades, pnlSince)
	return analysisResponse{
		OK:           true,
		APIID:        apiID,
		BinanceAPIID: binanceAPIID,
		GateAPIID:    gateAPIID,
		Env:          envName,
		PriceDays:    priceDays,
		PNLDays:      pnlDays,
		PNLMinutes:   pnlMinutes,
		PriceInstID:  analysisPriceInstID,
		PriceBar:     analysisPriceBar,
		RefreshedAt:  now.UTC(),
		Cache: analysisCacheStatus{
			Hit:      false,
			Stale:    false,
			CacheKey: analysisCacheKey(apiID, binanceAPIID, envName, priceDays, pnlMinutes, gateAPIID),
		},
		Source:             source,
		PricePoints:        points,
		BalancePoints:      balancePoints,
		Summary:            summary,
		ExchangeSummaries:  exchangeSummaries,
		Symbols:            symbols,
		Trades:             trades,
		RawTrades:          rawTrades,
		PositionTrades:     positionTrades,
		OpenPositionTrades: openPositionTrades,
	}, nil
}

func (s *Server) analysisFromExternalData(cfg config.Config, apiID, binanceAPIID, gateAPIID, envName string, priceDays, pnlMinutes int, now time.Time, source analysisSourceStatus, balancePoints []analysisBalancePoint, binanceTrades, gateTrades []analysisTrade, gatePositions []analysisPositionTrade) analysisResponse {
	pnlMinutes = normalizeAnalysisPNLMinutes(pnlMinutes)
	pnlDays := analysisPNLDaysForMinutes(pnlMinutes)
	pnlSince := analysisPNLSince(now, pnlMinutes)
	s.correctBinanceAnalysisADLPrices(binanceAPIID, envName, binanceTrades)
	trades := make([]analysisTrade, 0, len(binanceTrades)+len(gateTrades))
	trades = append(trades, binanceTrades...)
	trades = append(trades, gateTrades...)
	rawTrades := append([]analysisTrade(nil), trades...)
	trades = aggregateAnalysisTrades(trades)
	positionTradesInput := append([]analysisTrade(nil), binanceTrades...)
	records := s.Orders.List(10000)
	events := s.analysisTradeMonitorEvents()
	enrichAnalysisTradesWithEvents(cfg, trades, records, events)
	enrichAnalysisTradesWithEvents(cfg, rawTrades, records, events)
	enrichAnalysisTradesWithEvents(cfg, positionTradesInput, records, events)
	enrichAnalysisTradesWithEvents(cfg, gateTrades, records, events)
	applyGatePositionStrategies(gatePositions, gateTrades)
	sortAnalysisTrades(trades)
	positionTrades, openPositionTrades := buildAnalysisPositionTradesWithOpen(cfg, positionTradesInput, pnlSince)
	_, gateOpenPositionTrades := buildAnalysisPositionTradesWithOpen(cfg, gateTrades, pnlSince)
	openPositionTrades = append(openPositionTrades, gateOpenPositionTrades...)
	positionTrades = append(positionTrades, gatePositions...)
	positionGammaTrades := append(append([]analysisTrade(nil), positionTradesInput...), gateTrades...)
	enrichAnalysisPositionTradesWithGamma(positionTrades, positionGammaTrades)
	enrichAnalysisPositionTradesWithGamma(openPositionTrades, positionGammaTrades)
	sortAnalysisPositionTrades(positionTrades)
	summary, exchangeSummaries, symbols := computeStats(cfg, positionTrades, trades, pnlSince)
	return analysisResponse{
		OK:                 true,
		APIID:              apiID,
		BinanceAPIID:       binanceAPIID,
		GateAPIID:          gateAPIID,
		Env:                envName,
		PriceDays:          priceDays,
		PNLDays:            pnlDays,
		PNLMinutes:         pnlMinutes,
		PriceInstID:        analysisPriceInstID,
		PriceBar:           analysisPriceBar,
		RefreshedAt:        now.UTC(),
		Source:             source,
		BalancePoints:      balancePoints,
		Summary:            summary,
		ExchangeSummaries:  exchangeSummaries,
		Symbols:            symbols,
		Trades:             trades,
		RawTrades:          rawTrades,
		PositionTrades:     positionTrades,
		OpenPositionTrades: openPositionTrades,
	}
}

func (s *Server) balanceOverviewForOKX(ctx context.Context, cfg config.Config, envName, requestedAPIID string, minutes int, now time.Time) exchangeBalanceOverview {
	out := exchangeBalanceOverview{Exchange: trading.ExchangeOKX, Label: "OKX", Env: envName, Status: "not_configured", RefreshedAt: now.UTC()}
	okxStore := s.okxCredentialsForSampling(envName)
	if okxStore == nil {
		out.Error = "OKX credential store is not configured"
		return out
	}
	status := okxStore.Status()
	out.Configured = status.Configured
	out.APIID = strings.TrimSpace(requestedAPIID)
	if out.APIID == "" {
		out.APIID = strings.TrimSpace(status.ActiveID)
	}
	if !status.Configured {
		return out
	}
	creds, apiID, err := okxStore.OKXCredentials(out.APIID)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		return out
	}
	out.APIID = apiID
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	balance, err := s.fetchAnalysisBalance(fetchCtx, s.analysisOKXClient(cfg, creds), apiID, envName, now)
	if err == nil {
		if snapshotErr := s.capturePositionSnapshot(fetchCtx, cfg, trading.ExchangeOKX, apiID, envName, now); snapshotErr != nil && s.Logger != nil {
			s.Logger.Warn("failed to capture OKX position snapshot", "api_id", apiID, "env", envName, "error", snapshotErr)
		}
	}
	cancel()
	var ignoredBalancePoints int
	out.BalancePoints, ignoredBalancePoints = s.balanceOverviewPoints(trading.ExchangeOKX, apiID, envName, minutes, now)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		if cached, ok := analysisBalanceFromLatestPoint(out.BalancePoints); ok {
			out.Status = "stale"
			out.Balance = cached
		}
	} else {
		out.Status = "ok"
		out.Balance = balance
	}
	out.Window = balanceWindowStats(out.BalancePoints, out.Balance)
	appendIgnoredBalancePointWarning(&out.Window, ignoredBalancePoints)
	s.attachBalancePeaks(&out, minutes, now)
	return out
}

func (s *Server) balanceOverviewForBinance(ctx context.Context, cfg config.Config, envName, requestedAPIID string, minutes int, now time.Time) exchangeBalanceOverview {
	out := exchangeBalanceOverview{Exchange: trading.ExchangeBinance, Label: "Binance", Env: envName, Status: "not_configured", RefreshedAt: now.UTC()}
	binanceStore := s.binanceCredentialsForSampling(envName)
	if binanceStore == nil {
		out.Error = "Binance credential store is not configured"
		return out
	}
	status := binanceStore.Status()
	out.Configured = status.Configured
	out.APIID = strings.TrimSpace(requestedAPIID)
	if out.APIID == "" {
		out.APIID = strings.TrimSpace(status.ActiveID)
	}
	if !status.Configured {
		return out
	}
	creds, apiID, err := binanceStore.BinanceCredentials(out.APIID)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		return out
	}
	out.APIID = apiID
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	balance, err := s.fetchBinanceAnalysisBalance(fetchCtx, s.analysisBinanceClient(cfg, creds), apiID, envName, now)
	if err == nil {
		if snapshotErr := s.capturePositionSnapshot(fetchCtx, cfg, trading.ExchangeBinance, apiID, envName, now); snapshotErr != nil && s.Logger != nil {
			s.Logger.Warn("failed to capture Binance position snapshot", "api_id", apiID, "env", envName, "error", snapshotErr)
		}
	}
	cancel()
	var ignoredBalancePoints int
	out.BalancePoints, ignoredBalancePoints = s.balanceOverviewPoints(trading.ExchangeBinance, apiID, envName, minutes, now)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		if cached, ok := analysisBalanceFromLatestPoint(out.BalancePoints); ok {
			out.Status = "stale"
			out.Balance = cached
		}
	} else {
		out.Status = "ok"
		out.Balance = balance
	}
	out.Window = balanceWindowStats(out.BalancePoints, out.Balance)
	appendIgnoredBalancePointWarning(&out.Window, ignoredBalancePoints)
	s.attachBalancePeaks(&out, minutes, now)
	return out
}

func (s *Server) balanceOverviewForGate(ctx context.Context, cfg config.Config, envName, requestedAPIID string, minutes int, now time.Time) exchangeBalanceOverview {
	out := exchangeBalanceOverview{Exchange: trading.ExchangeGate, Label: "Gate", Env: envName, Status: "not_configured", RefreshedAt: now.UTC()}
	gateStore := s.gateCredentialsForSampling(envName)
	if gateStore == nil {
		out.Error = "Gate credential store is not configured"
		return out
	}
	status := gateStore.Status()
	out.Configured = status.Configured
	out.APIID = strings.TrimSpace(requestedAPIID)
	if out.APIID == "" {
		out.APIID = strings.TrimSpace(status.ActiveID)
	}
	if !status.Configured {
		return out
	}
	creds, apiID, err := gateStore.GateCredentials(out.APIID)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		return out
	}
	out.APIID = apiID
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	client := gate.Client{BaseURL: cfg.GateBaseURL(), Credentials: creds, HTTPClient: s.GateHTTPClient}
	var balance analysisBalance
	account, err := client.Account(fetchCtx)
	if err == nil {
		balance = analysisBalanceFromGate(account, now)
		if snapshotErr := s.recordGateUSDTBalanceSnapshot(apiID, envName, balance, now); snapshotErr != nil && s.Logger != nil {
			s.Logger.Warn("failed to write Gate balance snapshot", "api_id", apiID, "env", envName, "error", snapshotErr)
		}
		if snapshotErr := s.capturePositionSnapshot(fetchCtx, cfg, trading.ExchangeGate, apiID, envName, now); snapshotErr != nil && s.Logger != nil {
			s.Logger.Warn("failed to capture Gate position snapshot", "api_id", apiID, "env", envName, "error", snapshotErr)
		}
	}
	cancel()
	var ignoredBalancePoints int
	out.BalancePoints, ignoredBalancePoints = s.balanceOverviewPoints(trading.ExchangeGate, apiID, envName, minutes, now)
	if err != nil {
		out.Status = "error"
		out.Error = err.Error()
		if cached, ok := analysisBalanceFromLatestPoint(out.BalancePoints); ok {
			out.Status = "stale"
			out.Balance = cached
		}
	} else {
		out.Status = "ok"
		out.Balance = balance
	}
	out.Window = balanceWindowStats(out.BalancePoints, out.Balance)
	appendIgnoredBalancePointWarning(&out.Window, ignoredBalancePoints)
	s.attachBalancePeaks(&out, minutes, now)
	return out
}

func analysisBalanceFromGate(account gate.Account, now time.Time) analysisBalance {
	updatedAt := now.UTC().Format(time.RFC3339Nano)
	currency := strings.TrimSpace(account.Currency)
	if currency == "" {
		currency = "USDT"
	}
	equity := gateUSDTEq(account)
	return analysisBalance{
		TotalEq: equity, AvailEq: account.Available, Currency: currency, UpdatedAt: updatedAt,
		Details: []analysisBalanceDetail{{
			Ccy: currency, Eq: equity, EqUsd: equity, AvailBal: account.Available,
			AvailEq: account.Available, UpdatedAt: updatedAt,
		}},
	}
}

// gateUSDTEq returns the mark-to-market futures equity. Gate's total balance
// excludes unrealised position P&L, so the chart must add it explicitly.
func gateUSDTEq(account gate.Account) string {
	rawTotal := strings.TrimSpace(account.Total)
	rawUnrealised := strings.TrimSpace(account.UnrealisedPnl)
	if rawUnrealised == "" {
		return rawTotal
	}
	total, ok := new(big.Rat).SetString(rawTotal)
	if !ok {
		return rawTotal
	}
	unrealised, ok := new(big.Rat).SetString(rawUnrealised)
	if !ok {
		return rawTotal
	}
	decimals := decimalsFromDecimalString(rawTotal)
	if unrealisedDecimals := decimalsFromDecimalString(rawUnrealised); unrealisedDecimals > decimals {
		decimals = unrealisedDecimals
	}
	total.Add(total, unrealised)
	return trimDecimalZeros(total.FloatString(decimals))
}

func analysisBalanceFromLatestPoint(points []analysisBalancePoint) (analysisBalance, bool) {
	if len(points) == 0 {
		return analysisBalance{}, false
	}
	point := points[len(points)-1]
	updatedAt := strings.TrimSpace(point.BalanceUpdatedAt)
	if updatedAt == "" && !point.ObservedAt.IsZero() {
		updatedAt = point.ObservedAt.UTC().Format(time.RFC3339Nano)
	}
	equity := strings.TrimSpace(point.Eq)
	if equity == "" {
		equity = strings.TrimSpace(point.EqUsd)
	}
	if equity == "" && point.Value != 0 {
		equity = strconv.FormatFloat(point.Value, 'f', -1, 64)
	}
	equityUSD := strings.TrimSpace(point.EqUsd)
	if equityUSD == "" {
		equityUSD = equity
	}
	return analysisBalance{
		TotalEq:   equity,
		AvailEq:   strings.TrimSpace(point.AvailEq),
		Currency:  firstNonEmpty(strings.TrimSpace(point.Currency), "USDT"),
		UpdatedAt: updatedAt,
		EqSource:  strings.TrimSpace(point.EqSource),
		Details: []analysisBalanceDetail{{
			Ccy:       firstNonEmpty(strings.TrimSpace(point.Currency), "USDT"),
			Eq:        equity,
			EqUsd:     equityUSD,
			AvailBal:  strings.TrimSpace(point.AvailBal),
			AvailEq:   strings.TrimSpace(point.AvailEq),
			CashBal:   strings.TrimSpace(point.CashBal),
			FrozenBal: strings.TrimSpace(point.FrozenBal),
			UpdatedAt: updatedAt,
		}},
	}, true
}

func balanceWindowStats(points []analysisBalancePoint, balance analysisBalance) analysisBalanceWindow {
	validPoints, ignoredBalancePoints := filterInvalidBalancePoints(points)
	values := make([]analysisBalancePoint, 0, len(validPoints)+1)
	for _, point := range validPoints {
		if !math.IsNaN(point.Value) && !math.IsInf(point.Value, 0) {
			values = append(values, point)
		}
	}
	if len(values) == 0 {
		if current, ok := analysisCurrentBalanceValue(balance); ok {
			now := parseAnalysisBalanceUpdatedAt(balance)
			values = append(values, analysisBalancePoint{Time: now, TS: now.UnixMilli(), Value: current})
		}
	}
	if len(values) == 0 {
		window := analysisBalanceWindow{}
		appendIgnoredBalancePointWarning(&window, ignoredBalancePoints)
		return window
	}
	start := values[0]
	current := values[len(values)-1]
	window := analysisBalanceWindow{
		StartValue:   start.Value,
		CurrentValue: current.Value,
		Change:       current.Value - start.Value,
		StartTime:    balancePointTime(start),
		CurrentTime:  balancePointTime(current),
		Warnings:     balanceWindowWarnings(values),
	}
	appendIgnoredBalancePointWarning(&window, ignoredBalancePoints)
	if start.Value != 0 {
		window.ChangePct = window.Change / math.Abs(start.Value)
	}
	peak := values[0].Value
	for _, point := range values[1:] {
		if point.Value > peak {
			peak = point.Value
			continue
		}
		drawdown := peak - point.Value
		if drawdown > window.MaxDrawdown {
			window.MaxDrawdown = drawdown
			if peak != 0 {
				window.MaxDrawdownPct = drawdown / math.Abs(peak)
			}
		}
	}
	return window
}

const (
	balanceCashJumpMinUSDT = 1000.0
	balanceCashJumpMinPct  = 0.05
)

func balancePointHasNegativeEquityWithPositiveAvailable(point analysisBalancePoint) bool {
	if point.Value >= 0 {
		return false
	}
	available, ok := parseAnyFloat(point.AvailEq)
	if !ok {
		available, ok = parseAnyFloat(point.AvailBal)
	}
	return ok && available > 0
}

func filterInvalidBalancePoints(points []analysisBalancePoint) ([]analysisBalancePoint, int) {
	validPoints := make([]analysisBalancePoint, 0, len(points))
	ignored := 0
	for _, point := range points {
		if balancePointHasNegativeEquityWithPositiveAvailable(point) {
			ignored++
			continue
		}
		validPoints = append(validPoints, point)
	}
	return validPoints, ignored
}

func appendIgnoredBalancePointWarning(window *analysisBalanceWindow, count int) {
	if window == nil || count <= 0 {
		return
	}
	warning := fmt.Sprintf("检测到 %d 条权益为负、可用余额为正的异常采样，已从曲线和回撤统计中忽略", count)
	window.Warnings = append(window.Warnings, warning)
}

func balanceWindowWarnings(points []analysisBalancePoint) []string {
	if len(points) < 2 {
		return nil
	}
	warnings := make([]string, 0, 2)
	seen := map[string]struct{}{}
	addWarning := func(warning string) {
		if _, ok := seen[warning]; ok {
			return
		}
		seen[warning] = struct{}{}
		warnings = append(warnings, warning)
	}
	sources := map[string]struct{}{}
	for _, point := range points {
		source := strings.TrimSpace(point.EqSource)
		if source == "" {
			source = "legacy"
		}
		sources[source] = struct{}{}
	}
	if len(sources) > 1 {
		addWarning("快照口径已切换，周期变化未跨口径校正")
	}
	for i := 1; i < len(points); i++ {
		previous := points[i-1]
		current := points[i]
		previousCash, previousOK := parseAnyFloat(previous.CashBal)
		currentCash, currentOK := parseAnyFloat(current.CashBal)
		if !previousOK || !currentOK || previous.Value <= 0 {
			continue
		}
		cashDelta := currentCash - previousCash
		equityDelta := current.Value - previous.Value
		if math.Abs(cashDelta) < math.Max(balanceCashJumpMinUSDT, previous.Value*balanceCashJumpMinPct) {
			continue
		}
		if cashDelta*equityDelta <= 0 || math.Abs(cashDelta) < math.Abs(equityDelta)*0.5 {
			continue
		}
		addWarning("检测到现金余额大幅跳变，周期变化可能包含资金流")
		break
	}
	return warnings
}

func analysisCurrentBalanceValue(balance analysisBalance) (float64, bool) {
	for _, detail := range balance.Details {
		if !strings.EqualFold(strings.TrimSpace(detail.Ccy), "USDT") {
			continue
		}
		value, ok := parseAnyFloat(detail.Eq)
		return value, ok
	}
	value, ok := parseAnyFloat(balance.TotalEq)
	return value, ok
}

func analysisBalanceHasNegativeEquityWithPositiveAvailable(balance analysisBalance) bool {
	equity, ok := analysisCurrentBalanceValue(balance)
	if !ok || equity >= 0 {
		return false
	}
	available, ok := parseAnyFloat(balance.AvailEq)
	if !ok {
		for _, detail := range balance.Details {
			available, ok = parseAnyFloat(detail.AvailEq)
			if !ok {
				available, ok = parseAnyFloat(detail.AvailBal)
			}
			if ok {
				break
			}
		}
	}
	return ok && available > 0
}

func parseAnalysisBalanceUpdatedAt(balance analysisBalance) time.Time {
	if strings.TrimSpace(balance.UpdatedAt) != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(balance.UpdatedAt)); err == nil {
			return parsed.UTC()
		}
	}
	return time.Now().UTC()
}

func balancePointTime(point analysisBalancePoint) time.Time {
	if !point.Time.IsZero() {
		return point.Time.UTC()
	}
	if point.TS > 0 {
		return time.UnixMilli(point.TS).UTC()
	}
	return time.Time{}
}

func (s *Server) balanceOverviewPoints(exchange, apiID, envName string, minutes int, now time.Time) ([]analysisBalancePoint, int) {
	if s.Orders == nil || strings.TrimSpace(apiID) == "" {
		return nil, 0
	}
	if minutes < 0 {
		minutes = 0
	}
	if minutes > maxBalanceMinutes {
		minutes = maxBalanceMinutes
	}
	limit := minutes + 1
	since := now.Add(-time.Duration(minutes) * time.Minute)
	if minutes == 0 {
		limit = 6
		since = now.Add(-5 * time.Minute)
	}
	snapshots, err := s.Orders.ListExchangeUSDTBalanceSnapshots(exchange, apiID, envName, since, limit)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("failed to list USDT balance snapshots", "exchange", exchange, "api_id", apiID, "env", envName, "error", err)
		}
		return nil, 0
	}
	points := balancePointsFromSnapshots(snapshots)
	validPoints, ignoredBalancePoints := filterInvalidBalancePoints(points)
	return compactBalancePoints(validPoints, minutes), ignoredBalancePoints
}

func balancePointsFromSnapshots(snapshots []storage.USDTBalanceSnapshot) []analysisBalancePoint {
	balancePoints := make([]analysisBalancePoint, 0, len(snapshots))
	for _, snapshot := range snapshots {
		balancePoints = append(balancePoints, analysisBalancePoint{
			Time:             time.UnixMilli(snapshot.BucketTS).UTC(),
			TS:               snapshot.BucketTS,
			Value:            snapshotBalanceValue(snapshot),
			Currency:         firstNonEmpty(strings.TrimSpace(snapshot.Currency), "USDT"),
			EqSource:         strings.TrimSpace(snapshot.EqSource),
			Eq:               snapshot.Eq,
			EqUsd:            snapshot.EqUsd,
			AvailEq:          snapshot.AvailEq,
			AvailBal:         snapshot.AvailBal,
			CashBal:          snapshot.CashBal,
			FrozenBal:        snapshot.FrozenBal,
			ObservedAt:       snapshot.ObservedAt,
			BalanceUpdatedAt: snapshot.BalanceUpdatedAt,
		})
	}
	return balancePoints
}

func compactBalancePoints(points []analysisBalancePoint, minutes int) []analysisBalancePoint {
	if len(points) == 0 {
		return nil
	}
	if minutes <= 0 {
		return []analysisBalancePoint{points[len(points)-1]}
	}
	bucket := balancePointBucket(minutes)
	if bucket <= time.Minute {
		return points
	}
	out := make([]analysisBalancePoint, 0, len(points))
	lastBucket := int64(-1)
	for _, point := range points {
		ts := point.TS
		if ts <= 0 && !point.Time.IsZero() {
			ts = point.Time.UnixMilli()
		}
		if ts <= 0 {
			continue
		}
		bucketTS := time.UnixMilli(ts).UTC().Truncate(bucket).UnixMilli()
		point.TS = bucketTS
		point.Time = time.UnixMilli(bucketTS).UTC()
		if len(out) > 0 && bucketTS == lastBucket {
			out[len(out)-1] = point
			continue
		}
		out = append(out, point)
		lastBucket = bucketTS
	}
	return out
}

func balancePointBucket(minutes int) time.Duration {
	if minutes >= 30*24*60 {
		return time.Hour
	}
	return time.Minute
}

func snapshotBalanceValue(snapshot storage.USDTBalanceSnapshot) float64 {
	raw := strings.TrimSpace(snapshot.Eq)
	if raw == "" {
		return 0
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err == nil {
		return parsed
	}
	return 0
}

func computeStats(cfg config.Config, positions []analysisPositionTrade, periodTrades []analysisTrade, periodSince time.Time) (analysisSymbolStats, []analysisSymbolStats, []analysisSymbolStats) {
	bySymbol := map[string]*analysisSymbolStats{}
	byExchange := map[string]*analysisSymbolStats{}
	summary := analysisSymbolStats{InstID: "ALL"}
	ensure := func(exchange, instID string) (*analysisSymbolStats, *analysisSymbolStats) {
		exchange = trading.NormalizeExchange(exchange)
		instID = strings.ToUpper(strings.TrimSpace(instID))
		if instID == "" {
			return nil, nil
		}
		key := exchange + "|" + instID
		stats := bySymbol[key]
		if stats == nil {
			stats = &analysisSymbolStats{Exchange: exchange, InstID: instID}
			bySymbol[key] = stats
		}
		exchangeStats := byExchange[exchange]
		if exchangeStats == nil {
			exchangeStats = &analysisSymbolStats{Exchange: exchange, InstID: "ALL"}
			byExchange[exchange] = exchangeStats
		}
		return stats, exchangeStats
	}
	for _, position := range positions {
		stats, exchangeStats := ensure(position.Exchange, position.InstID)
		if stats == nil {
			continue
		}
		applyPositionStats(stats, position)
		applyPositionStats(exchangeStats, position)
		applyPositionStats(&summary, position)
	}
	for _, trade := range periodTrades {
		if trade.FillTime.Before(periodSince) {
			continue
		}
		stats, exchangeStats := ensure(trade.Exchange, trade.InstID)
		if stats == nil {
			continue
		}
		fee := analysisTradeUSDTFeeValue(trade)
		turnover := analysisTradeTurnoverValue(cfg, trade)
		applyPeriodFillStats(stats, fee, turnover)
		applyPeriodFillStats(exchangeStats, fee, turnover)
		applyPeriodFillStats(&summary, fee, turnover)
	}
	symbols := make([]analysisSymbolStats, 0, len(bySymbol))
	for _, stats := range bySymbol {
		finalizeStats(stats)
		symbols = append(symbols, *stats)
	}
	exchangeSummaries := make([]analysisSymbolStats, 0, len(byExchange))
	for _, stats := range byExchange {
		finalizeStats(stats)
		exchangeSummaries = append(exchangeSummaries, *stats)
	}
	finalizeStats(&summary)
	sortSymbolStats(symbols)
	sortExchangeSummaries(exchangeSummaries)
	return summary, exchangeSummaries, symbols
}

func applyPositionStats(stats *analysisSymbolStats, position analysisPositionTrade) {
	net := parseFloat(position.NetPnL)
	stats.TradeCount++
	stats.NetPnL += net
	stats.ClosedFees += parseFloat(position.Fee)
	stats.ClosedTurnover += parseFloat(position.Turnover)
	switch {
	case net > 0:
		stats.Wins++
		stats.GrossProfit += net
	case net < 0:
		stats.Losses++
		stats.GrossLoss += net
	default:
		stats.Flats++
	}
	if !position.EntryTime.IsZero() && !position.ExitTime.IsZero() && !position.ExitTime.Before(position.EntryTime) {
		stats.holdingSecondsTotal += position.ExitTime.Sub(position.EntryTime).Seconds()
		stats.holdingSecondsCount++
	}
	if position.Leverage > 0 {
		stats.leverageTotal += float64(position.Leverage)
		stats.leverageCount++
	}
	mergeStatsLabel(&stats.Strategy, &stats.strategyMixed, position.Strategy)
	mergeStatsLabel(&stats.Side, &stats.sideMixed, position.Side)
}

func mergeStatsLabel(current *string, mixed *bool, value string) {
	value = strings.TrimSpace(value)
	if value == "" || *mixed {
		return
	}
	if *current == "" {
		*current = value
		return
	}
	if !strings.EqualFold(*current, value) {
		*current = "mixed"
		*mixed = true
	}
}

func applyPeriodFillStats(stats *analysisSymbolStats, fee, turnover float64) {
	stats.Fees += fee
	stats.Turnover += turnover
}

func finalizeStats(stats *analysisSymbolStats) {
	if stats.holdingSecondsCount > 0 {
		stats.AvgHoldingSeconds = stats.holdingSecondsTotal / float64(stats.holdingSecondsCount)
	}
	if stats.leverageCount > 0 {
		stats.AvgLeverage = stats.leverageTotal / float64(stats.leverageCount)
	}
	decided := stats.Wins + stats.Losses
	if decided > 0 {
		stats.WinRate = float64(stats.Wins) / float64(decided)
	}
	if stats.GrossLoss < 0 {
		stats.ProfitFactor = stats.GrossProfit / math.Abs(stats.GrossLoss)
		if stats.Wins > 0 && stats.Losses > 0 {
			stats.PayoffRatio = (stats.GrossProfit / float64(stats.Wins)) / math.Abs(stats.GrossLoss/float64(stats.Losses))
		}
	} else if stats.GrossProfit > 0 {
		stats.ProfitFactorText = "∞"
	}
}

func sortSymbolStats(symbols []analysisSymbolStats) {
	for i := 0; i < len(symbols); i++ {
		for j := i + 1; j < len(symbols); j++ {
			if symbols[j].NetPnL > symbols[i].NetPnL ||
				(symbols[j].NetPnL == symbols[i].NetPnL && symbols[j].Exchange < symbols[i].Exchange) ||
				(symbols[j].NetPnL == symbols[i].NetPnL && symbols[j].Exchange == symbols[i].Exchange && symbols[j].InstID < symbols[i].InstID) {
				symbols[i], symbols[j] = symbols[j], symbols[i]
			}
		}
	}
}

func sortExchangeSummaries(summaries []analysisSymbolStats) {
	order := map[string]int{trading.ExchangeOKX: 0, trading.ExchangeBinance: 1}
	sort.SliceStable(summaries, func(i, j int) bool {
		left, leftOK := order[summaries[i].Exchange]
		right, rightOK := order[summaries[j].Exchange]
		if leftOK && rightOK {
			return left < right
		}
		if leftOK != rightOK {
			return leftOK
		}
		return summaries[i].Exchange < summaries[j].Exchange
	})
}

func sortAnalysisTrades(trades []analysisTrade) {
	sort.SliceStable(trades, func(i, j int) bool {
		if trades[i].FillTS == trades[j].FillTS {
			if trades[i].Exchange == trades[j].Exchange {
				if trades[i].InstID == trades[j].InstID {
					return trades[i].TradeID > trades[j].TradeID
				}
				return trades[i].InstID < trades[j].InstID
			}
			return trades[i].Exchange < trades[j].Exchange
		}
		return trades[i].FillTS > trades[j].FillTS
	})
}

func parseFloat(v string) float64 {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	return parsed
}

func positiveIntQuery(r *http.Request, name string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func (s *Server) okxHTTPClient() *http.Client {
	if s.OKXHTTPClient != nil {
		return s.OKXHTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (s *Server) binanceHTTPClient() *http.Client {
	if s.BinanceHTTPClient != nil {
		return s.BinanceHTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}
