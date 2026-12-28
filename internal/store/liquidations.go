package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
)

func (s *Store) liquidations() *sql.DB {
	if s.liquidationDB != nil {
		return s.liquidationDB
	}
	return s.market()
}

// Only a completed migration selects the sibling database. Never create a
// blank file or silently resume writing to the old table after a split.
func (s *Store) openLiquidations(marketPath string, readOnly bool) error {
	var split int
	if err := s.market().QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='market_liquidation_split')").Scan(&split); err != nil || split == 0 {
		return err
	}
	var expected string
	if err := s.market().QueryRow("SELECT generation FROM market_liquidation_split").Scan(&expected); err != nil {
		return err
	}
	mode := "?mode=rw&_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	if readOnly {
		mode = "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
	}
	path := filepath.Join(filepath.Dir(marketPath), "liquidations.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+mode)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	var actual string
	if err := db.QueryRow("SELECT generation FROM liquidation_generation").Scan(&actual); err != nil {
		db.Close()
		return fmt.Errorf("open liquidation database: %w", err)
	}
	if expected == "" || actual != expected {
		db.Close()
		return fmt.Errorf("liquidation database generation mismatch")
	}
	if _, err := db.Exec("SELECT id,exchange,symbol,position_side,event_ts,received_ts,price,quantity,notional_usd,coverage FROM liquidations LIMIT 0"); err != nil {
		db.Close()
		return err
	}
	s.liquidationDB = db
	return nil
}
