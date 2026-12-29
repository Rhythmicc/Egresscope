package gatewaypanel

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const LatestSchemaVersion = 18

// DB wraps the pure-Go modernc.org/sqlite database connection with serialized access
// and full compatibility with the existing Python v18 SQLite schema.
type DB struct {
	SQL     *sql.DB
	Path    string
	DataDir string
}

// OpenDB opens (or creates) the SQLite database with WAL, foreign keys, and busy_timeout.
func OpenDB(dataDir, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	chownToDataDir(dataDir, filepath.Dir(path))

	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)", path)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite handles concurrent goroutines best through a single pooled connection in WAL mode.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=10000",
	} {
		if _, err := sqlDB.Exec(pragma); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("sqlite %s: %w", pragma, err)
		}
	}

	_ = os.Chmod(path, 0o600)
	chownToDataDir(dataDir, path)
	chownToDataDir(dataDir, path+"-wal")
	chownToDataDir(dataDir, path+"-shm")

	return &DB{SQL: sqlDB, Path: path, DataDir: dataDir}, nil
}

// Close closes the underlying SQLite connection.
func (d *DB) Close() error {
	if d == nil || d.SQL == nil {
		return nil
	}
	return d.SQL.Close()
}

// Ping verifies database availability.
func (d *DB) Ping() bool {
	if d == nil || d.SQL == nil {
		return false
	}
	var one int
	return d.SQL.QueryRow("SELECT 1").Scan(&one) == nil
}

