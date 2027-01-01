package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/authn"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/volumeprofile"
	_ "modernc.org/sqlite"
)

type Store struct {
	db            *sql.DB
	marketDB      *sql.DB
	liquidationDB *sql.DB
	alertsDB      *sql.DB
	optionsDB     *sql.DB
	volumeDB      *sql.DB
	modelsDB      *sql.DB
	settingsDB    *sql.DB
	authDB        *sql.DB

	legacyVolumeSnapshots bool // OpenReadOnly cannot add the nullable POC column.

	volumeStatementsMu sync.Mutex
	volumeLevelUpsert  *sql.Stmt
	volumeCursorSelect *sql.Stmt
	volumeCursorUpsert *sql.Stmt
}

func Open(path string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, "", "", "", "", "", "", "")
}

// OpenReadOnly opens an existing database without changing its journal mode or
// running schema migrations. It is intended for short-lived history reads
// where another process may be actively writing to the database.
func OpenReadOnly(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Clean(path))+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db, marketDB: db, alertsDB: db, optionsDB: db, volumeDB: db, modelsDB: db, settingsDB: db, authDB: db}
	if err := s.openLiquidations(path, true); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.legacyVolumeSnapshots = !hasColumnOn(context.Background(), db, "volume_profile_snapshots", "poc")
	return s, nil
}

// OpenWithMarketDatabase keeps the unified database as the default while
// allowing market-data methods to use a separately migrated SQLite file.
func OpenWithMarketDatabase(path, marketPath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, "", "", "", "", "", "")
}

// OpenWithMarketAndAlertsDatabase opens the unified store plus any separately
// migrated market-data and alert-history databases. Empty paths keep the
// corresponding tables on the unified database for legacy deployments and
// tenant-local stores.
func OpenWithMarketAndAlertsDatabase(path, marketPath, alertsPath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, "", "", "", "", "")
}

// OpenWithMarketAndAlertsAndOptionsDatabase opens the unified store plus any
// separately migrated market-data, alert-history, and options/Gamma databases.
// Empty paths keep the corresponding tables on the unified database for legacy
// deployments and tenant-local stores.
func OpenWithMarketAndAlertsAndOptionsDatabase(path, marketPath, alertsPath, optionsPath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, optionsPath, "", "", "", "")
}

// OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase opens the unified store
// plus any separately migrated market-data, alert-history, options/Gamma, and
// volume-profile databases. Empty paths keep the corresponding tables on the
// unified database for legacy deployments and tenant-local stores.
func OpenWithMarketAndAlertsAndOptionsAndVolumeDatabase(path, marketPath, alertsPath, optionsPath, volumePath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, optionsPath, volumePath, "", "", "")
}

// OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsDatabase opens the
// unified store plus any separately migrated market-data, alert-history,
// options/Gamma, volume-profile, and model-result databases. Empty paths keep
// the corresponding tables on the unified database for legacy deployments and
// tenant-local stores.
func OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsDatabase(path, marketPath, alertsPath, optionsPath, volumePath, modelsPath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, optionsPath, volumePath, modelsPath, "", "")
}

// OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsDatabase opens
// the unified store plus all optional standalone module databases. Empty paths
// keep the corresponding tables on the unified database for legacy deployments
// and tenant-local stores.
func OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsDatabase(path, marketPath, alertsPath, optionsPath, volumePath, modelsPath, settingsPath string) (*Store, error) {
	return OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, optionsPath, volumePath, modelsPath, settingsPath, "")
}

// OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase
// opens the unified store plus all optional standalone module databases. Empty
// paths keep the corresponding tables on the unified database for legacy
// deployments and tenant-local stores.
func OpenWithMarketAndAlertsAndOptionsAndVolumeAndModelsAndSettingsAndAuthDatabase(path, marketPath, alertsPath, optionsPath, volumePath, modelsPath, settingsPath, authPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, err
	}
	// The unified application database is shared by market, alert, Gamma, and
	// TVBot writes. Keep one connection so SQLite never has two in-process
	// writers competing for the same WAL, and use NORMAL sync in WAL mode to
	// avoid a full fsync for every short transaction while retaining atomicity.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db, marketDB: db, alertsDB: db, optionsDB: db, volumeDB: db, modelsDB: db, settingsDB: db, authDB: db}
	marketPath = strings.TrimSpace(marketPath)
	if marketPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		marketAbs, marketErr := filepath.Abs(marketPath)
		if mainErr != nil || marketErr != nil {
			_ = db.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			return nil, marketErr
		}
		if mainAbs != marketAbs {
			if err := os.MkdirAll(filepath.Dir(marketPath), 0750); err != nil {
				_ = db.Close()
				return nil, err
			}
			marketDB, err := sql.Open("sqlite", marketPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
			if err != nil {
				_ = db.Close()
				return nil, err
			}
			marketDB.SetMaxOpenConns(1)
			marketDB.SetMaxIdleConns(1)
			s.marketDB = marketDB
		}
	}
	alertsPath = strings.TrimSpace(alertsPath)
	if alertsPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		if mainErr != nil || alertsErr != nil || (marketPath != "" && marketErr != nil) {
			_ = db.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if alertsErr != nil {
				return nil, alertsErr
			}
			return nil, marketErr
		}
		if alertsAbs == mainAbs || (marketPath != "" && alertsAbs == marketAbs) {
			_ = db.Close()
			return nil, fmt.Errorf("alerts database must differ from application and market databases")
		}
		if err := os.MkdirAll(filepath.Dir(alertsPath), 0750); err != nil {
			_ = db.Close()
			return nil, err
		}
		alertsDB, err := sql.Open("sqlite", alertsPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		alertsDB.SetMaxOpenConns(1)
		alertsDB.SetMaxIdleConns(1)
		s.alertsDB = alertsDB
	}
	optionsPath = strings.TrimSpace(optionsPath)
	if optionsPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		optionsAbs, optionsErr := filepath.Abs(optionsPath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		if mainErr != nil || optionsErr != nil || (marketPath != "" && marketErr != nil) || (alertsPath != "" && alertsErr != nil) {
			_ = s.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if optionsErr != nil {
				return nil, optionsErr
			}
			if marketPath != "" && marketErr != nil {
				return nil, marketErr
			}
			return nil, alertsErr
		}
		if optionsAbs == mainAbs || (marketPath != "" && optionsAbs == marketAbs) || (alertsPath != "" && optionsAbs == alertsAbs) {
			_ = s.Close()
			return nil, fmt.Errorf("options database must differ from application, market, and alerts databases")
		}
		if err := os.MkdirAll(filepath.Dir(optionsPath), 0750); err != nil {
			_ = s.Close()
			return nil, err
		}
		optionsDB, err := sql.Open("sqlite", optionsPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		optionsDB.SetMaxOpenConns(1)
		optionsDB.SetMaxIdleConns(1)
		s.optionsDB = optionsDB
	}
	volumePath = strings.TrimSpace(volumePath)
	if volumePath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		volumeAbs, volumeErr := filepath.Abs(volumePath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		optionsAbs, optionsErr := filepath.Abs(optionsPath)
		if mainErr != nil || volumeErr != nil || (marketPath != "" && marketErr != nil) || (alertsPath != "" && alertsErr != nil) || (optionsPath != "" && optionsErr != nil) {
			_ = s.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if volumeErr != nil {
				return nil, volumeErr
			}
			if marketPath != "" && marketErr != nil {
				return nil, marketErr
			}
			if alertsPath != "" && alertsErr != nil {
				return nil, alertsErr
			}
			return nil, optionsErr
		}
		if volumeAbs == mainAbs || (marketPath != "" && volumeAbs == marketAbs) || (alertsPath != "" && volumeAbs == alertsAbs) || (optionsPath != "" && volumeAbs == optionsAbs) {
			_ = s.Close()
			return nil, fmt.Errorf("volume database must differ from application, market, alerts, and options databases")
		}
		if err := os.MkdirAll(filepath.Dir(volumePath), 0750); err != nil {
			_ = s.Close()
			return nil, err
		}
		volumeDB, err := sql.Open("sqlite", volumePath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		volumeDB.SetMaxOpenConns(1)
		volumeDB.SetMaxIdleConns(1)
		s.volumeDB = volumeDB
	}
	modelsPath = strings.TrimSpace(modelsPath)
	if modelsPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		modelsAbs, modelsErr := filepath.Abs(modelsPath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		optionsAbs, optionsErr := filepath.Abs(optionsPath)
		volumeAbs, volumeErr := filepath.Abs(volumePath)
		if mainErr != nil || modelsErr != nil || (marketPath != "" && marketErr != nil) || (alertsPath != "" && alertsErr != nil) || (optionsPath != "" && optionsErr != nil) || (volumePath != "" && volumeErr != nil) {
			_ = s.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if modelsErr != nil {
				return nil, modelsErr
			}
			if marketPath != "" && marketErr != nil {
				return nil, marketErr
			}
			if alertsPath != "" && alertsErr != nil {
				return nil, alertsErr
			}
			if optionsPath != "" && optionsErr != nil {
				return nil, optionsErr
			}
			return nil, volumeErr
		}
		if modelsAbs == mainAbs || (marketPath != "" && modelsAbs == marketAbs) || (alertsPath != "" && modelsAbs == alertsAbs) || (optionsPath != "" && modelsAbs == optionsAbs) || (volumePath != "" && modelsAbs == volumeAbs) {
			_ = s.Close()
			return nil, fmt.Errorf("models database must differ from application, market, alerts, options, and volume databases")
		}
		if err := os.MkdirAll(filepath.Dir(modelsPath), 0750); err != nil {
			_ = s.Close()
			return nil, err
		}
		modelsDB, err := sql.Open("sqlite", modelsPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		modelsDB.SetMaxOpenConns(1)
		modelsDB.SetMaxIdleConns(1)
		s.modelsDB = modelsDB
	}
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		settingsAbs, settingsErr := filepath.Abs(settingsPath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		optionsAbs, optionsErr := filepath.Abs(optionsPath)
		volumeAbs, volumeErr := filepath.Abs(volumePath)
		modelsAbs, modelsErr := filepath.Abs(modelsPath)
		if mainErr != nil || settingsErr != nil || (marketPath != "" && marketErr != nil) || (alertsPath != "" && alertsErr != nil) || (optionsPath != "" && optionsErr != nil) || (volumePath != "" && volumeErr != nil) || (modelsPath != "" && modelsErr != nil) {
			_ = s.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if settingsErr != nil {
				return nil, settingsErr
			}
			if marketPath != "" && marketErr != nil {
				return nil, marketErr
			}
			if alertsPath != "" && alertsErr != nil {
				return nil, alertsErr
			}
			if optionsPath != "" && optionsErr != nil {
				return nil, optionsErr
			}
			if volumePath != "" && volumeErr != nil {
				return nil, volumeErr
			}
			return nil, modelsErr
		}
		if settingsAbs == mainAbs || (marketPath != "" && settingsAbs == marketAbs) || (alertsPath != "" && settingsAbs == alertsAbs) || (optionsPath != "" && settingsAbs == optionsAbs) || (volumePath != "" && settingsAbs == volumeAbs) || (modelsPath != "" && settingsAbs == modelsAbs) {
			_ = s.Close()
			return nil, fmt.Errorf("settings database must differ from application, market, alerts, options, volume, and models databases")
		}
		if err := os.MkdirAll(filepath.Dir(settingsPath), 0750); err != nil {
			_ = s.Close()
			return nil, err
		}
		settingsDB, err := sql.Open("sqlite", settingsPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		settingsDB.SetMaxOpenConns(1)
		settingsDB.SetMaxIdleConns(1)
		s.settingsDB = settingsDB
	}
	authPath = strings.TrimSpace(authPath)
	if authPath != "" {
		mainAbs, mainErr := filepath.Abs(path)
		authAbs, authErr := filepath.Abs(authPath)
		marketAbs, marketErr := filepath.Abs(marketPath)
		alertsAbs, alertsErr := filepath.Abs(alertsPath)
		optionsAbs, optionsErr := filepath.Abs(optionsPath)
		volumeAbs, volumeErr := filepath.Abs(volumePath)
		modelsAbs, modelsErr := filepath.Abs(modelsPath)
		settingsAbs, settingsErr := filepath.Abs(settingsPath)
		if mainErr != nil || authErr != nil || (marketPath != "" && marketErr != nil) || (alertsPath != "" && alertsErr != nil) || (optionsPath != "" && optionsErr != nil) || (volumePath != "" && volumeErr != nil) || (modelsPath != "" && modelsErr != nil) || (settingsPath != "" && settingsErr != nil) {
			_ = s.Close()
			if mainErr != nil {
				return nil, mainErr
			}
			if authErr != nil {
				return nil, authErr
			}
			if marketPath != "" && marketErr != nil {
				return nil, marketErr
			}
			if alertsPath != "" && alertsErr != nil {
				return nil, alertsErr
			}
			if optionsPath != "" && optionsErr != nil {
				return nil, optionsErr
			}
			if volumePath != "" && volumeErr != nil {
				return nil, volumeErr
			}
			if modelsPath != "" && modelsErr != nil {
				return nil, modelsErr
			}
			return nil, settingsErr
		}
		if authAbs == mainAbs || (marketPath != "" && authAbs == marketAbs) || (alertsPath != "" && authAbs == alertsAbs) || (optionsPath != "" && authAbs == optionsAbs) || (volumePath != "" && authAbs == volumeAbs) || (modelsPath != "" && authAbs == modelsAbs) || (settingsPath != "" && authAbs == settingsAbs) {
			_ = s.Close()
			return nil, fmt.Errorf("auth database must differ from application, market, alerts, options, volume, models, and settings databases")
		}
		if err := os.MkdirAll(filepath.Dir(authPath), 0750); err != nil {
			_ = s.Close()
			return nil, err
		}
		authDB, err := sql.Open("sqlite", authPath+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)")
		if err != nil {
			_ = s.Close()
			return nil, err
		}
		authDB.SetMaxOpenConns(1)
		authDB.SetMaxIdleConns(1)
		s.authDB = authDB
	}
	if err = s.migrate(context.Background()); err != nil {
		_ = s.Close()
		return nil, err
	}
	if s.marketDB != s.db {
		if err = s.openLiquidations(marketPath, false); err != nil {
			_ = s.Close()
			return nil, err
		}
		if err = s.migrateMarket(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.alertsDB != s.db {
		if err = s.migrateAlertHistory(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.optionsDB != s.db {
		if err = s.migrateOptionGamma(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.volumeDB != s.db {
		if err = s.migrateVolumeProfile(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.modelsDB != s.db {
		if err = s.migrateModelResults(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.settingsDB != s.db {
		if err = s.migrateSettingsState(context.Background()); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	if s.authDB != s.db {
		if err = migrateAuthState(context.Background(), s.authDB); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) market() *sql.DB {
	if s == nil || s.marketDB == nil {
		return s.db
	}
	return s.marketDB
}

func (s *Store) alerts() *sql.DB {
	if s == nil || s.alertsDB == nil {
		return s.db
	}
	return s.alertsDB
}

func (s *Store) options() *sql.DB {
	if s == nil || s.optionsDB == nil {
		return s.db
	}
	return s.optionsDB
}

func (s *Store) volume() *sql.DB {
	if s == nil || s.volumeDB == nil {
		return s.db
	}
	return s.volumeDB
}

func (s *Store) models() *sql.DB {
	if s == nil || s.modelsDB == nil {
		return s.db
	}
	return s.modelsDB
}

func (s *Store) settings() *sql.DB {
	if s == nil || s.settingsDB == nil {
		return s.db
	}
	return s.settingsDB
}

func (s *Store) auth() *sql.DB {
	if s == nil || s.authDB == nil {
		return s.db
	}
	return s.authDB
}

func (s *Store) Close() (err error) {
	if s == nil {
		return nil
	}
	if s.liquidationDB != nil {
		defer func() { err = errors.Join(err, s.liquidationDB.Close()) }()
	}
	s.volumeStatementsMu.Lock()
	volumeStatements := []*sql.Stmt{s.volumeLevelUpsert, s.volumeCursorSelect, s.volumeCursorUpsert}
	s.volumeLevelUpsert = nil
	s.volumeCursorSelect = nil
	s.volumeCursorUpsert = nil
	s.volumeStatementsMu.Unlock()
	for _, statement := range volumeStatements {
		if statement != nil {
			_ = statement.Close()
		}
	}
	if s.alertsDB != nil && s.alertsDB != s.db && s.alertsDB != s.marketDB {
		if err := s.alertsDB.Close(); err != nil {
			if s.optionsDB != nil && s.optionsDB != s.db && s.optionsDB != s.marketDB && s.optionsDB != s.alertsDB {
				_ = s.optionsDB.Close()
			}
			if s.marketDB != nil && s.marketDB != s.db {
				_ = s.marketDB.Close()
			}
			_ = s.db.Close()
			return err
		}
	}
	if s.optionsDB != nil && s.optionsDB != s.db && s.optionsDB != s.marketDB && s.optionsDB != s.alertsDB {
		if err := s.optionsDB.Close(); err != nil {
			_ = s.marketDB.Close()
			_ = s.db.Close()
			return err
		}
	}
	if s.volumeDB != nil && s.volumeDB != s.db && s.volumeDB != s.marketDB && s.volumeDB != s.alertsDB && s.volumeDB != s.optionsDB {
		if err := s.volumeDB.Close(); err != nil {
			_ = s.marketDB.Close()
			_ = s.db.Close()
			return err
		}
	}
	if s.modelsDB != nil && s.modelsDB != s.db && s.modelsDB != s.marketDB && s.modelsDB != s.alertsDB && s.modelsDB != s.optionsDB && s.modelsDB != s.volumeDB {
		if err := s.modelsDB.Close(); err != nil {
			_ = s.marketDB.Close()
			_ = s.db.Close()
			return err
		}
	}
	if s.settingsDB != nil && s.settingsDB != s.db && s.settingsDB != s.marketDB && s.settingsDB != s.alertsDB && s.settingsDB != s.optionsDB && s.settingsDB != s.volumeDB && s.settingsDB != s.modelsDB {
		if err := s.settingsDB.Close(); err != nil {
			_ = s.marketDB.Close()
			_ = s.db.Close()
			return err
		}
	}
	if s.authDB != nil && s.authDB != s.db && s.authDB != s.marketDB && s.authDB != s.alertsDB && s.authDB != s.optionsDB && s.authDB != s.volumeDB && s.authDB != s.modelsDB && s.authDB != s.settingsDB {
		if err := s.authDB.Close(); err != nil {
			_ = s.marketDB.Close()
			_ = s.db.Close()
			return err
		}
	}
	if s.marketDB != nil && s.marketDB != s.db {
		if err := s.marketDB.Close(); err != nil {
			_ = s.db.Close()
			return err
		}
	}
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	if s.liquidationDB != nil {
		if err := s.liquidationDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if err := s.db.PingContext(ctx); err != nil {
		return err
	}
	if s.marketDB != nil && s.marketDB != s.db {
		if err := s.marketDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.alertsDB != nil && s.alertsDB != s.db && s.alertsDB != s.marketDB {
		if err := s.alertsDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.optionsDB != nil && s.optionsDB != s.db && s.optionsDB != s.marketDB && s.optionsDB != s.alertsDB {
		if err := s.optionsDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.volumeDB != nil && s.volumeDB != s.db && s.volumeDB != s.marketDB && s.volumeDB != s.alertsDB && s.volumeDB != s.optionsDB {
		if err := s.volumeDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.modelsDB != nil && s.modelsDB != s.db && s.modelsDB != s.marketDB && s.modelsDB != s.alertsDB && s.modelsDB != s.optionsDB && s.modelsDB != s.volumeDB {
		if err := s.modelsDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.settingsDB != nil && s.settingsDB != s.db && s.settingsDB != s.marketDB && s.settingsDB != s.alertsDB && s.settingsDB != s.optionsDB && s.settingsDB != s.volumeDB && s.settingsDB != s.modelsDB {
		if err := s.settingsDB.PingContext(ctx); err != nil {
			return err
		}
	}
	if s.authDB != nil && s.authDB != s.db && s.authDB != s.marketDB && s.authDB != s.alertsDB && s.authDB != s.optionsDB && s.authDB != s.volumeDB && s.authDB != s.modelsDB && s.authDB != s.settingsDB {
		return s.authDB.PingContext(ctx)
	}
	return nil
}

// SQLDB returns the shared database handle used by the application store.
// Components that persist data in the same SQLite file must reuse this handle
// so database/sql serializes their writes through the same single connection.
func (s *Store) SQLDB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func (s *Store) migrate(ctx context.Context) error {
	const schema = `
CREATE TABLE IF NOT EXISTS candles(exchange TEXT NOT NULL,symbol TEXT NOT NULL,ts INTEGER NOT NULL,open REAL,high REAL,low REAL,close REAL,volume_usd REAL,taker_buy_usd REAL,open_interest_usd REAL,funding_rate REAL,long_short_ratio REAL,PRIMARY KEY(exchange,symbol,ts));
CREATE INDEX IF NOT EXISTS candles_retention_time ON candles(ts);
CREATE TABLE IF NOT EXISTS liquidations(id TEXT PRIMARY KEY,exchange TEXT NOT NULL,symbol TEXT NOT NULL,position_side TEXT NOT NULL,event_ts INTEGER NOT NULL,received_ts INTEGER NOT NULL,price REAL NOT NULL,quantity REAL NOT NULL,notional_usd REAL NOT NULL,coverage TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS liquidations_retention_time ON liquidations(event_ts);
CREATE TABLE IF NOT EXISTS predictions(symbol TEXT NOT NULL,ts INTEGER NOT NULL,source TEXT NOT NULL DEFAULT '',payload BLOB NOT NULL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS predictions_retention_time ON predictions(ts);
CREATE TABLE IF NOT EXISTS backtests(symbol TEXT PRIMARY KEY,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS volume_profile_levels(symbol TEXT NOT NULL,session_ts INTEGER NOT NULL,price_key TEXT NOT NULL,price REAL NOT NULL,volume_usd REAL NOT NULL,trade_count INTEGER NOT NULL,last_trade_ts INTEGER NOT NULL,PRIMARY KEY(symbol,session_ts,price_key));
CREATE INDEX IF NOT EXISTS volume_profile_levels_retention_time ON volume_profile_levels(session_ts);
CREATE TABLE IF NOT EXISTS volume_profile_cursors(symbol TEXT NOT NULL,session_ts INTEGER NOT NULL,last_agg_id INTEGER NOT NULL,last_trade_ts INTEGER NOT NULL,complete INTEGER NOT NULL,updated_ts INTEGER NOT NULL,PRIMARY KEY(symbol,session_ts));
CREATE INDEX IF NOT EXISTS volume_profile_cursors_retention_time ON volume_profile_cursors(session_ts);
CREATE TABLE IF NOT EXISTS volume_profile_snapshots(symbol TEXT NOT NULL,ts INTEGER NOT NULL,session_ts INTEGER NOT NULL,val REAL NOT NULL,vah REAL NOT NULL,total_volume_usd REAL NOT NULL,complete INTEGER NOT NULL,poc REAL,PRIMARY KEY(symbol,ts));
CREATE INDEX IF NOT EXISTS volume_profile_snapshots_symbol_ts ON volume_profile_snapshots(symbol,ts);
CREATE INDEX IF NOT EXISTS volume_profile_snapshots_retention_time ON volume_profile_snapshots(ts);
CREATE TABLE IF NOT EXISTS volume_archive_imports(symbol TEXT NOT NULL,day TEXT NOT NULL,status TEXT NOT NULL,error TEXT NOT NULL DEFAULT '',updated_ts INTEGER NOT NULL,PRIMARY KEY(symbol,day));
CREATE INDEX IF NOT EXISTS volume_archive_imports_retention_day ON volume_archive_imports(day);
CREATE TABLE IF NOT EXISTS auth_sessions(token_hash TEXT PRIMARY KEY,expires_ts INTEGER NOT NULL,username TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS auth_sessions_retention_expiry ON auth_sessions(expires_ts);
CREATE TABLE IF NOT EXISTS auth_users(username TEXT PRIMARY KEY,password_hash TEXT NOT NULL,created_ts INTEGER NOT NULL,updated_ts INTEGER NOT NULL,role TEXT NOT NULL DEFAULT 'user',disabled INTEGER NOT NULL DEFAULT 0,last_login_ts INTEGER);
CREATE TABLE IF NOT EXISTS auth_audit(id INTEGER PRIMARY KEY AUTOINCREMENT,actor TEXT NOT NULL,action TEXT NOT NULL,target TEXT NOT NULL,created_ts INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS auth_audit_created ON auth_audit(created_ts DESC);
CREATE TABLE IF NOT EXISTS admin_menu(id INTEGER PRIMARY KEY CHECK(id=1),payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS user_menu(username TEXT PRIMARY KEY,payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS user_theme(username TEXT PRIMARY KEY,theme TEXT NOT NULL,updated_ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS user_chart_signal_preferences(username TEXT PRIMARY KEY,tvbot_signals INTEGER NOT NULL DEFAULT 1,coinglass_signals INTEGER NOT NULL DEFAULT 1,warning_signals INTEGER NOT NULL DEFAULT 1,aggressive_signals INTEGER NOT NULL DEFAULT 1,steady_signals INTEGER NOT NULL DEFAULT 1,value_area_signals INTEGER NOT NULL DEFAULT 1,actual_trades INTEGER NOT NULL DEFAULT 1,up_candles INTEGER NOT NULL DEFAULT 1,down_candles INTEGER NOT NULL DEFAULT 1,long_liquidations INTEGER NOT NULL DEFAULT 1,short_liquidations INTEGER NOT NULL DEFAULT 1,volume_profile INTEGER NOT NULL DEFAULT 1,top_volume_bins INTEGER NOT NULL DEFAULT 1,leverage_10x INTEGER NOT NULL DEFAULT 1,leverage_25x INTEGER NOT NULL DEFAULT 1,leverage_50x INTEGER NOT NULL DEFAULT 1,leverage_100x INTEGER NOT NULL DEFAULT 1,val_line INTEGER NOT NULL DEFAULT 1,vah_line INTEGER NOT NULL DEFAULT 1,model_signals INTEGER NOT NULL DEFAULT 1,updated_ts INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS background_symbol_snapshot(id INTEGER PRIMARY KEY CHECK(id=1),payload BLOB NOT NULL,updated_ts INTEGER NOT NULL);`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return err
	}
	if s.volume() == s.db {
		if err := migrateVolumeSnapshotPOC(ctx, s.db); err != nil {
			return err
		}
	}
	if s.settingsDB == s.db {
		if err := s.migrateUserChartSignalPreferenceColumns(ctx); err != nil {
			return err
		}
	}
	// These indexes predate the exchange-scoped query paths. The candle primary
	// key covers (exchange,symbol,ts), while liquidation_symbol_page covers the
	// exchange/symbol history path; retaining the symbol-only indexes only adds
	// write and disk overhead.
	for _, index := range []string{"candles_symbol_ts", "liq_symbol_ts"} {
		if _, err := s.db.ExecContext(ctx, `DROP INDEX IF EXISTS `+index); err != nil {
			return err
		}
	}
	if err := migrateAuthState(ctx, s.db); err != nil {
		return err
	}
	// Databases created before source isolation do not have this column. Keep
	// their rows with an empty source so they remain preserved but are ignored.
	if !s.hasColumn(ctx, "predictions", "source") {
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE predictions ADD COLUMN source TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	_, err := s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS predictions_source_symbol_ts ON predictions(source,symbol,ts)`)
	if err != nil {
		return err
	}
	if err := s.migrateDashboard(ctx); err != nil {
		return err
	}
	return s.migrateAlerts(ctx)
}

func (s *Store) LoadAuthSessions(ctx context.Context, now time.Time) (map[string]time.Time, error) {
	if _, err := s.auth().ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_ts<=?`, now.UTC().UnixMilli()); err != nil {
		return nil, err
	}
	rows, err := s.auth().QueryContext(ctx, `SELECT token_hash,expires_ts FROM auth_sessions WHERE expires_ts>?`, now.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make(map[string]time.Time)
	for rows.Next() {
		var key string
		var expires int64
		if err = rows.Scan(&key, &expires); err != nil {
			return nil, err
		}
		sessions[key] = time.UnixMilli(expires).UTC()
	}
	return sessions, rows.Err()
}

func (s *Store) SaveAuthSession(ctx context.Context, tokenHash string, expires time.Time) error {
	_, err := s.auth().ExecContext(ctx, `INSERT INTO auth_sessions(token_hash,expires_ts,username) VALUES(?,?,?) ON CONFLICT(token_hash) DO UPDATE SET expires_ts=excluded.expires_ts`, tokenHash, expires.UTC().UnixMilli(), "")
	return err
}

func (s *Store) LoadAuthSessionRecords(ctx context.Context, now time.Time) (map[string]authn.RichSessionRecord, error) {
	if _, err := s.auth().ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_ts<=?`, now.UTC().UnixMilli()); err != nil {
		return nil, err
	}
	rows, err := s.auth().QueryContext(ctx, `SELECT token_hash,expires_ts,username FROM auth_sessions WHERE expires_ts>?`, now.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]authn.RichSessionRecord)
	for rows.Next() {
		var record authn.RichSessionRecord
		var expires int64
		if err := rows.Scan(&record.TokenHash, &expires, &record.Username); err != nil {
			return nil, err
		}
		record.Expires = time.UnixMilli(expires).UTC()
		result[record.TokenHash] = record
	}
	return result, rows.Err()
}

func (s *Store) SaveAuthSessionRecord(ctx context.Context, record authn.RichSessionRecord) error {
	_, err := s.auth().ExecContext(ctx, `INSERT INTO auth_sessions(token_hash,expires_ts,username) VALUES(?,?,?) ON CONFLICT(token_hash) DO UPDATE SET expires_ts=excluded.expires_ts,username=excluded.username`, record.TokenHash, record.Expires.UTC().UnixMilli(), strings.TrimSpace(record.Username))
	return err
}

func (s *Store) DeleteAuthSession(ctx context.Context, tokenHash string) error {
	_, err := s.auth().ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash=?`, tokenHash)
	return err
}

func (s *Store) LoadAuthUsers(ctx context.Context) (map[string]string, error) {
	records, err := s.LoadAuthUserRecords(ctx)
	if err != nil {
		return nil, err
	}
	users := make(map[string]string, len(records))
	for username, record := range records {
		if !record.Disabled {
			users[username] = record.PasswordHash
		}
	}
	return users, nil
}

func (s *Store) LoadAuthUserRecords(ctx context.Context) (map[string]authn.UserRecord, error) {
	rows, err := s.auth().QueryContext(ctx, `SELECT username,password_hash,role,disabled,created_ts,updated_ts,last_login_ts FROM auth_users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make(map[string]authn.UserRecord)
	for rows.Next() {
		var record authn.UserRecord
		var disabled int
		var created, updated int64
		var lastLogin sql.NullInt64
		if err = rows.Scan(&record.Username, &record.PasswordHash, &record.Role, &disabled, &created, &updated, &lastLogin); err != nil {
			return nil, err
		}
		record.Disabled = disabled != 0
		record.CreatedAt = time.UnixMilli(created).UTC()
		record.UpdatedAt = time.UnixMilli(updated).UTC()
		if lastLogin.Valid {
			value := time.UnixMilli(lastLogin.Int64).UTC()
			record.LastLoginAt = &value
		}
		users[record.Username] = record
	}
	return users, rows.Err()
}

func (s *Store) ListAuthUsers(ctx context.Context) ([]authn.UserRecord, error) {
	records, err := s.LoadAuthUserRecords(ctx)
	if err != nil {
		return nil, err
	}
	users := make([]authn.UserRecord, 0, len(records))
	for _, record := range records {
		users = append(users, record)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Username < users[j].Username })
	return users, nil
}

func (s *Store) UpsertAuthUser(ctx context.Context, username, passwordHash string) error {
	username = strings.TrimSpace(username)
	passwordHash = strings.TrimSpace(passwordHash)
	if username == "" || len(username) > 128 || passwordHash == "" {
		return errors.New("invalid authentication user")
	}
	now := time.Now().UTC().UnixMilli()
	_, err := s.auth().ExecContext(ctx, `INSERT INTO auth_users(username,password_hash,created_ts,updated_ts,role,disabled) VALUES(?,?,?,?,'user',0)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash,updated_ts=excluded.updated_ts`, username, passwordHash, now, now)
	return err
}

func (s *Store) CreateAuthUser(ctx context.Context, username, passwordHash, role string) error {
	username = strings.TrimSpace(username)
	passwordHash = strings.TrimSpace(passwordHash)
	role = strings.TrimSpace(role)
	if username == "" || len(username) > 128 || passwordHash == "" || (role != "admin" && role != "user") {
		return errors.New("invalid authentication user")
	}
	now := time.Now().UTC().UnixMilli()
	_, err := s.auth().ExecContext(ctx, `INSERT INTO auth_users(username,password_hash,created_ts,updated_ts,role,disabled) VALUES(?,?,?,?,?,0)`, username, passwordHash, now, now, role)
	return err
}

func (s *Store) SetAuthUserState(ctx context.Context, username, role string, disabled bool) error {
	username = strings.TrimSpace(username)
	role = strings.TrimSpace(role)
	if username == "" || (role != "admin" && role != "user") {
		return errors.New("invalid authentication user state")
	}
	_, err := s.auth().ExecContext(ctx, `UPDATE auth_users SET role=?,disabled=?,updated_ts=? WHERE username=?`, role, boolInt(disabled), time.Now().UTC().UnixMilli(), username)
	return err
}

func (s *Store) DeleteAuthUser(ctx context.Context, username string) error {
	username = strings.TrimSpace(username)
	if s.settingsDB != nil && s.settingsDB != s.db {
		if _, err := s.settings().ExecContext(ctx, `DELETE FROM user_theme WHERE username=?`, username); err != nil {
			return err
		}
		if _, err := s.settings().ExecContext(ctx, `DELETE FROM user_chart_signal_preferences WHERE username=?`, username); err != nil {
			return err
		}
	}
	if s.authDB != nil && s.authDB != s.db && (s.settingsDB == nil || s.settingsDB == s.db) {
		if _, err := s.settings().ExecContext(ctx, `DELETE FROM user_theme WHERE username=?`, username); err != nil {
			return err
		}
		if _, err := s.settings().ExecContext(ctx, `DELETE FROM user_chart_signal_preferences WHERE username=?`, username); err != nil {
			return err
		}
	}
	tx, err := s.auth().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM auth_users WHERE username=?`, username); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM maker_telegram WHERE username=?`, username); err != nil {
		return err
	}
	if (s.authDB == nil || s.authDB == s.db) && (s.settingsDB == nil || s.settingsDB == s.db) {
		if _, err = tx.ExecContext(ctx, `DELETE FROM user_theme WHERE username=?`, username); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM user_chart_signal_preferences WHERE username=?`, username); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return nil
}

func (s *Store) RecordAuthAudit(ctx context.Context, actor, action, target string) error {
	_, err := s.auth().ExecContext(ctx, `INSERT INTO auth_audit(actor,action,target,created_ts) VALUES(?,?,?,?)`, strings.TrimSpace(actor), strings.TrimSpace(action), strings.TrimSpace(target), time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) LoadAdminMenu(ctx context.Context) ([]byte, bool, error) {
	var payload []byte
	err := s.settings().QueryRowContext(ctx, `SELECT payload FROM admin_menu WHERE id=1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return append([]byte(nil), payload...), true, nil
}

func (s *Store) SaveAdminMenu(ctx context.Context, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("menu payload is empty")
	}
	_, err := s.settings().ExecContext(ctx, `INSERT INTO admin_menu(id,payload,updated_ts) VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload,updated_ts=excluded.updated_ts`, payload, time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) LoadUserMenu(ctx context.Context, username string) ([]byte, bool, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, false, errors.New("menu username is empty")
	}
	var payload []byte
	err := s.settings().QueryRowContext(ctx, `SELECT payload FROM user_menu WHERE username=?`, username).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return append([]byte(nil), payload...), true, nil
}

func (s *Store) SaveUserMenu(ctx context.Context, username string, payload []byte) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("menu username is empty")
	}
	if len(payload) == 0 {
		return errors.New("menu payload is empty")
	}
	_, err := s.settings().ExecContext(ctx, `INSERT INTO user_menu(username,payload,updated_ts) VALUES(?,?,?) ON CONFLICT(username) DO UPDATE SET payload=excluded.payload,updated_ts=excluded.updated_ts`, username, payload, time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) LoadUserTheme(ctx context.Context, username string) (string, bool, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return "", false, errors.New("theme username is empty")
	}
	var theme string
	err := s.settings().QueryRowContext(ctx, `SELECT theme FROM user_theme WHERE username=?`, username).Scan(&theme)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return theme, true, nil
}

func (s *Store) SaveUserTheme(ctx context.Context, username, theme string) error {
	username = strings.TrimSpace(username)
	theme = strings.ToLower(strings.TrimSpace(theme))
	if username == "" {
		return errors.New("theme username is empty")
	}
	if theme != "dark" && theme != "light" {
		return errors.New("theme must be dark or light")
	}
	_, err := s.settings().ExecContext(ctx, `INSERT INTO user_theme(username,theme,updated_ts) VALUES(?,?,?) ON CONFLICT(username) DO UPDATE SET theme=excluded.theme,updated_ts=excluded.updated_ts`, username, theme, time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) hasColumn(ctx context.Context, table, column string) bool {
	return hasColumnOn(ctx, s.db, table, column)
}

func hasColumnOn(ctx context.Context, db *sql.DB, table, column string) bool {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, primary int
		var defaultValue any
		if rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary) == nil && name == column {
			return true
		}
	}
	return false
}

const candleUpsertBatchSize = 64 // 12 parameters per candle, below SQLite's 999-variable limit.

func (s *Store) UpsertCandles(ctx context.Context, cs []domain.Candle) error {
	if len(cs) == 0 {
		return nil
	}
	tx, err := s.market().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const insert = `INSERT INTO candles(exchange,symbol,ts,open,high,low,close,volume_usd,taker_buy_usd,open_interest_usd,funding_rate,long_short_ratio) VALUES`
	const row = `(?,?,?,?,?,?,?,?,?,?,?,?)`
	const conflict = ` ON CONFLICT(exchange,symbol,ts) DO UPDATE SET open=excluded.open,high=excluded.high,low=excluded.low,close=excluded.close,volume_usd=excluded.volume_usd,taker_buy_usd=excluded.taker_buy_usd,open_interest_usd=CASE WHEN excluded.open_interest_usd>0 THEN excluded.open_interest_usd ELSE candles.open_interest_usd END,funding_rate=CASE WHEN excluded.funding_rate!=0 THEN excluded.funding_rate ELSE candles.funding_rate END,long_short_ratio=CASE WHEN excluded.long_short_ratio>0 THEN excluded.long_short_ratio ELSE candles.long_short_ratio END`
	args := make([]any, 0, 12*min(len(cs), candleUpsertBatchSize))
	for len(cs) > 0 {
		size := min(len(cs), candleUpsertBatchSize)
		args = args[:0]
		for _, c := range cs[:size] {
			args = append(args, c.Exchange, c.Symbol, c.Time.UnixMilli(), c.Open, c.High, c.Low, c.Close, c.VolumeUSD, c.TakerBuyUSD, c.OpenInterestUSD, c.FundingRate, c.LongShortRatio)
		}
		q := insert + strings.Repeat(row+",", size-1) + row + conflict
		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
		cs = cs[size:]
	}
	return tx.Commit()
}

func (s *Store) Candles(ctx context.Context, symbol string, since time.Time) ([]domain.Candle, error) {
	return s.CandlesByExchange(ctx, "binance", symbol, since)
}

func (s *Store) CandlesByExchange(ctx context.Context, exchange, symbol string, since time.Time) ([]domain.Candle, error) {
	rows, err := s.market().QueryContext(ctx, `SELECT exchange,symbol,ts,open,high,low,close,volume_usd,taker_buy_usd,open_interest_usd,funding_rate,long_short_ratio FROM candles WHERE exchange=? AND symbol=? AND ts>=? ORDER BY ts`, exchange, symbol, since.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Candle
	for rows.Next() {
		var c domain.Candle
		var ms int64
		if err = rows.Scan(&c.Exchange, &c.Symbol, &ms, &c.Open, &c.High, &c.Low, &c.Close, &c.VolumeUSD, &c.TakerBuyUSD, &c.OpenInterestUSD, &c.FundingRate, &c.LongShortRatio); err != nil {
			return nil, err
		}
		c.Time = time.UnixMilli(ms).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CandlesRange(ctx context.Context, symbol string, from, before time.Time) ([]domain.Candle, error) {
	return s.CandlesRangeByExchange(ctx, "binance", symbol, from, before)
}

func (s *Store) CandlesRangeByExchange(ctx context.Context, exchange, symbol string, from, before time.Time) ([]domain.Candle, error) {
	rows, err := s.market().QueryContext(ctx, `SELECT exchange,symbol,ts,open,high,low,close,volume_usd,taker_buy_usd,open_interest_usd,funding_rate,long_short_ratio FROM candles WHERE exchange=? AND symbol=? AND ts>=? AND ts<? ORDER BY ts`, exchange, symbol, from.UTC().UnixMilli(), before.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Candle
	for rows.Next() {
		var c domain.Candle
		var ms int64
		if err = rows.Scan(&c.Exchange, &c.Symbol, &ms, &c.Open, &c.High, &c.Low, &c.Close, &c.VolumeUSD, &c.TakerBuyUSD, &c.OpenInterestUSD, &c.FundingRate, &c.LongShortRatio); err != nil {
			return nil, err
		}
		c.Time = time.UnixMilli(ms).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// BinanceCandleCoverage returns the total row count and the number of candles
// usable for the trailing Donchian range. The trailing window is relative to
// the latest stored candle, with the same inclusive start as DonchianRange.
func (s *Store) BinanceCandleCoverage(ctx context.Context, symbol string, from, before time.Time, minutes int) (total, usable int, err error) {
	err = s.market().QueryRowContext(ctx, `SELECT COUNT(*), COUNT(CASE
		WHEN high > 0 AND low > 0 AND high >= low AND ts >= (
			SELECT ts FROM candles WHERE exchange='binance' AND symbol=?1 AND ts>=?2 AND ts<?3 ORDER BY ts DESC LIMIT 1
		)-?4 THEN 1 END)
		FROM candles WHERE exchange='binance' AND symbol=?1 AND ts>=?2 AND ts<?3`,
		symbol, from.UnixMilli(), before.UnixMilli(), (time.Duration(minutes)*time.Minute).Milliseconds()).Scan(&total, &usable)
	return total, usable, err
}

func (s *Store) CandleBounds(ctx context.Context, exchange, symbol string) (time.Time, time.Time, bool, error) {
	return s.ExchangeSymbolBounds(ctx, exchange, symbol)
}

func (s *Store) SymbolBounds(ctx context.Context, symbol string) (time.Time, time.Time, bool, error) {
	return s.ExchangeSymbolBounds(ctx, "binance", symbol)
}

func (s *Store) ExchangeSymbolBounds(ctx context.Context, exchange, symbol string) (time.Time, time.Time, bool, error) {
	var first, last sql.NullInt64
	err := s.market().QueryRowContext(ctx, `SELECT
		(SELECT ts FROM candles WHERE exchange=? AND symbol=? ORDER BY ts ASC LIMIT 1),
		(SELECT ts FROM candles WHERE exchange=? AND symbol=? ORDER BY ts DESC LIMIT 1)`, exchange, symbol, exchange, symbol).Scan(&first, &last)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if !first.Valid || !last.Valid {
		return time.Time{}, time.Time{}, false, nil
	}
	return time.UnixMilli(first.Int64).UTC(), time.UnixMilli(last.Int64).UTC(), true, nil
}

func (s *Store) InsertLiquidation(ctx context.Context, e domain.LiquidationEvent) error {
	_, err := s.liquidations().ExecContext(ctx, `INSERT OR IGNORE INTO liquidations(id,exchange,symbol,position_side,event_ts,received_ts,price,quantity,notional_usd,coverage) VALUES(?,?,?,?,?,?,?,?,?,?)`, e.ID, e.Exchange, e.Symbol, e.PositionSide, e.EventTime.UnixMilli(), e.ReceivedAt.UnixMilli(), e.Price, e.Quantity, e.NotionalUSD, e.Coverage)
	return err
}

func (s *Store) LiquidationTotals(ctx context.Context, symbol string, since time.Time) (longUSD, shortUSD float64, err error) {
	rows, e := s.liquidations().QueryContext(ctx, `SELECT position_side,COALESCE(SUM(notional_usd),0) FROM liquidations WHERE exchange='binance' AND symbol=? AND event_ts>=? GROUP BY position_side`, symbol, since.UnixMilli())
	if e != nil {
		return 0, 0, e
	}
	defer rows.Close()
	for rows.Next() {
		var side string
		var n float64
		if e = rows.Scan(&side, &n); e != nil {
			return 0, 0, e
		}
		if side == "long" {
			longUSD = n
		} else if side == "short" {
			shortUSD = n
		}
	}
	return longUSD, shortUSD, rows.Err()
}

// LiquidationDelta returns a complete, chronologically ordered series of
// fixed-width liquidation buckets. Empty buckets are included so a chart can
// keep a stable time axis even when no liquidation was observed.
func (s *Store) LiquidationDelta(ctx context.Context, symbol string, from, to time.Time, interval time.Duration) ([]domain.LiquidationDeltaPoint, error) {
	if symbol == "" || !from.Before(to) || interval <= 0 {
		return []domain.LiquidationDeltaPoint{}, nil
	}
	intervalMS := interval.Milliseconds()
	if intervalMS <= 0 {
		return []domain.LiquidationDeltaPoint{}, nil
	}
	points := make([]domain.LiquidationDeltaPoint, 0, int(to.Sub(from)/interval))
	for at := from.UTC(); at.Before(to.UTC()); at = at.Add(interval) {
		points = append(points, domain.LiquidationDeltaPoint{Time: at})
	}
	if len(points) == 0 {
		return points, nil
	}
	index := make(map[int64]int, len(points))
	for i, point := range points {
		index[point.Time.UnixMilli()] = i
	}
	rows, err := s.liquidations().QueryContext(ctx, `
		SELECT CAST(event_ts / ? AS INTEGER) * ?,
			COALESCE(SUM(CASE WHEN position_side='long' THEN notional_usd ELSE 0 END),0),
			COALESCE(SUM(CASE WHEN position_side='short' THEN notional_usd ELSE 0 END),0),
			COUNT(*)
		FROM liquidations
		WHERE exchange='binance' AND symbol=? AND event_ts>=? AND event_ts<?
		GROUP BY CAST(event_ts / ? AS INTEGER) * ?
		ORDER BY 1`, intervalMS, intervalMS, symbol, from.UTC().UnixMilli(), to.UTC().UnixMilli(), intervalMS, intervalMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucketMS int64
		var longUSD, shortUSD float64
		var count int
		if err = rows.Scan(&bucketMS, &longUSD, &shortUSD, &count); err != nil {
			return nil, err
		}
		position, ok := index[bucketMS]
		if !ok {
			continue
		}
		points[position].LongUSD = longUSD
		points[position].ShortUSD = shortUSD
		points[position].DeltaUSD = shortUSD - longUSD
		points[position].Count = count
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return points, nil
}

// HasQuantGlassLiquidation accepts either a recent large individual event or
// a rolling sum of observed same-side events. Future/late receipts are excluded.
func (s *Store) HasQuantGlassLiquidation(ctx context.Context, symbol, side string, at time.Time) (bool, error) {
	totals, err := s.QuantGlassLiquidations(ctx, symbol, at)
	return err == nil && totals.Matches(side), err
}

// QuantGlassLiquidations reads both directions in the same SQLite snapshot.
// The trade gate and the decision record use these exact aggregates.
func (s *Store) QuantGlassLiquidations(ctx context.Context, symbol string, at time.Time) (domain.QuantGlassLiquidations, error) {
	result := domain.QuantGlassLiquidations{At: at.UTC()}
	rows, err := s.liquidations().QueryContext(ctx, `SELECT position_side,COUNT(*),SUM(notional_usd),
        MAX(CASE WHEN event_ts>=? THEN notional_usd ELSE 0 END)
        FROM liquidations WHERE exchange='binance' AND symbol=? AND position_side IN ('long','short')
        AND event_ts>=? AND event_ts<=? AND received_ts<=? GROUP BY position_side`,
		at.Add(-10*time.Minute).UnixMilli(), symbol, at.Add(-30*time.Minute).UnixMilli(), at.UnixMilli(), at.UnixMilli())
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var side string
		var stats domain.QuantGlassLiquidationSide
		if err := rows.Scan(&side, &stats.Events30m, &stats.Total30mUSD, &stats.Largest10mUSD); err != nil {
			return result, err
		}
		if side == "long" {
			result.Long = stats
		} else {
			result.Short = stats
		}
	}
	return result, rows.Err()
}

func (s *Store) Liquidations(ctx context.Context, symbol string, from, before time.Time, limit int, minimumUSD float64) ([]domain.LiquidationEvent, bool, error) {
	if limit < 1 || limit > 5000 {
		limit = 5000
	}
	if minimumUSD < 0 {
		minimumUSD = 0
	}
	out := make([]domain.LiquidationEvent, 0)
	if !from.Before(before) {
		return out, false, nil
	}
	// Return the newest events in ascending order, releasing the shared
	// connection between pages. This endpoint always requires a single pair.
	if symbol == "" || symbol == "ALL" {
		return out, false, nil
	}
	filter := domain.LiquidationFilter{Symbol: symbol, From: from, To: before, Minimum: minimumUSD, RowsOnly: true}
	for len(out) < limit {
		filter.Limit = min(500, limit-len(out))
		page, err := s.LiquidationHistory(ctx, filter)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page.Rows...)
		filter.Cursor = page.NextCursor
		if filter.Cursor == "" {
			break
		}
	}
	truncated := filter.Cursor != ""
	for left, right := 0, len(out)-1; left < right; left, right = left+1, right-1 {
		out[left], out[right] = out[right], out[left]
	}
	return out, truncated, nil
}

func (s *Store) SavePrediction(ctx context.Context, p domain.Prediction) error {
	if p.DataSource == "" {
		p.DataSource = domain.DataSourceBinanceUSDM
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	_, e = s.models().ExecContext(ctx, `INSERT INTO predictions(symbol,ts,source,payload) VALUES(?,?,?,?) ON CONFLICT(symbol,ts) DO UPDATE SET source=excluded.source,payload=excluded.payload`, p.Symbol, p.Time.UnixMilli(), p.DataSource, b)
	return e
}
func (s *Store) LatestPrediction(ctx context.Context, symbol string) (domain.Prediction, error) {
	var b []byte
	e := s.models().QueryRowContext(ctx, `SELECT payload FROM predictions WHERE source=? AND symbol=? ORDER BY ts DESC LIMIT 1`, domain.DataSourceBinanceUSDM, symbol).Scan(&b)
	if e != nil {
		return domain.Prediction{}, e
	}
	var p domain.Prediction
	e = json.Unmarshal(b, &p)
	return p, e
}
func (s *Store) Predictions(ctx context.Context, symbol string, from, before time.Time) ([]domain.Prediction, error) {
	rows, err := s.models().QueryContext(ctx, `SELECT payload FROM predictions WHERE source=? AND symbol=? AND ts>=? AND ts<? ORDER BY ts`, domain.DataSourceBinanceUSDM, symbol, from.UTC().UnixMilli(), before.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Prediction
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var p domain.Prediction
		if err = json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ApplyAggregateTrades persists exact per-price totals and the aggregate-trade
// cursor in one transaction. Replayed IDs at or below the cursor are ignored.
// A full statement uses 896 bind variables, below SQLite's 999-variable limit.
const volumeLevelBatchSize = 128

func (s *Store) ApplyAggregateTrades(ctx context.Context, symbol string, sessionStart time.Time, trades []domain.AggregateTrade, complete bool) error {
	if len(trades) == 0 && !complete {
		return nil
	}
	sort.Slice(trades, func(i, j int) bool { return trades[i].ID < trades[j].ID })
	cursorSelect, fullLevelUpsert, cursorUpsert, err := s.volumeProfileStatements(ctx)
	if err != nil {
		return err
	}
	tx, err := s.volume().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := sessionStart.UTC().UnixMilli()
	var lastID, lastTradeMS int64
	var oldComplete int
	cursorSelectTx := tx.StmtContext(ctx, cursorSelect)
	err = cursorSelectTx.QueryRowContext(ctx, symbol, key).Scan(&lastID, &lastTradeMS, &oldComplete)
	closeErr := cursorSelectTx.Close()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	type priceAggregate struct {
		price       float64
		volumeUSD   float64
		tradeCount  int64
		lastTradeMS int64
	}
	type priceLevel struct {
		key       string
		aggregate priceAggregate
	}
	byPrice := make(map[string]priceAggregate)
	for _, trade := range trades {
		if trade.ID <= lastID || trade.Price <= 0 || trade.Quantity <= 0 || trade.Time.Before(sessionStart) {
			continue
		}
		priceKey := trade.PriceText
		if priceKey == "" {
			priceKey = strconv.FormatFloat(trade.Price, 'f', -1, 64)
		}
		tradeMS := trade.Time.UTC().UnixMilli()
		aggregate := byPrice[priceKey]
		aggregate.price = trade.Price
		aggregate.volumeUSD += trade.Price * trade.Quantity
		aggregate.tradeCount++
		if tradeMS > aggregate.lastTradeMS {
			aggregate.lastTradeMS = tradeMS
		}
		byPrice[priceKey] = aggregate
		lastID = trade.ID
		if tradeMS > lastTradeMS {
			lastTradeMS = tradeMS
		}
	}
	levels := make([]priceLevel, 0, len(byPrice))
	for priceKey, aggregate := range byPrice {
		levels = append(levels, priceLevel{key: priceKey, aggregate: aggregate})
	}
	var bindings [volumeLevelBatchSize * 7]any
	for start := 0; start < len(levels); start += volumeLevelBatchSize {
		end := min(start+volumeLevelBatchSize, len(levels))
		batch := levels[start:end]
		args := bindings[:0]
		for _, level := range batch {
			aggregate := level.aggregate
			args = append(args, symbol, key, level.key, aggregate.price, aggregate.volumeUSD, aggregate.tradeCount, aggregate.lastTradeMS)
		}
		var statement *sql.Stmt
		if len(batch) == volumeLevelBatchSize {
			statement = tx.StmtContext(ctx, fullLevelUpsert)
		} else {
			statement, err = tx.PrepareContext(ctx, volumeLevelUpsertSQL[len(batch)])
			if err != nil {
				return err
			}
		}
		_, execErr := statement.ExecContext(ctx, args...)
		closeErr := statement.Close()
		if execErr != nil {
			return execErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	completed := oldComplete != 0 || complete
	statement := tx.StmtContext(ctx, cursorUpsert)
	_, err = statement.ExecContext(ctx, symbol, key, lastID, lastTradeMS, boolInt(completed), time.Now().UTC().UnixMilli())
	closeErr = statement.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return tx.Commit()
}

func (s *Store) volumeProfileStatements(ctx context.Context) (*sql.Stmt, *sql.Stmt, *sql.Stmt, error) {
	// Prepare before BeginTx: the volume database may allow only one connection,
	// so preparing while a transaction holds it would wait on itself.
	s.volumeStatementsMu.Lock()
	defer s.volumeStatementsMu.Unlock()
	if s.volumeLevelUpsert != nil && s.volumeCursorSelect != nil && s.volumeCursorUpsert != nil {
		return s.volumeCursorSelect, s.volumeLevelUpsert, s.volumeCursorUpsert, nil
	}
	selectStatement, err := s.volume().PrepareContext(ctx, `SELECT last_agg_id,last_trade_ts,complete FROM volume_profile_cursors WHERE symbol=? AND session_ts=?`)
	if err != nil {
		return nil, nil, nil, err
	}
	levelStatement, err := s.volume().PrepareContext(ctx, volumeLevelUpsertSQL[volumeLevelBatchSize])
	if err != nil {
		_ = selectStatement.Close()
		return nil, nil, nil, err
	}
	cursorStatement, err := s.volume().PrepareContext(ctx, `INSERT INTO volume_profile_cursors(symbol,session_ts,last_agg_id,last_trade_ts,complete,updated_ts) VALUES(?,?,?,?,?,?) ON CONFLICT(symbol,session_ts) DO UPDATE SET last_agg_id=MAX(volume_profile_cursors.last_agg_id,excluded.last_agg_id),last_trade_ts=MAX(volume_profile_cursors.last_trade_ts,excluded.last_trade_ts),complete=excluded.complete,updated_ts=excluded.updated_ts`)
	if err != nil {
		_ = levelStatement.Close()
		_ = selectStatement.Close()
		return nil, nil, nil, err
	}
	s.volumeCursorSelect = selectStatement
	s.volumeLevelUpsert = levelStatement
	s.volumeCursorUpsert = cursorStatement
	return selectStatement, levelStatement, cursorStatement, nil
}

// Build the SQL once for each batch size. Live writes often contain only a few
// price levels, so each request compiles and binds only the rows it writes.
var volumeLevelUpsertSQL = func() [volumeLevelBatchSize + 1]string {
	const insert = `INSERT INTO volume_profile_levels(symbol,session_ts,price_key,price,volume_usd,trade_count,last_trade_ts) SELECT column1,column2,column3,column4,column5,column6,column7 FROM (VALUES`
	const tuple = `(?,?,?,?,?,?,?)`
	const conflict = `) WHERE column3 IS NOT NULL ON CONFLICT(symbol,session_ts,price_key) DO UPDATE SET volume_usd=volume_profile_levels.volume_usd+excluded.volume_usd,trade_count=volume_profile_levels.trade_count+excluded.trade_count,last_trade_ts=MAX(volume_profile_levels.last_trade_ts,excluded.last_trade_ts)`
	var queries [volumeLevelBatchSize + 1]string
	for count := 1; count <= volumeLevelBatchSize; count++ {
		queries[count] = insert + strings.Repeat(tuple+",", count-1) + tuple + conflict
	}
	return queries
}()

func (s *Store) VolumeProfileLevels(ctx context.Context, symbol string, sessionStart time.Time) ([]volumeprofile.Level, int64, time.Time, bool, error) {
	// The levels and their data-through cursor describe one aggregate-trade
	// batch. Pin the same SQLite snapshot for both reads, then release it
	// before computing the profile or writing a periodic/decision snapshot.
	tx, err := s.volume().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, time.Time{}, false, err
	}
	defer tx.Rollback()
	key := sessionStart.UTC().UnixMilli()
	rows, err := tx.QueryContext(ctx, `SELECT price,volume_usd FROM volume_profile_levels WHERE symbol=? AND session_ts=? ORDER BY price`, symbol, key)
	if err != nil {
		return nil, 0, time.Time{}, false, err
	}
	defer rows.Close()
	var levels []volumeprofile.Level
	for rows.Next() {
		var level volumeprofile.Level
		if err = rows.Scan(&level.Price, &level.VolumeUSD); err != nil {
			return nil, 0, time.Time{}, false, err
		}
		levels = append(levels, level)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, time.Time{}, false, err
	}
	var lastID, lastMS int64
	var complete int
	err = tx.QueryRowContext(ctx, `SELECT last_agg_id,last_trade_ts,complete FROM volume_profile_cursors WHERE symbol=? AND session_ts=?`, symbol, key).Scan(&lastID, &lastMS, &complete)
	if errors.Is(err, sql.ErrNoRows) {
		return levels, 0, time.Time{}, false, nil
	}
	if err != nil {
		return nil, 0, time.Time{}, false, err
	}
	return levels, lastID, time.UnixMilli(lastMS).UTC(), complete != 0, nil
}

// VolumeProfileCursor returns only the synchronization state needed by the
// live aggregate-trade writer. Keeping the large price-level scan out of this
// hot path avoids repeatedly reading the whole active session from SQLite.
func (s *Store) VolumeProfileCursor(ctx context.Context, symbol string, sessionStart time.Time) (int64, time.Time, bool, error) {
	key := sessionStart.UTC().UnixMilli()
	var lastID, lastMS int64
	var complete int
	err := s.volume().QueryRowContext(ctx, `SELECT last_agg_id,last_trade_ts,complete FROM volume_profile_cursors WHERE symbol=? AND session_ts=?`, symbol, key).Scan(&lastID, &lastMS, &complete)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	if err != nil {
		return 0, time.Time{}, false, err
	}
	return lastID, time.UnixMilli(lastMS).UTC(), complete != 0, nil
}

func (s *Store) SetVolumeProfileComplete(ctx context.Context, symbol string, sessionStart time.Time, complete bool) error {
	_, err := s.volume().ExecContext(ctx, `INSERT INTO volume_profile_cursors(symbol,session_ts,last_agg_id,last_trade_ts,complete,updated_ts) VALUES(?,?,?,?,?,?) ON CONFLICT(symbol,session_ts) DO UPDATE SET complete=excluded.complete,updated_ts=excluded.updated_ts`, symbol, sessionStart.UTC().UnixMilli(), 0, 0, boolInt(complete), time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) SaveVolumeProfileSnapshot(ctx context.Context, snapshot domain.VolumeProfileSnapshot) error {
	return s.SaveVolumeProfileSnapshots(ctx, []domain.VolumeProfileSnapshot{snapshot})
}

func (s *Store) SaveVolumeProfileSnapshots(ctx context.Context, snapshots []domain.VolumeProfileSnapshot) error {
	if len(snapshots) == 0 {
		return nil
	}
	tx, err := s.volume().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.PrepareContext(ctx, `
INSERT INTO volume_profile_snapshots(symbol,ts,session_ts,val,vah,total_volume_usd,complete,poc)
VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(symbol,ts) DO UPDATE SET
  session_ts=excluded.session_ts,val=excluded.val,vah=excluded.vah,
  total_volume_usd=excluded.total_volume_usd,complete=excluded.complete,
  poc=COALESCE(excluded.poc,volume_profile_snapshots.poc)`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, snapshot := range snapshots {
		if _, err = statement.ExecContext(ctx, snapshot.Symbol, snapshot.Time.UTC().UnixMilli(), snapshot.SessionStart.UTC().UnixMilli(), snapshot.VAL, snapshot.VAH, snapshot.TotalVolumeUSD, boolInt(snapshot.Complete), snapshot.POC); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) VolumeProfileSnapshots(ctx context.Context, symbol string, from, before time.Time) ([]domain.VolumeProfileSnapshot, error) {
	poc := "poc"
	if s.legacyVolumeSnapshots {
		poc = "NULL"
	}
	rows, err := s.volume().QueryContext(ctx, `SELECT ts,session_ts,val,vah,total_volume_usd,complete,`+poc+` FROM volume_profile_snapshots WHERE symbol=? AND ts>=? AND ts<? ORDER BY ts`, symbol, from.UTC().UnixMilli(), before.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.VolumeProfileSnapshot
	for rows.Next() {
		var snapshot domain.VolumeProfileSnapshot
		var timestamp, session int64
		var complete int
		snapshot.Symbol = symbol
		if err = rows.Scan(&timestamp, &session, &snapshot.VAL, &snapshot.VAH, &snapshot.TotalVolumeUSD, &complete, &snapshot.POC); err != nil {
			return nil, err
		}
		snapshot.Time = time.UnixMilli(timestamp).UTC()
		snapshot.SessionStart = time.UnixMilli(session).UTC()
		snapshot.Complete = complete != 0
		out = append(out, snapshot)
	}
	return out, rows.Err()
}

func (s *Store) MarkArchiveImport(ctx context.Context, symbol string, day time.Time, status, message string) error {
	_, err := s.volume().ExecContext(ctx, `INSERT INTO volume_archive_imports(symbol,day,status,error,updated_ts) VALUES(?,?,?,?,?) ON CONFLICT(symbol,day) DO UPDATE SET status=excluded.status,error=excluded.error,updated_ts=excluded.updated_ts`, symbol, day.UTC().Format("2006-01-02"), status, message, time.Now().UTC().UnixMilli())
	return err
}

func (s *Store) ArchiveImported(ctx context.Context, symbol string, day time.Time) (bool, error) {
	var status string
	err := s.volume().QueryRowContext(ctx, `SELECT status FROM volume_archive_imports WHERE symbol=? AND day=?`, symbol, day.UTC().Format("2006-01-02")).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return status == volumeprofile.ArchiveStatus, err
}

func (s *Store) CompleteArchiveDays(ctx context.Context, symbol string, from, before time.Time) (int, error) {
	var count int
	err := s.volume().QueryRowContext(ctx, `SELECT COUNT(*) FROM volume_archive_imports WHERE symbol=? AND status=? AND day>=? AND day<?`, symbol, volumeprofile.ArchiveStatus, from.UTC().Format("2006-01-02"), before.UTC().Format("2006-01-02")).Scan(&count)
	return count, err
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *Store) PruneBefore(ctx context.Context, before time.Time) error {
	cutoff := before.UTC().UnixMilli()
	for _, q := range []struct {
		table, column string
	}{
		{"candles", "ts"},
		{"predictions", "ts"},
		{"liquidations", "event_ts"},
	} {
		if _, err := s.pruneBatches(ctx, q.table, q.column, cutoff); err != nil {
			return err
		}
	}
	profileCutoff := time.Now().UTC().Add(-72 * time.Hour).UnixMilli()
	for _, table := range []string{"volume_profile_levels", "volume_profile_cursors"} {
		if _, err := s.pruneBatches(ctx, table, "session_ts", profileCutoff); err != nil {
			return err
		}
	}
	if _, err := s.pruneBatches(ctx, "volume_archive_imports", "day", before.UTC().Format("2006-01-02")); err != nil {
		return err
	}
	_, err := s.pruneBatches(ctx, "auth_sessions", "expires_ts", time.Now().UTC().UnixMilli())
	return err
}

const pruneBatchSize = 2000

// pruneBatches bounds each write transaction so daily retention cannot hold the
// single SQLite writer for the duration of a large historical cleanup. Table and
// column are internal constants supplied by the retention methods, never input.
func (s *Store) pruneBatches(ctx context.Context, table, column string, cutoff any) (int64, error) {
	var total int64
	query := `DELETE FROM ` + table + ` WHERE rowid IN (SELECT rowid FROM ` + table + ` WHERE ` + column + `<? LIMIT ?)`
	for {
		result, err := s.databaseForTable(table).ExecContext(ctx, query, cutoff, pruneBatchSize)
		if err != nil {
			return total, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += count
		if count < pruneBatchSize {
			return total, nil
		}
	}
}
func (s *Store) SaveBacktest(ctx context.Context, r domain.BacktestReport) error {
	if r.DataSource == "" {
		r.DataSource = domain.DataSourceBinanceUSDM
	}
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	_, e = s.models().ExecContext(ctx, `INSERT INTO backtests(symbol,payload,updated_ts)VALUES(?,?,?) ON CONFLICT(symbol)DO UPDATE SET payload=excluded.payload,updated_ts=excluded.updated_ts`, r.Symbol, b, time.Now().UTC().UnixMilli())
	return e
}
func (s *Store) Backtest(ctx context.Context, symbol string) (domain.BacktestReport, error) {
	var b []byte
	e := s.models().QueryRowContext(ctx, `SELECT payload FROM backtests WHERE symbol=?`, symbol).Scan(&b)
	if e != nil {
		return domain.BacktestReport{}, fmt.Errorf("backtest unavailable: %w", e)
	}
	var r domain.BacktestReport
	e = json.Unmarshal(b, &r)
	if e == nil && r.DataSource != domain.DataSourceBinanceUSDM {
		return domain.BacktestReport{}, errors.New("binance-only backtest unavailable")
	}
	return r, e
}
