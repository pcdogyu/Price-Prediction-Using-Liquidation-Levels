package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// d46f114 was committed at 2026-10-30 00:11:35 +08:00 while the temporary
// opposite-direction mapping was active. Rows created at or after that commit
// timestamp are repaired once per database to the intended same-direction mapping.
const liquidationDirectionRepairCutoverUnixMilli int64 = 1793290295000
const liquidationDirectionRepairMigration = "liquidation_direction_d46f114_v1"

// migrateAlerts creates the tables behind the liquidation alert engine on the
// unified database. The same schema remains there during the rollback window
// even when the complete alert module is selected from alerts.db.
func (s *Store) migrateAlerts(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS liquidation_alerts(id TEXT PRIMARY KEY,symbol TEXT NOT NULL,side TEXT NOT NULL,trigger_ts INTEGER NOT NULL,status TEXT NOT NULL,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS liquidation_alerts_time ON liquidation_alerts(trigger_ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS liquidation_alerts_symbol ON liquidation_alerts(symbol,trigger_ts DESC);
CREATE TABLE IF NOT EXISTS trade_signals(id TEXT PRIMARY KEY,symbol TEXT NOT NULL,kind TEXT NOT NULL,side TEXT NOT NULL,alert_id TEXT NOT NULL DEFAULT '',created_ts INTEGER NOT NULL,notified INTEGER NOT NULL DEFAULT 0,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS trade_signals_time ON trade_signals(created_ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS trade_signals_kind ON trade_signals(kind,created_ts DESC);
CREATE INDEX IF NOT EXISTS trade_signals_symbol ON trade_signals(symbol,created_ts DESC);
CREATE INDEX IF NOT EXISTS liquidation_alerts_timeline_filter_time ON liquidation_alerts(COALESCE(json_extract(payload,'$.filter_applied'),0),COALESCE(json_extract(payload,'$.gamma_ignored'),0),trigger_ts DESC,id DESC,COALESCE(json_extract(payload,'$.notify_status'),''));
CREATE INDEX IF NOT EXISTS trade_signals_timeline_filter_time ON trade_signals(COALESCE(json_extract(payload,'$.filter_applied'),0),COALESCE(json_extract(payload,'$.gamma_ignored'),0),created_ts DESC,id DESC,COALESCE(json_extract(payload,'$.notify_status'),''),kind);
CREATE TABLE IF NOT EXISTS alert_watch_symbols(symbol TEXT PRIMARY KEY,rank INTEGER NOT NULL,quote_volume_usd REAL NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_settings(id INTEGER PRIMARY KEY CHECK(id=1),telegram_enabled INTEGER NOT NULL,telegram_token TEXT NOT NULL,telegram_chat_id TEXT NOT NULL,notify_alerts INTEGER NOT NULL,notify_aggressive INTEGER NOT NULL,notify_steady INTEGER NOT NULL,notify_value_area INTEGER NOT NULL DEFAULT 1,order_alerts INTEGER NOT NULL DEFAULT 1,order_aggressive INTEGER NOT NULL DEFAULT 1,order_steady INTEGER NOT NULL DEFAULT 1,order_value_area INTEGER NOT NULL DEFAULT 1,order_alerts_close INTEGER NOT NULL DEFAULT 1,order_aggressive_close INTEGER NOT NULL DEFAULT 1,order_steady_close INTEGER NOT NULL DEFAULT 1,order_value_area_close INTEGER NOT NULL DEFAULT 1,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_strategy_settings(id INTEGER PRIMARY KEY CHECK(id=1),window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,vwap_filter_enabled INTEGER NOT NULL DEFAULT 1,donchian_filter_enabled INTEGER NOT NULL DEFAULT 1,value_area_filter_enabled INTEGER NOT NULL DEFAULT 1,block_open_0800_0900 INTEGER NOT NULL DEFAULT 1,block_open_1600_1700 INTEGER NOT NULL DEFAULT 1,block_open_2130_2230 INTEGER NOT NULL DEFAULT 1,value_area_start_minute INTEGER NOT NULL DEFAULT 1200,value_area_end_minute INTEGER NOT NULL DEFAULT 1440,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_tenant_settings(tenant_id TEXT PRIMARY KEY,telegram_enabled INTEGER NOT NULL,telegram_token TEXT NOT NULL,telegram_chat_id TEXT NOT NULL,notify_alerts INTEGER NOT NULL,notify_aggressive INTEGER NOT NULL,notify_steady INTEGER NOT NULL,notify_value_area INTEGER NOT NULL DEFAULT 1,order_alerts INTEGER NOT NULL DEFAULT 1,order_aggressive INTEGER NOT NULL DEFAULT 1,order_steady INTEGER NOT NULL DEFAULT 1,order_value_area INTEGER NOT NULL DEFAULT 1,order_alerts_close INTEGER NOT NULL DEFAULT 1,order_aggressive_close INTEGER NOT NULL DEFAULT 1,order_steady_close INTEGER NOT NULL DEFAULT 1,order_value_area_close INTEGER NOT NULL DEFAULT 1,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_tenant_strategy_settings(tenant_id TEXT PRIMARY KEY,window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,vwap_filter_enabled INTEGER NOT NULL DEFAULT 1,donchian_filter_enabled INTEGER NOT NULL DEFAULT 1,value_area_filter_enabled INTEGER NOT NULL DEFAULT 1,block_open_0800_0900 INTEGER NOT NULL DEFAULT 1,block_open_1600_1700 INTEGER NOT NULL DEFAULT 1,block_open_2130_2230 INTEGER NOT NULL DEFAULT 1,value_area_start_minute INTEGER NOT NULL DEFAULT 1200,value_area_end_minute INTEGER NOT NULL DEFAULT 1440,updated_ts INTEGER NOT NULL);`)
	if err != nil {
		return err
	}
	for _, table := range []string{"alert_settings", "alert_tenant_settings"} {
		if !s.hasColumn(ctx, table, "notify_extra_btc") {
			if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN notify_extra_btc INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
		for _, column := range []string{"notify_value_area", "order_alerts", "order_aggressive", "order_steady", "order_value_area", "order_alerts_close", "order_aggressive_close", "order_steady_close", "order_value_area_close"} {
			if s.hasColumn(ctx, table, column) {
				continue
			}
			if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` INTEGER NOT NULL DEFAULT 1`); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"alert_strategy_settings", "alert_tenant_strategy_settings"} {
		for _, column := range []struct{ name, definition string }{
			{"vwap_range_hours", "INTEGER NOT NULL DEFAULT 24"},
			{"vwap_min_drawdown_pct", "REAL NOT NULL DEFAULT 2.2"},
			{"vwap_donchian_pct", "REAL NOT NULL DEFAULT 35"},
			{"vwap_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"donchian_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"value_area_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_0800_0900", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_1600_1700", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_2130_2230", "INTEGER NOT NULL DEFAULT 1"},
			{"value_area_start_minute", "INTEGER NOT NULL DEFAULT 1200"},
			{"value_area_end_minute", "INTEGER NOT NULL DEFAULT 1440"},
		} {
			if s.hasColumn(ctx, table, column.name) {
				continue
			}
			if _, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column.name+` `+column.definition); err != nil {
				return err
			}
		}
	}
	return s.repairLiquidationDirectionRowsOnce(ctx, s.db)
}

// migrateAlertHistory initializes the complete alert module in a standalone
// alerts database. The unified database retains a rollback copy.
func (s *Store) migrateAlertHistory(ctx context.Context) error {
	if _, err := s.alerts().ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS liquidation_alerts(id TEXT PRIMARY KEY,symbol TEXT NOT NULL,side TEXT NOT NULL,trigger_ts INTEGER NOT NULL,status TEXT NOT NULL,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS liquidation_alerts_time ON liquidation_alerts(trigger_ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS liquidation_alerts_symbol ON liquidation_alerts(symbol,trigger_ts DESC);
CREATE TABLE IF NOT EXISTS trade_signals(id TEXT PRIMARY KEY,symbol TEXT NOT NULL,kind TEXT NOT NULL,side TEXT NOT NULL,alert_id TEXT NOT NULL DEFAULT '',created_ts INTEGER NOT NULL,notified INTEGER NOT NULL DEFAULT 0,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS trade_signals_time ON trade_signals(created_ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS trade_signals_kind ON trade_signals(kind,created_ts DESC);
CREATE INDEX IF NOT EXISTS trade_signals_symbol ON trade_signals(symbol,created_ts DESC);
CREATE INDEX IF NOT EXISTS liquidation_alerts_timeline_filter_time ON liquidation_alerts(COALESCE(json_extract(payload,'$.filter_applied'),0),COALESCE(json_extract(payload,'$.gamma_ignored'),0),trigger_ts DESC,id DESC,COALESCE(json_extract(payload,'$.notify_status'),''));
CREATE INDEX IF NOT EXISTS trade_signals_timeline_filter_time ON trade_signals(COALESCE(json_extract(payload,'$.filter_applied'),0),COALESCE(json_extract(payload,'$.gamma_ignored'),0),created_ts DESC,id DESC,COALESCE(json_extract(payload,'$.notify_status'),''),kind);`); err != nil {
		return err
	}
	if err := migrateAlertSettingsOn(ctx, s.alerts()); err != nil {
		return err
	}
	return s.repairLiquidationDirectionRowsOnce(ctx, s.alerts())
}

func migrateAlertSettingsOn(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS alert_watch_symbols(symbol TEXT PRIMARY KEY,rank INTEGER NOT NULL,quote_volume_usd REAL NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_settings(id INTEGER PRIMARY KEY CHECK(id=1),telegram_enabled INTEGER NOT NULL,telegram_token TEXT NOT NULL,telegram_chat_id TEXT NOT NULL,notify_alerts INTEGER NOT NULL,notify_aggressive INTEGER NOT NULL,notify_steady INTEGER NOT NULL,notify_value_area INTEGER NOT NULL DEFAULT 1,order_alerts INTEGER NOT NULL DEFAULT 1,order_aggressive INTEGER NOT NULL DEFAULT 1,order_steady INTEGER NOT NULL DEFAULT 1,order_value_area INTEGER NOT NULL DEFAULT 1,order_alerts_close INTEGER NOT NULL DEFAULT 1,order_aggressive_close INTEGER NOT NULL DEFAULT 1,order_steady_close INTEGER NOT NULL DEFAULT 1,order_value_area_close INTEGER NOT NULL DEFAULT 1,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_strategy_settings(id INTEGER PRIMARY KEY CHECK(id=1),window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,vwap_filter_enabled INTEGER NOT NULL DEFAULT 1,donchian_filter_enabled INTEGER NOT NULL DEFAULT 1,value_area_filter_enabled INTEGER NOT NULL DEFAULT 1,block_open_0800_0900 INTEGER NOT NULL DEFAULT 1,block_open_1600_1700 INTEGER NOT NULL DEFAULT 1,block_open_2130_2230 INTEGER NOT NULL DEFAULT 1,value_area_start_minute INTEGER NOT NULL DEFAULT 1200,value_area_end_minute INTEGER NOT NULL DEFAULT 1440,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_tenant_settings(tenant_id TEXT PRIMARY KEY,telegram_enabled INTEGER NOT NULL,telegram_token TEXT NOT NULL,telegram_chat_id TEXT NOT NULL,notify_alerts INTEGER NOT NULL,notify_aggressive INTEGER NOT NULL,notify_steady INTEGER NOT NULL,notify_value_area INTEGER NOT NULL DEFAULT 1,order_alerts INTEGER NOT NULL DEFAULT 1,order_aggressive INTEGER NOT NULL DEFAULT 1,order_steady INTEGER NOT NULL DEFAULT 1,order_value_area INTEGER NOT NULL DEFAULT 1,order_alerts_close INTEGER NOT NULL DEFAULT 1,order_aggressive_close INTEGER NOT NULL DEFAULT 1,order_steady_close INTEGER NOT NULL DEFAULT 1,order_value_area_close INTEGER NOT NULL DEFAULT 1,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS alert_tenant_strategy_settings(tenant_id TEXT PRIMARY KEY,window_minutes INTEGER NOT NULL,btc_usd REAL NOT NULL,eth_usd REAL NOT NULL,other_usd REAL NOT NULL,vwap_range_hours INTEGER NOT NULL DEFAULT 24,vwap_min_drawdown_pct REAL NOT NULL DEFAULT 2.2,vwap_donchian_pct REAL NOT NULL DEFAULT 35,vwap_filter_enabled INTEGER NOT NULL DEFAULT 1,donchian_filter_enabled INTEGER NOT NULL DEFAULT 1,value_area_filter_enabled INTEGER NOT NULL DEFAULT 1,block_open_0800_0900 INTEGER NOT NULL DEFAULT 1,block_open_1600_1700 INTEGER NOT NULL DEFAULT 1,block_open_2130_2230 INTEGER NOT NULL DEFAULT 1,value_area_start_minute INTEGER NOT NULL DEFAULT 1200,value_area_end_minute INTEGER NOT NULL DEFAULT 1440,updated_ts INTEGER NOT NULL);`); err != nil {
		return err
	}
	for _, table := range []string{"alert_settings", "alert_tenant_settings"} {
		if !hasColumnOn(ctx, db, table, "notify_extra_btc") {
			if _, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN notify_extra_btc INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
		for _, column := range []string{"notify_value_area", "order_alerts", "order_aggressive", "order_steady", "order_value_area", "order_alerts_close", "order_aggressive_close", "order_steady_close", "order_value_area_close"} {
			if hasColumnOn(ctx, db, table, column) {
				continue
			}
			if _, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` INTEGER NOT NULL DEFAULT 1`); err != nil {
				return err
			}
		}
	}
	for _, table := range []string{"alert_strategy_settings", "alert_tenant_strategy_settings"} {
		for _, column := range []struct{ name, definition string }{
			{"vwap_range_hours", "INTEGER NOT NULL DEFAULT 24"},
			{"vwap_min_drawdown_pct", "REAL NOT NULL DEFAULT 2.2"},
			{"vwap_donchian_pct", "REAL NOT NULL DEFAULT 35"},
			{"vwap_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"donchian_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"value_area_filter_enabled", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_0800_0900", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_1600_1700", "INTEGER NOT NULL DEFAULT 1"},
			{"block_open_2130_2230", "INTEGER NOT NULL DEFAULT 1"},
			{"value_area_start_minute", "INTEGER NOT NULL DEFAULT 1200"},
			{"value_area_end_minute", "INTEGER NOT NULL DEFAULT 1440"},
		} {
			if hasColumnOn(ctx, db, table, column.name) {
				continue
			}
			if _, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column.name+` `+column.definition); err != nil {
				return err
			}
		}
	}
	return nil
}

// repairLiquidationDirectionRowsOnce records the repair and applies it in one
// transaction. Opening an already-migrated tenant store must not repeatedly scan
// its full signal history and parse every JSON payload.
func (s *Store) repairLiquidationDirectionRowsOnce(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS store_migrations(name TEXT PRIMARY KEY,applied_ts INTEGER NOT NULL)`); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO store_migrations(name,applied_ts) VALUES(?,?)`, liquidationDirectionRepairMigration, time.Now().UTC().UnixMilli())
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if inserted == 0 {
		return tx.Commit()
	}
	if err = repairLiquidationDirectionRowsTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func repairLiquidationDirectionRowsTx(ctx context.Context, tx *sql.Tx) error {
	alertSide := `lower(trim(COALESCE(json_extract(payload,'$.side'),'')))`
	alertReason := `COALESCE(json_extract(payload,'$.filter_reason'),'')`
	alertReasonNeedsRepair := fmt.Sprintf("instr(%s,'long_liquidation_open_short')>0 OR instr(%s,'short_liquidation_open_long')>0", alertReason, alertReason)
	alertCandidates := fmt.Sprintf("%s IN ('long','short') AND (COALESCE(json_extract(payload,'$.trade_side'),'')<>%s OR %s)", alertSide, alertSide, alertReasonNeedsRepair)
	alertReasonFixed := fmt.Sprintf("replace(replace(%s,'long_liquidation_open_short','long_liquidation_open_long'),'short_liquidation_open_long','short_liquidation_open_short')", alertReason)
	alertPayload := fmt.Sprintf("CASE WHEN (%s) THEN json_set(payload,'$.trade_side',%s,'$.filter_reason',%s) ELSE json_set(payload,'$.trade_side',%s) END", alertReasonNeedsRepair, alertSide, alertReasonFixed, alertSide)
	alertQuery := fmt.Sprintf(`UPDATE liquidation_alerts SET payload=%s WHERE trigger_ts>=? AND (%s)`, alertPayload, alertCandidates)
	if _, err := tx.ExecContext(ctx, alertQuery, liquidationDirectionRepairCutoverUnixMilli); err != nil {
		return err
	}

	signalSide := `lower(trim(COALESCE(json_extract(payload,'$.liquidation_side'),'')))`
	signalReason := `COALESCE(json_extract(payload,'$.filter_reason'),'')`
	signalReasonNeedsRepair := fmt.Sprintf("instr(%s,'long_liquidation_open_short')>0 OR instr(%s,'short_liquidation_open_long')>0", signalReason, signalReason)
	signalCandidates := fmt.Sprintf("%s IN ('long','short') AND (COALESCE(json_extract(payload,'$.side'),'')<>%s OR %s)", signalSide, signalSide, signalReasonNeedsRepair)
	signalReasonFixed := fmt.Sprintf("replace(replace(%s,'long_liquidation_open_short','long_liquidation_open_long'),'short_liquidation_open_long','short_liquidation_open_short')", signalReason)
	signalPayload := fmt.Sprintf("CASE WHEN (%s) THEN json_set(payload,'$.side',%s,'$.filter_reason',%s) ELSE json_set(payload,'$.side',%s) END", signalReasonNeedsRepair, signalSide, signalReasonFixed, signalSide)
	signalQuery := fmt.Sprintf(`UPDATE trade_signals SET side=%s,payload=%s WHERE created_ts>=? AND (%s)`, signalSide, signalPayload, signalCandidates)
	if _, err := tx.ExecContext(ctx, signalQuery, liquidationDirectionRepairCutoverUnixMilli); err != nil {
		return err
	}
	return nil
}

func normalizedLiquidationSide(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "long", "short":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func repairLiquidationDirectionReason(reason string) string {
	reason = strings.ReplaceAll(reason, "long_liquidation_open_short", "long_liquidation_open_long")
	return strings.ReplaceAll(reason, "short_liquidation_open_long", "short_liquidation_open_short")
}

// SaveLiquidationAlert inserts or refreshes an alert row and reports whether the
// row is new, which is what gates the first notification of an alert.
func (s *Store) SaveLiquidationAlert(ctx context.Context, alert domain.LiquidationAlert) (bool, error) {
	if alert.ID == "" || alert.Symbol == "" {
		return false, errors.New("alert id and symbol are required")
	}
	payload, err := json.Marshal(alert)
	if err != nil {
		return false, err
	}
	updated := alert.UpdatedAt
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	tx, err := s.alerts().BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var prior int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM liquidation_alerts WHERE id=?`, alert.ID).Scan(&prior); err != nil {
		return false, err
	}
	if prior > 0 {
		// The alert payload is refreshed as its cycle advances, but the Gamma
		// decision belongs to the original alert time. Preserve it so a later
		// negative/positive Gamma reading cannot rewrite history.
		var previousPayload []byte
		if err = tx.QueryRowContext(ctx, `SELECT payload FROM liquidation_alerts WHERE id=?`, alert.ID).Scan(&previousPayload); err != nil {
			return false, err
		}
		var previous domain.LiquidationAlert
		if err = json.Unmarshal(previousPayload, &previous); err != nil {
			return false, err
		}
		alert.GammaIgnored = previous.GammaIgnored
		alert.NotifyStatus = previous.NotifyStatus
		alert.NotifyError = previous.NotifyError
		alert.NotifiedAt = previous.NotifiedAt
		payload, err = json.Marshal(alert)
		if err != nil {
			return false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO liquidation_alerts(id,symbol,side,trigger_ts,status,payload,updated_ts) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,payload=excluded.payload,updated_ts=excluded.updated_ts`,
		alert.ID, alert.Symbol, alert.Side, alert.TriggeredAt.UnixMilli(), alert.Status, payload, updated.UnixMilli()); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return prior == 0, nil
}

// MarkLiquidationAlertNotified records the notification decision on the alert
// payload so history queries can filter alerts and signals consistently.
func (s *Store) MarkLiquidationAlertNotified(ctx context.Context, id, status, message string) error {
	if id == "" {
		return errors.New("alert id is required")
	}
	var payload []byte
	if err := s.alerts().QueryRowContext(ctx, `SELECT payload FROM liquidation_alerts WHERE id=?`, id).Scan(&payload); err != nil {
		return err
	}
	var alert domain.LiquidationAlert
	if err := json.Unmarshal(payload, &alert); err != nil {
		return err
	}
	alert.NotifyStatus = status
	alert.NotifyError = message
	alert.NotifiedAt = time.Now().UTC()
	raw, err := json.Marshal(alert)
	if err != nil {
		return err
	}
	_, err = s.alerts().ExecContext(ctx, `UPDATE liquidation_alerts SET payload=?,updated_ts=? WHERE id=?`, raw, time.Now().UTC().UnixMilli(), id)
	return err
}

// LiquidationAlertByID reads one persisted alert for a manual order trigger.
func (s *Store) LiquidationAlertByID(ctx context.Context, id string) (domain.LiquidationAlert, error) {
	var payload []byte
	if err := s.alerts().QueryRowContext(ctx, `SELECT payload FROM liquidation_alerts WHERE id=?`, id).Scan(&payload); err != nil {
		return domain.LiquidationAlert{}, err
	}
	var out domain.LiquidationAlert
	if err := json.Unmarshal(payload, &out); err != nil {
		return domain.LiquidationAlert{}, err
	}
	return out, nil
}

// LiquidationAlerts reads the alert history newest first. Side accepts long or
// short, symbol accepts a case-insensitive substring or an empty value for all
// symbols (for example, DOGE matches DOGEUSDT).
func (s *Store) LiquidationAlerts(ctx context.Context, symbol, side string, limit int, cursor string) (domain.AlertPage, error) {
	out := domain.AlertPage{Rows: []domain.LiquidationAlert{}}
	if limit < 1 || limit > 200 {
		return out, errors.New("invalid alert limit")
	}
	at, id, err := DecodeCursor(cursor)
	if err != nil {
		return out, err
	}
	where := "trigger_ts>=0"
	args := []any{}
	if symbol != "" && symbol != "ALL" {
		where += " AND instr(UPPER(symbol),UPPER(?))>0"
		args = append(args, symbol)
	}
	if side == "long" || side == "short" {
		where += " AND side=?"
		args = append(args, side)
	}
	if !at.IsZero() {
		where += " AND (trigger_ts<? OR (trigger_ts=? AND id<?))"
		args = append(args, at.UnixMilli(), at.UnixMilli(), id)
	}
	rows, err := s.alerts().QueryContext(ctx, `SELECT payload FROM liquidation_alerts WHERE `+where+` ORDER BY trigger_ts DESC,id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var payload []byte
		if err = rows.Scan(&payload); err != nil {
			return out, err
		}
		var alert domain.LiquidationAlert
		if err = json.Unmarshal(payload, &alert); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, alert)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if len(out.Rows) > limit {
		out.Rows = out.Rows[:limit]
		last := out.Rows[len(out.Rows)-1]
		out.NextCursor = EncodeCursor(last.TriggeredAt, last.ID)
	}
	err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM liquidation_alerts WHERE `+where, args...).Scan(&out.AlertCount)
	return out, err
}

// AlertCount reports how many alerts are stored, used by the summary metrics.
func (s *Store) AlertCount(ctx context.Context) (int64, error) {
	var count int64
	err := s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM liquidation_alerts`).Scan(&count)
	return count, err
}

// SaveTradeSignal inserts a signal once and reports whether it is new. The
// deterministic IDs make a restart replay a no-op, so the caller only notifies for
// a signal that was really created now.
func (s *Store) SaveTradeSignal(ctx context.Context, signal domain.TradeSignal) (bool, error) {
	if signal.ID == "" || signal.Symbol == "" {
		return false, errors.New("signal id and symbol are required")
	}
	payload, err := json.Marshal(signal)
	if err != nil {
		return false, err
	}
	res, err := s.alerts().ExecContext(ctx, `INSERT OR IGNORE INTO trade_signals(id,symbol,kind,side,alert_id,created_ts,notified,payload,updated_ts) VALUES(?,?,?,?,?,?,0,?,?)`,
		signal.ID, signal.Symbol, signal.Kind, signal.Side, signal.AlertID, signal.CreatedAt.UnixMilli(), payload, time.Now().UTC().UnixMilli())
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ImportAlertHistory copies the legacy process-wide alert and signal rows into
// a tenant store. The import is intentionally insert-only and therefore safe
// to repeat when a tenant runtime is recreated after a restart or deployment.
// The source store contains the pre-tenant history; new tenant rows continue to
// be written only to the tenant store after the runtime is initialized.
func (s *Store) ImportAlertHistory(ctx context.Context, source *Store) error {
	if s == nil || s.db == nil || source == nil || source.db == nil {
		return errors.New("alert history stores are required")
	}

	type alertRow struct {
		id, symbol, side, status string
		triggerTS, updatedTS     int64
		payload                  []byte
	}
	alertRows := []alertRow{}
	rows, err := source.alerts().QueryContext(ctx, `SELECT id,symbol,side,trigger_ts,status,payload,updated_ts FROM liquidation_alerts`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var row alertRow
		if err = rows.Scan(&row.id, &row.symbol, &row.side, &row.triggerTS, &row.status, &row.payload, &row.updatedTS); err != nil {
			_ = rows.Close()
			return err
		}
		alertRows = append(alertRows, row)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}

	type signalRow struct {
		id, symbol, kind, side, alertID string
		createdTS, notified, updatedTS  int64
		payload                         []byte
	}
	signalRows := []signalRow{}
	rows, err = source.alerts().QueryContext(ctx, `SELECT id,symbol,kind,side,alert_id,created_ts,notified,payload,updated_ts FROM trade_signals`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var row signalRow
		if err = rows.Scan(&row.id, &row.symbol, &row.kind, &row.side, &row.alertID, &row.createdTS, &row.notified, &row.payload, &row.updatedTS); err != nil {
			_ = rows.Close()
			return err
		}
		signalRows = append(signalRows, row)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}

	tx, err := s.alerts().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, row := range alertRows {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO liquidation_alerts(id,symbol,side,trigger_ts,status,payload,updated_ts) VALUES(?,?,?,?,?,?,?)`, row.id, row.symbol, row.side, row.triggerTS, row.status, row.payload, row.updatedTS); err != nil {
			return err
		}
	}
	for _, row := range signalRows {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO trade_signals(id,symbol,kind,side,alert_id,created_ts,notified,payload,updated_ts) VALUES(?,?,?,?,?,?,?,?,?)`, row.id, row.symbol, row.kind, row.side, row.alertID, row.createdTS, row.notified, row.payload, row.updatedTS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TradeSignalByID reads one persisted signal for a manual order trigger.
func (s *Store) TradeSignalByID(ctx context.Context, id string) (domain.TradeSignal, error) {
	var payload []byte
	if err := s.alerts().QueryRowContext(ctx, `SELECT payload FROM trade_signals WHERE id=?`, id).Scan(&payload); err != nil {
		return domain.TradeSignal{}, err
	}
	var out domain.TradeSignal
	if err := json.Unmarshal(payload, &out); err != nil {
		return domain.TradeSignal{}, err
	}
	return out, nil
}

// MarkTradeSignalNotified records the delivery result so the page can show whether
// a signal really reached Telegram. The payload keeps its own copy because the
// history pages serve it directly.
func (s *Store) MarkTradeSignalNotified(ctx context.Context, id, status, message string) error {
	if id == "" {
		return errors.New("signal id is required")
	}
	var payload []byte
	err := s.alerts().QueryRowContext(ctx, `SELECT payload FROM trade_signals WHERE id=?`, id).Scan(&payload)
	if err != nil {
		return err
	}
	var signal domain.TradeSignal
	if err = json.Unmarshal(payload, &signal); err != nil {
		return err
	}
	signal.NotifyStatus = status
	signal.NotifyError = message
	signal.NotifiedAt = time.Now().UTC()
	raw, err := json.Marshal(signal)
	if err != nil {
		return err
	}
	_, err = s.alerts().ExecContext(ctx, `UPDATE trade_signals SET notified=1,payload=?,updated_ts=? WHERE id=?`, raw, time.Now().UTC().UnixMilli(), id)
	return err
}

// TradeSignals reads the signal history newest first. Kind accepts aggressive,
// steady or value_area, empty reads all. Symbol uses the same case-insensitive substring
// matching as LiquidationAlerts.
func (s *Store) TradeSignals(ctx context.Context, symbol, kind string, limit int, cursor string) (domain.SignalPage, error) {
	out := domain.SignalPage{Rows: []domain.TradeSignal{}}
	if limit < 1 || limit > 200 {
		return out, errors.New("invalid signal limit")
	}
	at, id, err := DecodeCursor(cursor)
	if err != nil {
		return out, err
	}
	where := "created_ts>=0"
	args := []any{}
	if symbol != "" && symbol != "ALL" {
		where += " AND instr(UPPER(symbol),UPPER(?))>0"
		args = append(args, symbol)
	}
	if kind == domain.SignalAggressive || kind == domain.SignalSteady || kind == domain.SignalValueArea {
		where += " AND kind=?"
		args = append(args, kind)
	}
	if !at.IsZero() {
		where += " AND (created_ts<? OR (created_ts=? AND id<?))"
		args = append(args, at.UnixMilli(), at.UnixMilli(), id)
	}
	rows, err := s.alerts().QueryContext(ctx, `SELECT payload FROM trade_signals WHERE `+where+` ORDER BY created_ts DESC,id DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var payload []byte
		if err = rows.Scan(&payload); err != nil {
			return out, err
		}
		var signal domain.TradeSignal
		if err = json.Unmarshal(payload, &signal); err != nil {
			return out, err
		}
		out.Rows = append(out.Rows, signal)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	if len(out.Rows) > limit {
		out.Rows = out.Rows[:limit]
		last := out.Rows[len(out.Rows)-1]
		out.NextCursor = EncodeCursor(last.CreatedAt, last.ID)
	}
	if err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM trade_signals WHERE `+where, args...).Scan(&out.SignalCount); err != nil {
		return out, err
	}
	for _, count := range []struct {
		kind   string
		target *int64
	}{
		{kind: domain.SignalAggressive, target: &out.AggressiveCount},
		{kind: domain.SignalSteady, target: &out.SteadyCount},
		{kind: domain.SignalValueArea, target: &out.ValueAreaCount},
	} {
		countWhere := where + " AND kind=?"
		countArgs := append(append([]any(nil), args...), count.kind)
		if err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM trade_signals WHERE `+countWhere, countArgs...).Scan(count.target); err != nil {
			return out, err
		}
	}
	return out, nil
}

// AlertChartMarkers reads only the points drawn on the 1m chart. Exact symbol
// and time bounds use both symbol indexes without paginating or counting the
// entire audit log. A substring match would also mix BTCUSDT with WBTCUSDT.
func (s *Store) AlertChartMarkers(ctx context.Context, symbol string, from time.Time) ([]domain.AlertTimelineItem, error) {
	rows, err := s.alerts().QueryContext(ctx, `
 SELECT 'alert' AS kind,trigger_ts AS ts,side,COALESCE(json_extract(payload,'$.reference_price'),0) FROM liquidation_alerts
 WHERE symbol=?1 AND trigger_ts>=?2
 UNION ALL
 SELECT kind,created_ts AS ts,side,COALESCE(json_extract(payload,'$.reference_price'),0) FROM trade_signals
 WHERE symbol=?1 AND created_ts>=?2 AND kind IN ('aggressive','steady')
 ORDER BY ts DESC`, strings.ToUpper(strings.TrimSpace(symbol)), from.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.AlertTimelineItem
	for rows.Next() {
		var item domain.AlertTimelineItem
		var at int64
		var side string
		var price float64
		if err := rows.Scan(&item.Type, &at, &side, &price); err != nil {
			return nil, err
		}
		item.EventAt = time.UnixMilli(at).UTC()
		if item.Type == "alert" {
			item.Alert = &domain.LiquidationAlert{Side: side, ReferencePrice: price}
		} else {
			item.Signal = &domain.TradeSignal{Side: side, ReferencePrice: price}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// AlertTimeline merges alert triggers and the signals produced from them into
// one stable, newest-first cursor stream. kind accepts alert, aggressive,
// steady, value_area, or an empty value for all record types.
func (s *Store) AlertTimeline(ctx context.Context, symbol, kind string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineSince(ctx, symbol, kind, limit, cursor, time.Time{})
}

// AlertTimelineSince is the bounded variant used by the alerts page. A zero
// since keeps the historical store API unbounded for chart and export callers.
func (s *Store) AlertTimelineSince(ctx context.Context, symbol, kind string, limit int, cursor string, since time.Time) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineSinceFiltered(ctx, symbol, kind, "", limit, cursor, since)
}

// AlertTimelineFiltered applies an optional persisted filter-state selection to
// the unified alert and signal stream. An empty filter keeps the legacy API.
func (s *Store) AlertTimelineFiltered(ctx context.Context, symbol, kind, filter string, limit int, cursor string) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineSinceFiltered(ctx, symbol, kind, filter, limit, cursor, time.Time{})
}

// AlertTimelineSinceFiltered is the bounded timeline query used by the alerts
// page. Legacy rows without filter_applied are treated as unfiltered.
func (s *Store) AlertTimelineSinceFiltered(ctx context.Context, symbol, kind, filter string, limit int, cursor string, since time.Time) (domain.AlertTimelinePage, error) {
	return s.AlertTimelineSinceWithNotifications(ctx, symbol, kind, filter, "", limit, cursor, since)
}

// AlertTimelineSinceWithNotifications filters the persisted audit timeline by
// radar filter state and notification outcome. "notified" includes queued or
// sent messages; "not_notified" includes known outcomes without a queued send;
// "unknown" identifies legacy rows without notification metadata.
func (s *Store) AlertTimelineSinceWithNotifications(ctx context.Context, symbol, kind, filter, notification string, limit int, cursor string, since time.Time) (domain.AlertTimelinePage, error) {
	out := domain.AlertTimelinePage{Rows: []domain.AlertTimelineItem{}}
	if limit < 1 || limit > 200 {
		return out, errors.New("invalid timeline limit")
	}
	at, cursorID, err := DecodeCursor(cursor)
	if err != nil {
		return out, err
	}
	if kind != "" && kind != "alert" && kind != domain.SignalAggressive && kind != domain.SignalSteady && kind != domain.SignalValueArea {
		return out, errors.New("invalid timeline kind")
	}
	if filter != "" && filter != "filtered" && filter != "unfiltered" {
		return out, errors.New("invalid timeline filter")
	}
	if notification != "" && notification != "notified" && notification != "not_notified" && notification != "unknown" {
		return out, errors.New("invalid timeline notification filter")
	}
	whereSQL := func(clauses []string) string {
		if len(clauses) == 0 {
			return ""
		}
		return " WHERE " + strings.Join(clauses, " AND ")
	}
	filterClause := ""
	if filter == "filtered" {
		filterClause = "(COALESCE(json_extract(payload,'$.filter_applied'),0)=1 OR COALESCE(json_extract(payload,'$.gamma_ignored'),0)=1)"
	} else if filter == "unfiltered" {
		// Gamma-ignored opening records are filtered decisions too, even when
		// the radar filter flag itself is false. Keep them out of the explicit
		// "unfiltered" view while leaving them visible in the "filtered" view.
		filterClause = "COALESCE(json_extract(payload,'$.filter_applied'),0)=0 AND COALESCE(json_extract(payload,'$.gamma_ignored'),0)=0"
	}
	notificationClause := ""
	switch notification {
	case "notified":
		notificationClause = "COALESCE(json_extract(payload,'$.notify_status'),'') IN ('queued','sent')"
	case "not_notified":
		notificationClause = "COALESCE(json_extract(payload,'$.notify_status'),'')<>'' AND COALESCE(json_extract(payload,'$.notify_status'),'') NOT IN ('queued','sent')"
	case "unknown":
		notificationClause = "COALESCE(json_extract(payload,'$.notify_status'),'')=''"
	}
	type timelineRow struct {
		item   domain.AlertTimelineItem
		sortID string
	}
	loaded := []timelineRow{}
	loadPart := func(query string, partArgs []any) error {
		rows, queryErr := s.alerts().QueryContext(ctx, query, partArgs...)
		if queryErr != nil {
			return queryErr
		}
		for rows.Next() {
			var recordType, sortID string
			var eventMS int64
			var payload []byte
			if queryErr = rows.Scan(&recordType, &eventMS, &sortID, &payload); queryErr != nil {
				_ = rows.Close()
				return queryErr
			}
			item := domain.AlertTimelineItem{Type: recordType, EventAt: time.UnixMilli(eventMS).UTC()}
			if recordType == "alert" {
				item.Alert = &domain.LiquidationAlert{}
				queryErr = json.Unmarshal(payload, item.Alert)
			} else {
				item.Signal = &domain.TradeSignal{}
				queryErr = json.Unmarshal(payload, item.Signal)
			}
			if queryErr != nil {
				_ = rows.Close()
				return fmt.Errorf("decode %s timeline row: %w", recordType, queryErr)
			}
			loaded = append(loaded, timelineRow{item: item, sortID: sortID})
		}
		if queryErr = rows.Err(); queryErr != nil {
			_ = rows.Close()
			return queryErr
		}
		return rows.Close()
	}
	buildPart := func(recordTypeExpr, table, timestampColumn, sortPrefix string, clauses []string, partArgs []any) (string, []any) {
		if !since.IsZero() {
			clauses = append(clauses, timestampColumn+">=?")
			partArgs = append(partArgs, since.UTC().UnixMilli())
		}
		if !at.IsZero() {
			clauses = append(clauses, "("+timestampColumn+"<? OR ("+timestampColumn+"=? AND ('"+sortPrefix+"'||id)<?))")
			partArgs = append(partArgs, at.UnixMilli(), at.UnixMilli(), cursorID)
		}
		query := "SELECT " + recordTypeExpr + " AS record_type," + timestampColumn + " AS event_ts,'" + sortPrefix + "'||id AS sort_id,payload FROM " + table + whereSQL(clauses) + " ORDER BY " + timestampColumn + " DESC,id DESC LIMIT ?"
		partArgs = append(partArgs, limit+1)
		return query, partArgs
	}
	if kind == "" || kind == "alert" {
		clauses := []string{}
		partArgs := []any{}
		if symbol != "" && symbol != "ALL" {
			clauses = append(clauses, "instr(UPPER(symbol),UPPER(?))>0")
			partArgs = append(partArgs, symbol)
		}
		if filterClause != "" {
			clauses = append(clauses, filterClause)
		}
		if notificationClause != "" {
			clauses = append(clauses, notificationClause)
		}
		query, partArgs := buildPart("'alert'", "liquidation_alerts", "trigger_ts", "alert:", clauses, partArgs)
		if err := loadPart(query, partArgs); err != nil {
			return out, err
		}
	}
	if kind == "" || kind == domain.SignalAggressive || kind == domain.SignalSteady || kind == domain.SignalValueArea {
		clauses := []string{}
		partArgs := []any{}
		if symbol != "" && symbol != "ALL" {
			clauses = append(clauses, "instr(UPPER(symbol),UPPER(?))>0")
			partArgs = append(partArgs, symbol)
		}
		if kind == domain.SignalAggressive || kind == domain.SignalSteady || kind == domain.SignalValueArea {
			clauses = append(clauses, "kind=?")
			partArgs = append(partArgs, kind)
		}
		if filterClause != "" {
			clauses = append(clauses, filterClause)
		}
		if notificationClause != "" {
			clauses = append(clauses, notificationClause)
		}
		query, partArgs := buildPart("kind", "trade_signals", "created_ts", "signal:", clauses, partArgs)
		if err := loadPart(query, partArgs); err != nil {
			return out, err
		}
	}
	sort.Slice(loaded, func(i, j int) bool {
		if loaded[i].item.EventAt.Equal(loaded[j].item.EventAt) {
			return loaded[i].sortID > loaded[j].sortID
		}
		return loaded[i].item.EventAt.After(loaded[j].item.EventAt)
	})
	if len(loaded) > limit {
		loaded = loaded[:limit]
		last := loaded[len(loaded)-1]
		out.NextCursor = EncodeCursor(last.item.EventAt, last.sortID)
	}
	for _, row := range loaded {
		out.Rows = append(out.Rows, row.item)
	}

	alertCountWhereParts := []string{}
	alertCountArgs := []any{}
	if symbol != "" && symbol != "ALL" {
		alertCountWhereParts = append(alertCountWhereParts, "instr(UPPER(symbol),UPPER(?))>0")
		alertCountArgs = append(alertCountArgs, symbol)
	}
	if filterClause != "" {
		alertCountWhereParts = append(alertCountWhereParts, filterClause)
	}
	if notificationClause != "" {
		alertCountWhereParts = append(alertCountWhereParts, notificationClause)
	}
	if !since.IsZero() {
		alertCountWhereParts = append(alertCountWhereParts, "trigger_ts>=?")
		alertCountArgs = append(alertCountArgs, since.UTC().UnixMilli())
	}
	alertCountWhere := ""
	if len(alertCountWhereParts) > 0 {
		alertCountWhere = " WHERE " + strings.Join(alertCountWhereParts, " AND ")
	}
	if err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM liquidation_alerts`+alertCountWhere, alertCountArgs...).Scan(&out.AlertCount); err != nil {
		return out, err
	}
	signalCountWhereParts := []string{}
	signalCountArgs := []any{}
	if symbol != "" && symbol != "ALL" {
		signalCountWhereParts = append(signalCountWhereParts, "instr(UPPER(symbol),UPPER(?))>0")
		signalCountArgs = append(signalCountArgs, symbol)
	}
	if filterClause != "" {
		signalCountWhereParts = append(signalCountWhereParts, filterClause)
	}
	if notificationClause != "" {
		signalCountWhereParts = append(signalCountWhereParts, notificationClause)
	}
	if !since.IsZero() {
		signalCountWhereParts = append(signalCountWhereParts, "created_ts>=?")
		signalCountArgs = append(signalCountArgs, since.UTC().UnixMilli())
	}
	for _, count := range []struct {
		kind   string
		target *int64
	}{
		{kind: domain.SignalAggressive, target: &out.AggressiveCount},
		{kind: domain.SignalSteady, target: &out.SteadyCount},
		{kind: domain.SignalValueArea, target: &out.ValueAreaCount},
	} {
		whereParts := append([]string{"kind=?"}, signalCountWhereParts...)
		args := append([]any{count.kind}, signalCountArgs...)
		where := " WHERE " + strings.Join(whereParts, " AND ")
		if err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*) FROM trade_signals`+where, args...).Scan(count.target); err != nil {
			return out, err
		}
	}
	switch kind {
	case "alert":
		out.TotalCount = out.AlertCount
	case domain.SignalAggressive:
		out.TotalCount = out.AggressiveCount
	case domain.SignalSteady:
		out.TotalCount = out.SteadyCount
	case domain.SignalValueArea:
		out.TotalCount = out.ValueAreaCount
	default:
		out.TotalCount = out.AlertCount + out.AggressiveCount + out.SteadyCount + out.ValueAreaCount
	}
	return out, nil
}

// SignalTotals reports the stored signal counts per kind.
func (s *Store) SignalTotals(ctx context.Context) (total, aggressive, steady int64, err error) {
	err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(kind='aggressive'),0),COALESCE(SUM(kind='steady'),0) FROM trade_signals`).Scan(&total, &aggressive, &steady)
	return
}

func (s *Store) SignalTotalsWithValueArea(ctx context.Context) (total, aggressive, steady, valueArea int64, err error) {
	err = s.alerts().QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(kind='aggressive'),0),COALESCE(SUM(kind='steady'),0),COALESCE(SUM(kind='value_area'),0) FROM trade_signals`).Scan(&total, &aggressive, &steady, &valueArea)
	return
}

// ReplaceWatchSymbols stores the current top volume watch list as one snapshot.
func (s *Store) ReplaceWatchSymbols(ctx context.Context, rows []domain.WatchSymbol) error {
	tx, err := s.alerts().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM alert_watch_symbols`); err != nil {
		return err
	}
	for _, row := range rows {
		if row.Symbol == "" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO alert_watch_symbols(symbol,rank,quote_volume_usd,updated_ts) VALUES(?,?,?,?)`, row.Symbol, row.Rank, row.QuoteVolumeUSD, row.UpdatedAt.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WatchSymbols reads the last persisted watch list ordered by rank.
func (s *Store) WatchSymbols(ctx context.Context) ([]domain.WatchSymbol, error) {
	rows, err := s.alerts().QueryContext(ctx, `SELECT symbol,rank,quote_volume_usd,updated_ts FROM alert_watch_symbols ORDER BY rank,symbol`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.WatchSymbol{}
	for rows.Next() {
		var row domain.WatchSymbol
		var updated int64
		if err = rows.Scan(&row.Symbol, &row.Rank, &row.QuoteVolumeUSD, &updated); err != nil {
			return nil, err
		}
		row.UpdatedAt = time.UnixMilli(updated).UTC()
		out = append(out, row)
	}
	return out, rows.Err()
}

// AlertSettings reads the persisted notification settings. The boolean reports
// whether a row exists, so the caller can fall back to environment defaults. The
// bot token never leaves this function unmasked to other layers than the notifier.
func (s *Store) AlertSettings(ctx context.Context) (domain.NotificationSettings, bool, error) {
	var out domain.NotificationSettings
	var enabled, alerts, aggressive, steady, valueArea, extraBTC, orderAlerts, orderAggressive, orderSteady, orderValueArea, orderAlertsClose, orderAggressiveClose, orderSteadyClose, orderValueAreaClose int
	var token, chatID string
	var updated int64
	err := s.alerts().QueryRowContext(ctx, `SELECT telegram_enabled,telegram_token,telegram_chat_id,notify_alerts,notify_aggressive,notify_steady,notify_value_area,notify_extra_btc,order_alerts,order_aggressive,order_steady,order_value_area,order_alerts_close,order_aggressive_close,order_steady_close,order_value_area_close,updated_ts FROM alert_settings WHERE id=1`).
		Scan(&enabled, &token, &chatID, &alerts, &aggressive, &steady, &valueArea, &extraBTC, &orderAlerts, &orderAggressive, &orderSteady, &orderValueArea, &orderAlertsClose, &orderAggressiveClose, &orderSteadyClose, &orderValueAreaClose, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out = domain.NotificationSettings{TelegramEnabled: enabled != 0, TelegramToken: token, TelegramChatID: chatID, NotifyAlerts: alerts != 0, NotifyAggressive: aggressive != 0, NotifySteady: steady != 0, NotifyValueArea: valueArea != 0, NotifyExtraBTC: extraBTC != 0, OrderAlerts: orderAlerts != 0, OrderAggressive: orderAggressive != 0, OrderSteady: orderSteady != 0, OrderValueArea: orderValueArea != 0, OrderAlertsClose: orderAlertsClose != 0, OrderAggressiveClose: orderAggressiveClose != 0, OrderSteadyClose: orderSteadyClose != 0, OrderValueAreaClose: orderValueAreaClose != 0, UpdatedAt: time.UnixMilli(updated).UTC()}
	return out, true, nil
}

// SaveAlertSettings stores the settings as the single row the alert page manages.
func (s *Store) SaveAlertSettings(ctx context.Context, in domain.NotificationSettings) error {
	_, err := s.alerts().ExecContext(ctx, `INSERT INTO alert_settings(id,telegram_enabled,telegram_token,telegram_chat_id,notify_alerts,notify_aggressive,notify_steady,notify_value_area,notify_extra_btc,order_alerts,order_aggressive,order_steady,order_value_area,order_alerts_close,order_aggressive_close,order_steady_close,order_value_area_close,updated_ts) VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET telegram_enabled=excluded.telegram_enabled,telegram_token=excluded.telegram_token,telegram_chat_id=excluded.telegram_chat_id,notify_alerts=excluded.notify_alerts,notify_aggressive=excluded.notify_aggressive,notify_steady=excluded.notify_steady,notify_value_area=excluded.notify_value_area,notify_extra_btc=excluded.notify_extra_btc,order_alerts=excluded.order_alerts,order_aggressive=excluded.order_aggressive,order_steady=excluded.order_steady,order_value_area=excluded.order_value_area,order_alerts_close=excluded.order_alerts_close,order_aggressive_close=excluded.order_aggressive_close,order_steady_close=excluded.order_steady_close,order_value_area_close=excluded.order_value_area_close,updated_ts=excluded.updated_ts`,
		boolInt(in.TelegramEnabled), in.TelegramToken, in.TelegramChatID, boolInt(in.NotifyAlerts), boolInt(in.NotifyAggressive), boolInt(in.NotifySteady), boolInt(in.NotifyValueArea), boolInt(in.NotifyExtraBTC), boolInt(in.OrderAlerts), boolInt(in.OrderAggressive), boolInt(in.OrderSteady), boolInt(in.OrderValueArea), boolInt(in.OrderAlertsClose), boolInt(in.OrderAggressiveClose), boolInt(in.OrderSteadyClose), boolInt(in.OrderValueAreaClose), time.Now().UTC().UnixMilli())
	return err
}

// AlertSettingsForTenant reads the settings owned by one authenticated tenant.
// An empty tenant preserves the legacy administrator row for old callers.
func (s *Store) AlertSettingsForTenant(ctx context.Context, tenantID string) (domain.NotificationSettings, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return s.AlertSettings(ctx)
	}
	var out domain.NotificationSettings
	var enabled, alerts, aggressive, steady, valueArea, extraBTC, orderAlerts, orderAggressive, orderSteady, orderValueArea, orderAlertsClose, orderAggressiveClose, orderSteadyClose, orderValueAreaClose int
	var token, chatID string
	var updated int64
	err := s.alerts().QueryRowContext(ctx, `SELECT telegram_enabled,telegram_token,telegram_chat_id,notify_alerts,notify_aggressive,notify_steady,notify_value_area,notify_extra_btc,order_alerts,order_aggressive,order_steady,order_value_area,order_alerts_close,order_aggressive_close,order_steady_close,order_value_area_close,updated_ts FROM alert_tenant_settings WHERE tenant_id=?`, tenantID).
		Scan(&enabled, &token, &chatID, &alerts, &aggressive, &steady, &valueArea, &extraBTC, &orderAlerts, &orderAggressive, &orderSteady, &orderValueArea, &orderAlertsClose, &orderAggressiveClose, &orderSteadyClose, &orderValueAreaClose, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out = domain.NotificationSettings{TelegramEnabled: enabled != 0, TelegramToken: token, TelegramChatID: chatID, NotifyAlerts: alerts != 0, NotifyAggressive: aggressive != 0, NotifySteady: steady != 0, NotifyValueArea: valueArea != 0, NotifyExtraBTC: extraBTC != 0, OrderAlerts: orderAlerts != 0, OrderAggressive: orderAggressive != 0, OrderSteady: orderSteady != 0, OrderValueArea: orderValueArea != 0, OrderAlertsClose: orderAlertsClose != 0, OrderAggressiveClose: orderAggressiveClose != 0, OrderSteadyClose: orderSteadyClose != 0, OrderValueAreaClose: orderValueAreaClose != 0, UpdatedAt: time.UnixMilli(updated).UTC()}
	return out, true, nil
}

// SaveAlertSettingsForTenant stores settings for one authenticated tenant.
func (s *Store) SaveAlertSettingsForTenant(ctx context.Context, tenantID string, in domain.NotificationSettings) error {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return s.SaveAlertSettings(ctx, in)
	}
	_, err := s.alerts().ExecContext(ctx, `INSERT INTO alert_tenant_settings(tenant_id,telegram_enabled,telegram_token,telegram_chat_id,notify_alerts,notify_aggressive,notify_steady,notify_value_area,notify_extra_btc,order_alerts,order_aggressive,order_steady,order_value_area,order_alerts_close,order_aggressive_close,order_steady_close,order_value_area_close,updated_ts) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(tenant_id) DO UPDATE SET telegram_enabled=excluded.telegram_enabled,telegram_token=excluded.telegram_token,telegram_chat_id=excluded.telegram_chat_id,notify_alerts=excluded.notify_alerts,notify_aggressive=excluded.notify_aggressive,notify_steady=excluded.notify_steady,notify_value_area=excluded.notify_value_area,notify_extra_btc=excluded.notify_extra_btc,order_alerts=excluded.order_alerts,order_aggressive=excluded.order_aggressive,order_steady=excluded.order_steady,order_value_area=excluded.order_value_area,order_alerts_close=excluded.order_alerts_close,order_aggressive_close=excluded.order_aggressive_close,order_steady_close=excluded.order_steady_close,order_value_area_close=excluded.order_value_area_close,updated_ts=excluded.updated_ts`,
		tenantID, boolInt(in.TelegramEnabled), in.TelegramToken, in.TelegramChatID, boolInt(in.NotifyAlerts), boolInt(in.NotifyAggressive), boolInt(in.NotifySteady), boolInt(in.NotifyValueArea), boolInt(in.NotifyExtraBTC), boolInt(in.OrderAlerts), boolInt(in.OrderAggressive), boolInt(in.OrderSteady), boolInt(in.OrderValueArea), boolInt(in.OrderAlertsClose), boolInt(in.OrderAggressiveClose), boolInt(in.OrderSteadyClose), boolInt(in.OrderValueAreaClose), time.Now().UTC().UnixMilli())
	return err
}

// AlertStrategySettings reads the single persisted row managed by the alert
// strategy form. A missing row means the environment/default values are active.
func (s *Store) AlertStrategySettings(ctx context.Context) (domain.AlertStrategySettings, bool, error) {
	var out domain.AlertStrategySettings
	var window, vwapFilter, donchianFilter, valueAreaFilter, blockOpen0800To0900, blockOpen1600To1700, blockOpen2130To2230 int
	var updated int64
	err := s.alerts().QueryRowContext(ctx, `SELECT window_minutes,btc_usd,eth_usd,other_usd,vwap_range_hours,vwap_min_drawdown_pct,vwap_donchian_pct,vwap_filter_enabled,donchian_filter_enabled,value_area_filter_enabled,block_open_0800_0900,block_open_1600_1700,block_open_2130_2230,value_area_start_minute,value_area_end_minute,updated_ts FROM alert_strategy_settings WHERE id=1`).
		Scan(&window, &out.BTCUSD, &out.ETHUSD, &out.OtherUSD, &out.VWAPRangeHours, &out.VWAPMinDrawdownPct, &out.VWAPDonchianPct, &vwapFilter, &donchianFilter, &valueAreaFilter, &blockOpen0800To0900, &blockOpen1600To1700, &blockOpen2130To2230, &out.ValueAreaStartMinute, &out.ValueAreaEndMinute, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out.WindowMinutes = window
	out.VWAPFilterEnabled = vwapFilter != 0
	out.DonchianFilterEnabled = donchianFilter != 0
	out.ValueAreaFilterEnabled = valueAreaFilter != 0
	out.BlockOpen0800To0900 = blockOpen0800To0900 != 0
	out.BlockOpen1600To1700 = blockOpen1600To1700 != 0
	out.BlockOpen2130To2230 = blockOpen2130To2230 != 0
	out.UpdatedAt = time.UnixMilli(updated).UTC()
	return out, true, nil
}

// SaveAlertStrategySettings stores the editable threshold and rolling-window
// parameters as a single row.
func (s *Store) SaveAlertStrategySettings(ctx context.Context, in domain.AlertStrategySettings) error {
	_, err := s.alerts().ExecContext(ctx, `INSERT INTO alert_strategy_settings(id,window_minutes,btc_usd,eth_usd,other_usd,vwap_range_hours,vwap_min_drawdown_pct,vwap_donchian_pct,vwap_filter_enabled,donchian_filter_enabled,value_area_filter_enabled,block_open_0800_0900,block_open_1600_1700,block_open_2130_2230,value_area_start_minute,value_area_end_minute,updated_ts) VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET window_minutes=excluded.window_minutes,btc_usd=excluded.btc_usd,eth_usd=excluded.eth_usd,other_usd=excluded.other_usd,vwap_range_hours=excluded.vwap_range_hours,vwap_min_drawdown_pct=excluded.vwap_min_drawdown_pct,vwap_donchian_pct=excluded.vwap_donchian_pct,vwap_filter_enabled=excluded.vwap_filter_enabled,donchian_filter_enabled=excluded.donchian_filter_enabled,value_area_filter_enabled=excluded.value_area_filter_enabled,block_open_0800_0900=excluded.block_open_0800_0900,block_open_1600_1700=excluded.block_open_1600_1700,block_open_2130_2230=excluded.block_open_2130_2230,value_area_start_minute=excluded.value_area_start_minute,value_area_end_minute=excluded.value_area_end_minute,updated_ts=excluded.updated_ts`,
		in.WindowMinutes, in.BTCUSD, in.ETHUSD, in.OtherUSD, in.VWAPRangeHours, in.VWAPMinDrawdownPct, in.VWAPDonchianPct, boolInt(in.VWAPFilterEnabled), boolInt(in.DonchianFilterEnabled), boolInt(in.ValueAreaFilterEnabled), boolInt(in.BlockOpen0800To0900), boolInt(in.BlockOpen1600To1700), boolInt(in.BlockOpen2130To2230), in.ValueAreaStartMinute, in.ValueAreaEndMinute, time.Now().UTC().UnixMilli())
	return err
}

// AlertStrategySettingsForTenant reads the editable strategy values for one
// tenant. The empty tenant keeps the original singleton row.
func (s *Store) AlertStrategySettingsForTenant(ctx context.Context, tenantID string) (domain.AlertStrategySettings, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return s.AlertStrategySettings(ctx)
	}
	var out domain.AlertStrategySettings
	var vwapFilter, donchianFilter, valueAreaFilter, blockOpen0800To0900, blockOpen1600To1700, blockOpen2130To2230 int
	var updated int64
	err := s.alerts().QueryRowContext(ctx, `SELECT window_minutes,btc_usd,eth_usd,other_usd,vwap_range_hours,vwap_min_drawdown_pct,vwap_donchian_pct,vwap_filter_enabled,donchian_filter_enabled,value_area_filter_enabled,block_open_0800_0900,block_open_1600_1700,block_open_2130_2230,value_area_start_minute,value_area_end_minute,updated_ts FROM alert_tenant_strategy_settings WHERE tenant_id=?`, tenantID).
		Scan(&out.WindowMinutes, &out.BTCUSD, &out.ETHUSD, &out.OtherUSD, &out.VWAPRangeHours, &out.VWAPMinDrawdownPct, &out.VWAPDonchianPct, &vwapFilter, &donchianFilter, &valueAreaFilter, &blockOpen0800To0900, &blockOpen1600To1700, &blockOpen2130To2230, &out.ValueAreaStartMinute, &out.ValueAreaEndMinute, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out.UpdatedAt = time.UnixMilli(updated).UTC()
	out.VWAPFilterEnabled = vwapFilter != 0
	out.DonchianFilterEnabled = donchianFilter != 0
	out.ValueAreaFilterEnabled = valueAreaFilter != 0
	out.BlockOpen0800To0900 = blockOpen0800To0900 != 0
	out.BlockOpen1600To1700 = blockOpen1600To1700 != 0
	out.BlockOpen2130To2230 = blockOpen2130To2230 != 0
	return out, true, nil
}

// SaveAlertStrategySettingsForTenant stores strategy values for one tenant.
func (s *Store) SaveAlertStrategySettingsForTenant(ctx context.Context, tenantID string, in domain.AlertStrategySettings) error {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return s.SaveAlertStrategySettings(ctx, in)
	}
	_, err := s.alerts().ExecContext(ctx, `INSERT INTO alert_tenant_strategy_settings(tenant_id,window_minutes,btc_usd,eth_usd,other_usd,vwap_range_hours,vwap_min_drawdown_pct,vwap_donchian_pct,vwap_filter_enabled,donchian_filter_enabled,value_area_filter_enabled,block_open_0800_0900,block_open_1600_1700,block_open_2130_2230,value_area_start_minute,value_area_end_minute,updated_ts) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(tenant_id) DO UPDATE SET window_minutes=excluded.window_minutes,btc_usd=excluded.btc_usd,eth_usd=excluded.eth_usd,other_usd=excluded.other_usd,vwap_range_hours=excluded.vwap_range_hours,vwap_min_drawdown_pct=excluded.vwap_min_drawdown_pct,vwap_donchian_pct=excluded.vwap_donchian_pct,vwap_filter_enabled=excluded.vwap_filter_enabled,donchian_filter_enabled=excluded.donchian_filter_enabled,value_area_filter_enabled=excluded.value_area_filter_enabled,block_open_0800_0900=excluded.block_open_0800_0900,block_open_1600_1700=excluded.block_open_1600_1700,block_open_2130_2230=excluded.block_open_2130_2230,value_area_start_minute=excluded.value_area_start_minute,value_area_end_minute=excluded.value_area_end_minute,updated_ts=excluded.updated_ts`,
		tenantID, in.WindowMinutes, in.BTCUSD, in.ETHUSD, in.OtherUSD, in.VWAPRangeHours, in.VWAPMinDrawdownPct, in.VWAPDonchianPct, boolInt(in.VWAPFilterEnabled), boolInt(in.DonchianFilterEnabled), boolInt(in.ValueAreaFilterEnabled), boolInt(in.BlockOpen0800To0900), boolInt(in.BlockOpen1600To1700), boolInt(in.BlockOpen2130To2230), in.ValueAreaStartMinute, in.ValueAreaEndMinute, time.Now().UTC().UnixMilli())
	return err
}

// RecentLiquidationEvents loads stored liquidations oldest first. The alert engine
// replays them after a restart so rolling windows and open cycles keep running.
func (s *Store) RecentLiquidationEvents(ctx context.Context, since time.Time, limit int) ([]domain.LiquidationEvent, error) {
	if limit < 1 || limit > 200000 {
		return nil, errors.New("invalid liquidation read limit")
	}
	rows, err := s.liquidations().QueryContext(ctx, `SELECT id,exchange,symbol,position_side,event_ts,received_ts,price,quantity,notional_usd,coverage FROM liquidations WHERE exchange='binance' AND event_ts>=? ORDER BY event_ts ASC,id ASC LIMIT ?`, since.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.LiquidationEvent{}
	for rows.Next() {
		var e domain.LiquidationEvent
		var eventTS, receivedTS int64
		if err = rows.Scan(&e.ID, &e.Exchange, &e.Symbol, &e.PositionSide, &eventTS, &receivedTS, &e.Price, &e.Quantity, &e.NotionalUSD, &e.Coverage); err != nil {
			return nil, err
		}
		e.EventTime, e.ReceivedAt = time.UnixMilli(eventTS).UTC(), time.UnixMilli(receivedTS).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// LiquidationEventsForSymbol returns the raw events needed to replay one pair's
// chart with a different strategy configuration. Rows are oldest first so the
// alert state machine sees the same ordering as the live stream.
func (s *Store) LiquidationEventsForSymbol(ctx context.Context, symbol string, since time.Time, limit int) ([]domain.LiquidationEvent, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, errors.New("symbol is required")
	}
	if limit < 1 || limit > 200000 {
		return nil, errors.New("invalid liquidation replay limit")
	}
	rows, err := s.liquidations().QueryContext(ctx, `SELECT id,exchange,symbol,position_side,event_ts,received_ts,price,quantity,notional_usd,coverage FROM liquidations WHERE exchange='binance' AND symbol=? AND event_ts>=? ORDER BY event_ts ASC,id ASC LIMIT ?`, strings.ToUpper(strings.TrimSpace(symbol)), since.UTC().UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.LiquidationEvent{}
	for rows.Next() {
		var event domain.LiquidationEvent
		var eventTS, receivedTS int64
		if err = rows.Scan(&event.ID, &event.Exchange, &event.Symbol, &event.PositionSide, &eventTS, &receivedTS, &event.Price, &event.Quantity, &event.NotionalUSD, &event.Coverage); err != nil {
			return nil, err
		}
		event.EventTime = time.UnixMilli(eventTS).UTC()
		event.ReceivedAt = time.UnixMilli(receivedTS).UTC()
		out = append(out, event)
	}
	return out, rows.Err()
}

// PruneAlerts deletes alert and signal rows older than the retention horizon in
// small batches, mirroring how the liquidation history is pruned.
func (s *Store) PruneAlerts(ctx context.Context, before time.Time) error {
	cutoff := before.UTC().UnixMilli()
	for _, target := range []struct {
		table, column string
	}{
		{"liquidation_alerts", "trigger_ts"},
		{"trade_signals", "created_ts"},
	} {
		if _, err := s.pruneBatches(ctx, target.table, target.column, cutoff); err != nil {
			return err
		}
	}
	return nil
}

// AlertOldestTime reports the oldest stored alert, so the page can show the range
// of data available for backtesting.
func (s *Store) AlertOldestTime(ctx context.Context) (time.Time, error) {
	var oldest sql.NullInt64
	if err := s.alerts().QueryRowContext(ctx, `SELECT MIN(trigger_ts) FROM liquidation_alerts`).Scan(&oldest); err != nil {
		return time.Time{}, err
	}
	if !oldest.Valid {
		return time.Time{}, nil
	}
	return time.UnixMilli(oldest.Int64).UTC(), nil
}