// WithTx executes fn inside a SQLite transaction.
func (d *DB) WithTx(fn func(tx *sql.Tx) error) error {
	tx, err := d.SQL.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func tableColumnsTx(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

type migrationFunc func(tx *sql.Tx) error

var dbMigrations = []migrationFunc{
	migration1,
	migration2,
	migration3,
	migration4,
	migration5,
	migration6,
	migration7,
	migration8,
	migration9,
	migration10,
	migration11,
	migration12,
	migration13,
	migration14,
	migration15,
	migration16,
	migration17,
	migration18,
}

// Migrate applies all pending schema migrations (1..18), 100% compatible with existing ssslab-proxy.db.
func (d *DB) Migrate() error {
	if _, err := d.SQL.Exec(
		`CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL DEFAULT (unixepoch()))`,
	); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied := make(map[int]bool)
	rows, err := d.SQL.Query("SELECT version FROM schema_migrations")
	if err != nil {
		return err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return err
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for idx, fn := range dbMigrations {
		version := idx + 1
		if applied[version] {
			continue
		}
		if err := d.WithTx(func(tx *sql.Tx) error {
			if err := fn(tx); err != nil {
				return fmt.Errorf("migration %d: %w", version, err)
			}
			if _, err := tx.Exec("INSERT INTO schema_migrations(version) VALUES(?)", version); err != nil {
				return err
			}
			_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version=%d", version))
			return err
		}); err != nil {
			return err
		}
	}

	var userVersion int
	if err := d.SQL.QueryRow("PRAGMA user_version").Scan(&userVersion); err != nil {
		return err
	}
	if userVersion > LatestSchemaVersion {
		return fmt.Errorf("database schema %d is newer than supported %d", userVersion, LatestSchemaVersion)
	}

	_ = os.Chmod(d.Path, 0o600)
	chownToDataDir(d.DataDir, d.Path)
	chownToDataDir(d.DataDir, d.Path+"-wal")
	chownToDataDir(d.DataDir, d.Path+"-shm")
	return nil
}

// BackfillDailyRollups repairs recent rollups day-by-day in short per-day transactions
// without replacing the oldest partial-retention day. Immutable historical days older than
// yesterday that already have rollup rows are skipped to avoid multi-GB full-table scans on boot.
func (d *DB) BackfillDailyRollups(loc *time.Location, retentionDays int) error {
	now := time.Now().Unix()
	if retentionDays < 1 {
		retentionDays = 30
	}
	firstFullDay := calendarStart(loc, "day", now-int64(retentionDays)*86400) + 86400
	currentDay := calendarStart(loc, "day", now)
	yesterdayDay := currentDay - 86400

	for dayStart := firstFullDay; dayStart <= currentDay; dayStart += 86400 {
		dayEnd := dayStart + 86400
		needTraffic := true
		needDetail := true
		if dayStart < yesterdayDay {
			var exists int
			if d.SQL.QueryRow("SELECT 1 FROM traffic_daily_rollups WHERE day_start = ? LIMIT 1", dayStart).Scan(&exists) == nil {
				needTraffic = false
			}
			if d.SQL.QueryRow("SELECT 1 FROM traffic_detail_daily_rollups WHERE day_start = ? LIMIT 1", dayStart).Scan(&exists) == nil {
				needDetail = false
			}
			if !needTraffic && !needDetail {
				continue
			}
		}
		if err := d.WithTx(func(tx *sql.Tx) error {
			if needTraffic {
				if _, err := tx.Exec(
					`INSERT OR REPLACE INTO traffic_daily_rollups(day_start,device,chain,up_bytes,down_bytes,active_peak,samples)
					 SELECT ?, device, chain, SUM(up_bytes), SUM(down_bytes), MAX(active), COUNT(*)
					 FROM traffic_samples WHERE ts >= ? AND ts < ?
					 GROUP BY device, chain`,
					dayStart, dayStart, dayEnd,
				); err != nil {
					return err
				}
			}
			if needDetail {
				if _, err := tx.Exec(
					`INSERT OR REPLACE INTO traffic_detail_daily_rollups(day_start,device,service,host,exit_mode,up_bytes,down_bytes,connections)
					 SELECT ?, device, service, host, exit_mode, SUM(up_bytes), SUM(down_bytes), SUM(connections)
					 FROM traffic_detail_samples WHERE ts >= ? AND ts < ?
					 GROUP BY device, service, host, exit_mode`,
					dayStart, dayStart, dayEnd,
				); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// RecordAudit writes an audit_log entry.
func (d *DB) RecordAudit(actorID *int64, action, resourceType string, resourceID *string, result string, detail map[string]any) {
	if result == "" {
		result = "ok"
	}
	if detail == nil {
		detail = map[string]any{}
	}
	encoded, _ := json.Marshal(detail)
	_, _ = d.SQL.Exec(
		`INSERT INTO audit_log(actor_id,action,resource_type,resource_id,result,detail_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		actorID, action, resourceType, resourceID, result, string(encoded), time.Now().Unix(),
	)
}

// RecordGatewayEvent inserts a gateway_events entry (deduplicated on eventKey when non-nil) and trims expired rows.
func (d *DB) RecordGatewayEvent(eventRetentionDays int, level, category, title, message string, detail map[string]any, eventKey *string) {
	switch level {
	case "info", "warning", "error":
	default:
		level = "info"
	}
	if detail == nil {
		detail = map[string]any{}
	}
	encoded, _ := json.Marshal(detail)
	now := time.Now().Unix()
	if eventRetentionDays < 1 {
		eventRetentionDays = 90
	}
	_, _ = d.SQL.Exec(
		`INSERT OR IGNORE INTO gateway_events(event_key,level,category,title,message,detail_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		eventKey, level, truncateRunes(category, 40), truncateRunes(title, 120), truncateRunes(message, 1200), string(encoded), now,
	)
	_, _ = d.SQL.Exec(`DELETE FROM gateway_events WHERE created_at < ?`, now-int64(eventRetentionDays)*86400)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

func migration1(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'viewer',
			allowed_devices TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS traffic_samples (
			ts INTEGER NOT NULL,
			device TEXT NOT NULL,
			chain TEXT NOT NULL,
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			active INTEGER NOT NULL,
			interval_seconds INTEGER NOT NULL DEFAULT 10
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_ts ON traffic_samples(ts);
		CREATE INDEX IF NOT EXISTS idx_traffic_device_ts ON traffic_samples(device, ts);
		CREATE TABLE IF NOT EXISTS traffic_detail_samples (
			ts INTEGER NOT NULL,
			device TEXT NOT NULL,
			service TEXT NOT NULL,
			host TEXT NOT NULL,
			exit_mode TEXT NOT NULL DEFAULT 'unknown',
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			connections INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_detail_ts ON traffic_detail_samples(ts);
		CREATE INDEX IF NOT EXISTS idx_traffic_detail_device_ts ON traffic_detail_samples(device, ts);
		CREATE INDEX IF NOT EXISTS idx_traffic_detail_service_ts ON traffic_detail_samples(service, ts);
		CREATE TABLE IF NOT EXISTS traffic_daily_rollups (
			day_start INTEGER NOT NULL,
			device TEXT NOT NULL,
			chain TEXT NOT NULL,
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			active_peak INTEGER NOT NULL,
			samples INTEGER NOT NULL,
			PRIMARY KEY(day_start, device, chain)
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_daily_device_day ON traffic_daily_rollups(device, day_start);
		CREATE TABLE IF NOT EXISTS traffic_detail_daily_rollups (
			day_start INTEGER NOT NULL,
			device TEXT NOT NULL,
			service TEXT NOT NULL,
			host TEXT NOT NULL,
			exit_mode TEXT NOT NULL DEFAULT 'unknown',
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			connections INTEGER NOT NULL,
			PRIMARY KEY(day_start, device, service, host, exit_mode)
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_detail_daily_device_day ON traffic_detail_daily_rollups(device, day_start);
		CREATE INDEX IF NOT EXISTS idx_traffic_detail_daily_service_day ON traffic_detail_daily_rollups(service, day_start);
		CREATE TABLE IF NOT EXISTS traffic_flow_samples (
			ts INTEGER NOT NULL,
			device TEXT NOT NULL,
			rule TEXT NOT NULL,
			chain TEXT NOT NULL,
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_flow_device_ts ON traffic_flow_samples(device, ts);
		CREATE TABLE IF NOT EXISTS traffic_flow_daily_rollups (
			day_start INTEGER NOT NULL,
			device TEXT NOT NULL,
			rule TEXT NOT NULL,
			chain TEXT NOT NULL,
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			PRIMARY KEY(day_start, device, rule, chain)
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_flow_daily_device_day ON traffic_flow_daily_rollups(device, day_start);
		CREATE TABLE IF NOT EXISTS collector_state (
			key TEXT PRIMARY KEY,
			value INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS connection_cursors (
			id TEXT PRIMARY KEY,
			upload_bytes INTEGER NOT NULL,
			download_bytes INTEGER NOT NULL,
			seen_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_connection_cursors_seen ON connection_cursors(seen_at);
		CREATE TABLE IF NOT EXISTS subscriptions (
			id TEXT PRIMARY KEY,
			owner_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			url TEXT NOT NULL,
			interval_seconds INTEGER NOT NULL DEFAULT 21600,
			enabled INTEGER NOT NULL DEFAULT 1,
			gateway_enabled INTEGER NOT NULL DEFAULT 0,
			source_format TEXT,
			node_count INTEGER NOT NULL DEFAULT 0,
			payload_json TEXT,
			usage_json TEXT,
			delivery_token TEXT UNIQUE NOT NULL,
			fetched_at INTEGER,
			next_refresh_at INTEGER,
			last_error TEXT,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			FOREIGN KEY(owner_id) REFERENCES users(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_subscriptions_owner ON subscriptions(owner_id, created_at);
		CREATE INDEX IF NOT EXISTS idx_subscriptions_refresh ON subscriptions(enabled, next_refresh_at);
	`)
	return err
}

func migration2(tx *sql.Tx) error {
	if cols, err := tableColumnsTx(tx, "traffic_samples"); err != nil {
		return err
	} else if !cols["interval_seconds"] {
		if _, err := tx.Exec("ALTER TABLE traffic_samples ADD COLUMN interval_seconds INTEGER NOT NULL DEFAULT 10"); err != nil {
			return err
		}
	}
	if cols, err := tableColumnsTx(tx, "traffic_detail_samples"); err != nil {
		return err
	} else if !cols["exit_mode"] {
		if _, err := tx.Exec("ALTER TABLE traffic_detail_samples ADD COLUMN exit_mode TEXT NOT NULL DEFAULT 'unknown'"); err != nil {
			return err
		}
	}
	if cols, err := tableColumnsTx(tx, "traffic_detail_daily_rollups"); err != nil {
		return err
	} else if !cols["exit_mode"] {
		_, err := tx.Exec(`
			ALTER TABLE traffic_detail_daily_rollups RENAME TO traffic_detail_daily_rollups_legacy;
			CREATE TABLE traffic_detail_daily_rollups (
				day_start INTEGER NOT NULL,
				device TEXT NOT NULL,
				service TEXT NOT NULL,
				host TEXT NOT NULL,
				exit_mode TEXT NOT NULL DEFAULT 'unknown',
				up_bytes INTEGER NOT NULL,
				down_bytes INTEGER NOT NULL,
				connections INTEGER NOT NULL,
				PRIMARY KEY(day_start, device, service, host, exit_mode)
			);
			INSERT INTO traffic_detail_daily_rollups(day_start,device,service,host,exit_mode,up_bytes,down_bytes,connections)
			SELECT day_start,device,service,host,'unknown',up_bytes,down_bytes,connections
			FROM traffic_detail_daily_rollups_legacy;
			DROP TABLE traffic_detail_daily_rollups_legacy;
			CREATE INDEX idx_traffic_detail_daily_device_day ON traffic_detail_daily_rollups(device, day_start);
			CREATE INDEX idx_traffic_detail_daily_service_day ON traffic_detail_daily_rollups(service, day_start);
		`)
		return err
	}
	return nil
}

func migration3(tx *sql.Tx) error {
	if cols, err := tableColumnsTx(tx, "users"); err != nil {
		return err
	} else if !cols["session_version"] {
		if _, err := tx.Exec("ALTER TABLE users ADD COLUMN session_version INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS traffic_class_daily_rollups (
			day_start INTEGER NOT NULL,
			device TEXT NOT NULL,
			route_class TEXT NOT NULL CHECK(route_class IN ('direct','proxy','unknown')),
			up_bytes INTEGER NOT NULL,
			down_bytes INTEGER NOT NULL,
			PRIMARY KEY(day_start, device, route_class)
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_class_device_day ON traffic_class_daily_rollups(device, day_start);
		CREATE TABLE IF NOT EXISTS connection_sessions (
			id TEXT PRIMARY KEY,
			device TEXT NOT NULL,
			host TEXT NOT NULL,
			destination_ip TEXT NOT NULL,
			destination_port TEXT NOT NULL,
			network TEXT NOT NULL,
			rule TEXT NOT NULL,
			chain TEXT NOT NULL,
			started_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL,
			ended_at INTEGER,
			upload_bytes INTEGER NOT NULL,
			download_bytes INTEGER NOT NULL,
			termination_reason TEXT,
			terminated_by INTEGER REFERENCES users(id) ON DELETE SET NULL
		);
		CREATE INDEX IF NOT EXISTS idx_connection_sessions_device_seen ON connection_sessions(device, last_seen_at);
		CREATE TABLE IF NOT EXISTS audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			action TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT,
			result TEXT NOT NULL,
			detail_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_audit_log_created ON audit_log(created_at);
	`); err != nil {
		return err
	}
	_, err := tx.Exec(`
		INSERT INTO traffic_class_daily_rollups(day_start,device,route_class,up_bytes,down_bytes)
		SELECT day_start,device,
		       CASE WHEN instr(chain, 'DIRECT') > 0 THEN 'direct'
		            WHEN chain = '' OR chain = 'UNKNOWN' THEN 'unknown'
		            ELSE 'proxy' END,
		       SUM(up_bytes),SUM(down_bytes)
		FROM traffic_flow_daily_rollups
		GROUP BY day_start,device,
		         CASE WHEN instr(chain, 'DIRECT') > 0 THEN 'direct'
		              WHEN chain = '' OR chain = 'UNKNOWN' THEN 'unknown'
		              ELSE 'proxy' END
		ON CONFLICT(day_start,device,route_class) DO NOTHING
	`)
	return err
}

func migration4(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_connection_sessions_seen ON connection_sessions(last_seen_at DESC);
		CREATE INDEX IF NOT EXISTS idx_connection_sessions_status_seen ON connection_sessions(ended_at, last_seen_at DESC);
	`)
	return err
}

func migration5(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS gateway_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_key TEXT UNIQUE,
			level TEXT NOT NULL CHECK(level IN ('info','warning','error')),
			category TEXT NOT NULL,
			title TEXT NOT NULL,
			message TEXT NOT NULL DEFAULT '',
			detail_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_gateway_events_created ON gateway_events(created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_gateway_events_level_created ON gateway_events(level, created_at DESC);
	`)
	return err
}

func migration6(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "subscriptions")
	if err != nil {
		return err
	}
	additions := [][2]string{
		{"raw_payload_json", "TEXT"},
		{"filter_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"filter_source", "TEXT NOT NULL DEFAULT 'manual'"},
		{"filter_updated_at", "INTEGER"},
		{"ai_analysis_json", "TEXT"},
	}
	for _, col := range additions {
		if !cols[col[0]] {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE subscriptions ADD COLUMN %s %s", col[0], col[1])); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("UPDATE subscriptions SET raw_payload_json = payload_json WHERE raw_payload_json IS NULL AND payload_json IS NOT NULL"); err != nil {
		return err
	}
	_, err = tx.Exec(`
		CREATE TABLE IF NOT EXISTS ai_settings (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			provider TEXT NOT NULL CHECK(provider IN ('deepseek','openrouter')),
			model TEXT NOT NULL,
			api_key TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		);
	`)
	return err
}

func migration7(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "connection_sessions")
	if err != nil {
		return err
	}
	additions := [][2]string{
		{"rule_type", "TEXT NOT NULL DEFAULT ''"},
		{"rule_payload", "TEXT NOT NULL DEFAULT ''"},
		{"rule_source", "TEXT NOT NULL DEFAULT 'unknown'"},
		{"rule_source_id", "TEXT NOT NULL DEFAULT ''"},
		{"rule_label", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, col := range additions {
		if !cols[col[0]] {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE connection_sessions ADD COLUMN %s %s", col[0], col[1])); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("UPDATE connection_sessions SET rule_label = rule WHERE rule_label = ''"); err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE connection_sessions SET rule_type = 'RuleSet', rule_payload = rule WHERE rule_payload = '' AND rule LIKE 'ssslab-%'")
	return err
}

func migration8(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS traffic_anomaly_settings (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			enabled INTEGER NOT NULL DEFAULT 1,
			autonomous INTEGER NOT NULL DEFAULT 0,
			threshold_bytes INTEGER NOT NULL DEFAULT 5368709120,
			action_policy TEXT NOT NULL DEFAULT 'ai' CHECK(action_policy IN ('ai','block','direct','alert')),
			cooldown_seconds INTEGER NOT NULL DEFAULT 3600,
			protected_targets TEXT NOT NULL DEFAULT '[]',
			updated_at INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS traffic_anomaly_actions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_key TEXT NOT NULL UNIQUE,
			connection_id TEXT NOT NULL,
			device TEXT NOT NULL DEFAULT '',
			source_ip TEXT NOT NULL DEFAULT '',
			host TEXT NOT NULL DEFAULT '',
			destination_ip TEXT NOT NULL DEFAULT '',
			traffic_bytes INTEGER NOT NULL DEFAULT 0,
			route TEXT NOT NULL DEFAULT 'proxy',
			rule_name TEXT NOT NULL DEFAULT '',
			policy_name TEXT NOT NULL DEFAULT '',
			node_name TEXT NOT NULL DEFAULT '',
			decision TEXT NOT NULL CHECK(decision IN ('block','direct','alert')),
			reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL CHECK(status IN ('analyzing','alerted','executed','skipped','failed')),
			rule_content TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_traffic_anomaly_actions_created ON traffic_anomaly_actions(created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_traffic_anomaly_actions_target ON traffic_anomaly_actions(host,destination_ip,created_at DESC);
	`)
	return err
}

func migration9(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS github_sync_settings (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			repo TEXT NOT NULL DEFAULT '',
			branch TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '',
			token TEXT NOT NULL DEFAULT '',
			last_sync_at INTEGER,
			last_error TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`)
	return err
}

func migration10(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS rotation_combos (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			subscription_ids TEXT NOT NULL DEFAULT '[]',
			strategy TEXT NOT NULL DEFAULT 'region_sticky',
			rotate_interval_seconds INTEGER NOT NULL DEFAULT 1800,
			cross_region_interval_seconds INTEGER NOT NULL DEFAULT 259200,
			enabled INTEGER NOT NULL DEFAULT 1,
			gateway_enabled INTEGER NOT NULL DEFAULT 0,
			state_json TEXT NOT NULL DEFAULT '{}',
			last_error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_rotation_combos_enabled ON rotation_combos(enabled, gateway_enabled);
	`)
	return err
}

func migration11(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "rotation_combos")
	if err != nil {
		return err
	}
	if !cols["owner_id"] {
		if _, err := tx.Exec("ALTER TABLE rotation_combos ADD COLUMN owner_id INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if !cols["delivery_token"] {
		if _, err := tx.Exec("ALTER TABLE rotation_combos ADD COLUMN delivery_token TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	_, err = tx.Exec("CREATE INDEX IF NOT EXISTS idx_rotation_combos_owner ON rotation_combos(owner_id)")
	return err
}

func migration12(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS node_regions (
			node_key TEXT PRIMARY KEY,
			subscription_id TEXT NOT NULL,
			node_name TEXT NOT NULL,
			country TEXT NOT NULL DEFAULT '',
			region TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'name' CHECK(source IN ('name','geoip','manual')),
			probed_ip TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_node_regions_subscription ON node_regions(subscription_id);
	`)
	return err
}

func migration13(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "rotation_combos")
	if err != nil {
		return err
	}
	if !cols["ai_assist"] {
		_, err = tx.Exec("ALTER TABLE rotation_combos ADD COLUMN ai_assist INTEGER NOT NULL DEFAULT 0")
	}
	return err
}

func migration14(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "rotation_combos")
	if err != nil {
		return err
	}
	if !cols["rotation_prefs"] {
		_, err = tx.Exec("ALTER TABLE rotation_combos ADD COLUMN rotation_prefs TEXT NOT NULL DEFAULT '[]'")
	}
	return err
}

func migration15(tx *sql.Tx) error {
	cols, err := tableColumnsTx(tx, "subscriptions")
	if err != nil {
		return err
	}
	if !cols["url_repeatable"] {
		if _, err := tx.Exec("ALTER TABLE subscriptions ADD COLUMN url_repeatable INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	if !cols["consumed_at"] {
		if _, err := tx.Exec("ALTER TABLE subscriptions ADD COLUMN consumed_at INTEGER"); err != nil {
			return err
		}
	}
	return nil
}

func migration16(tx *sql.Tx) error {
	// Kept for schema version parity with existing NAS SQLite databases (v18).
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS g94_settings (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			enabled INTEGER NOT NULL DEFAULT 0,
			tunnel_enabled INTEGER NOT NULL DEFAULT 1,
			api_base_url TEXT NOT NULL DEFAULT 'https://www.g94cloud.com',
			gateway_url TEXT NOT NULL DEFAULT 'wss://frp.g94cloud.com/tunnel',
			nexus_uuid TEXT NOT NULL DEFAULT '',
			nexus_secret TEXT NOT NULL DEFAULT '',
			subscription_url TEXT NOT NULL DEFAULT '',
			subscription_id TEXT NOT NULL DEFAULT '',
			mantle_nodes_json TEXT NOT NULL DEFAULT '[]',
			last_sync_at INTEGER,
			last_error TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`)
	return err
}

func migration17(tx *sql.Tx) error {
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_traffic_flow_ts ON traffic_flow_samples(ts)"); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS runtime_peak_rates (
			scope TEXT NOT NULL CHECK(scope IN ('device', 'exit')),
			key TEXT NOT NULL,
			peak_up_rate REAL NOT NULL DEFAULT 0,
			peak_down_rate REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(scope, key)
		)
	`); err != nil {
		return err
	}

	type peakPair struct {
		up   float64
		down float64
	}
	devicePeaks := make(map[string]*peakPair)
	rows, err := tx.Query("SELECT device, up_bytes, down_bytes, interval_seconds FROM traffic_samples")
	if err != nil {
		return err
	}
	for rows.Next() {
		var dev string
		var upBytes, downBytes, interval int64
		if err := rows.Scan(&dev, &upBytes, &downBytes, &interval); err != nil {
			_ = rows.Close()
			return err
		}
		if interval < 1 {
			interval = 1
		}
		upRate := float64(upBytes) / float64(interval)
		downRate := float64(downBytes) / float64(interval)
		cur, ok := devicePeaks[dev]
		if !ok {
			devicePeaks[dev] = &peakPair{up: upRate, down: downRate}
		} else {
			if upRate > cur.up {
				cur.up = upRate
			}
			if downRate > cur.down {
				cur.down = downRate
			}
		}
	}
	_ = rows.Close()

	exitPeaks := make(map[string]*peakPair)
	flowRows, err := tx.Query("SELECT chain, up_bytes, down_bytes FROM traffic_flow_samples")
	if err != nil {
		return err
	}
	for flowRows.Next() {
		var chain string
		var upBytes, downBytes int64
		if err := flowRows.Scan(&chain, &upBytes, &downBytes); err != nil {
			_ = flowRows.Close()
			return err
		}
		upRate := float64(upBytes) / 10.0
		downRate := float64(downBytes) / 10.0
		cur, ok := exitPeaks[chain]
		if !ok {
			exitPeaks[chain] = &peakPair{up: upRate, down: downRate}
		} else {
			if upRate > cur.up {
				cur.up = upRate
			}
			if downRate > cur.down {
				cur.down = downRate
			}
		}
	}
	_ = flowRows.Close()

	now := time.Now().Unix()
	stmt, err := tx.Prepare(`
		INSERT INTO runtime_peak_rates(scope, key, peak_up_rate, peak_down_rate, updated_at)
		VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(scope, key) DO UPDATE SET
			peak_up_rate = MAX(peak_up_rate, excluded.peak_up_rate),
			peak_down_rate = MAX(peak_down_rate, excluded.peak_down_rate),
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for k, v := range devicePeaks {
		if _, err := stmt.Exec("device", k, v.up, v.down, now); err != nil {
			return err
		}
	}
	for k, v := range exitPeaks {
		if _, err := stmt.Exec("exit", k, v.up, v.down, now); err != nil {
			return err
		}
	}
	return nil
}

func migration18(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);
	`)
	return err
}
