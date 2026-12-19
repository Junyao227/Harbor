// Package store 封装 SQLite 访问。WAL + 单写连接，读用连接池。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound 表示没有匹配行。
var ErrNotFound = errors.New("not found")

// Store 持有数据库句柄。
type Store struct {
	db   *sql.DB
	path string
}

// Open 打开库、套用 PRAGMA、建表并跑迁移。
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// SQLite 单写；连接数压到 1 避免 BUSY。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Store{db: db, path: path}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, p := range []string{
		"journal_mode=WAL",
		"busy_timeout=8000",
		"synchronous=NORMAL",
		"foreign_keys=ON",
	} {
		if _, err := db.ExecContext(ctx, "PRAGMA "+p); err != nil {
			db.Close()
			return nil, fmt.Errorf("pragma %s: %w", p, err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭库。
func (s *Store) Close() error { return s.db.Close() }

// DB 暴露底层句柄给上层测试用。
func (s *Store) DB() *sql.DB { return s.db }

const schemaVersion = 4

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			val TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			api_key TEXT NOT NULL DEFAULT '',
			proxy TEXT NOT NULL DEFAULT '',
			domain TEXT NOT NULL DEFAULT 'icloud.com',
			region TEXT NOT NULL DEFAULT 'RAND',
			default_jobs INTEGER NOT NULL DEFAULT 1,
			default_wait INTEGER NOT NULL DEFAULT 5,
			add_password INTEGER NOT NULL DEFAULT 1,
			add_mfa INTEGER NOT NULL DEFAULT 1,
			add_phone INTEGER NOT NULL DEFAULT 0,
			phone_service TEXT NOT NULL DEFAULT 'dr',
			phone_min_price REAL NOT NULL DEFAULT 0.03,
			phone_max_price REAL NOT NULL DEFAULT 0.09,
			phone_country TEXT NOT NULL DEFAULT '',
			auto_session_check INTEGER NOT NULL DEFAULT 1,
			session_check_hours REAL NOT NULL DEFAULT 6,
			session_watch_concurrency INTEGER NOT NULL DEFAULT 5,
			price_watch_concurrency INTEGER NOT NULL DEFAULT 10,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS accounts (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			password TEXT NOT NULL DEFAULT '',
			totp_secret TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			birthdate TEXT NOT NULL DEFAULT '',
			token TEXT NOT NULL DEFAULT '',
			proxy TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '',
			has_password INTEGER NOT NULL DEFAULT 0,
			mfa_state TEXT NOT NULL DEFAULT 'none',
			attempts INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			price_country TEXT NOT NULL DEFAULT '',
			price_currency TEXT NOT NULL DEFAULT '',
			price_plus REAL NOT NULL DEFAULT 0,
			price_pro REAL NOT NULL DEFAULT 0,
			price_at INTEGER NOT NULL DEFAULT 0,
			promo_state TEXT NOT NULL DEFAULT '',
			promo_label TEXT NOT NULL DEFAULT '',
			plan_type TEXT NOT NULL DEFAULT '',
			session_json TEXT NOT NULL DEFAULT '',
			session_at INTEGER NOT NULL DEFAULT 0,
			session_checked_at INTEGER NOT NULL DEFAULT 0,
			phone TEXT NOT NULL DEFAULT '',
			phone_country TEXT NOT NULL DEFAULT '',
			phone_state TEXT NOT NULL DEFAULT '',
			deleted INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_kind ON accounts(has_password, totp_secret, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_mfa_state ON accounts(mfa_state)`,
		`CREATE TABLE IF NOT EXISTS mfa_events (
			id INTEGER PRIMARY KEY,
			account_id INTEGER NOT NULL,
			q INTEGER NOT NULL,
			event TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS run_items (
			id INTEGER PRIMARY KEY,
			run_id INTEGER NOT NULL,
			email TEXT NOT NULL DEFAULT '',
			stage TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT 'running',
			note TEXT NOT NULL DEFAULT '',
			at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS runs (
			id INTEGER PRIMARY KEY,
			started_at INTEGER NOT NULL,
			ended_at INTEGER NOT NULL DEFAULT 0,
			total INTEGER NOT NULL DEFAULT 0,
			ok INTEGER NOT NULL DEFAULT 0,
			fail INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS phone_country_stats (
			country_id TEXT PRIMARY KEY,
			country_name TEXT NOT NULL DEFAULT '',
			ok_count INTEGER NOT NULL DEFAULT 0,
			fail_count INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS phone_provider_stats (
			country_id TEXT NOT NULL,
			provider_id TEXT NOT NULL,
			ok_count INTEGER NOT NULL DEFAULT 0,
			fail_count INTEGER NOT NULL DEFAULT 0,
			consecutive_fails INTEGER NOT NULL DEFAULT 0,
			cooldown_until INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (country_id, provider_id)
		)`,
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("schema: %w", err)
		}
	}
	// 确保 accounts 包含 deleted、session_checked_at、promo_state、promo_label、plan_type 列（兼容已有库）
	for _, c := range []struct{ name, decl string }{
		{"deleted", "INTEGER NOT NULL DEFAULT 0"},
		{"session_checked_at", "INTEGER NOT NULL DEFAULT 0"},
		{"promo_state", "TEXT NOT NULL DEFAULT ''"},
		{"promo_label", "TEXT NOT NULL DEFAULT ''"},
		{"plan_type", "TEXT NOT NULL DEFAULT ''"},
		{"fp_json", "TEXT NOT NULL DEFAULT ''"},
	} {
		var n int
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('accounts') WHERE name=?`, c.name).Scan(&n)
		if n == 0 {
			_, _ = s.db.ExecContext(ctx, `ALTER TABLE accounts ADD COLUMN `+c.name+` `+c.decl)
		}
	}
	// 确保 settings 包含定时会话巡检与并发配置列（兼容已有库）
	for _, c := range []struct{ name, decl string }{
		{"auto_session_check", "INTEGER NOT NULL DEFAULT 1"},
		{"session_check_hours", "REAL NOT NULL DEFAULT 6"},
		{"session_watch_concurrency", "INTEGER NOT NULL DEFAULT 5"},
		{"price_watch_concurrency", "INTEGER NOT NULL DEFAULT 10"},
	} {
		var n int
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('settings') WHERE name=?`, c.name).Scan(&n)
		if n == 0 {
			_, _ = s.db.ExecContext(ctx, `ALTER TABLE settings ADD COLUMN `+c.name+` `+c.decl)
		}
	}
	// 确保 phone_provider_stats 包含连续失败与冷却截止列（兼容已有库）
	for _, c := range []struct{ name, decl string }{
		{"consecutive_fails", "INTEGER NOT NULL DEFAULT 0"},
		{"cooldown_until", "INTEGER NOT NULL DEFAULT 0"},
	} {
		var n int
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('phone_provider_stats') WHERE name=?`, c.name).Scan(&n)
		if n == 0 {
			_, _ = s.db.ExecContext(ctx, `ALTER TABLE phone_provider_stats ADD COLUMN `+c.name+` `+c.decl)
		}
	}
	var cur int
	err := s.db.QueryRowContext(ctx, `SELECT CAST(val AS INTEGER) FROM meta WHERE key='schema'`).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO meta(key,val) VALUES('schema',?)`, schemaVersion)
		return err
	}
	if err != nil {
		return err
	}
	if cur < schemaVersion {
		// v2：设置表补 region 列（旧库没有）
		var has int
		_ = s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pragma_table_info('settings') WHERE name='region'`).Scan(&has)
		if has == 0 {
			if _, err := s.db.ExecContext(ctx,
				`ALTER TABLE settings ADD COLUMN region TEXT NOT NULL DEFAULT 'US'`); err != nil {
				return fmt.Errorf("migrate v2: %w", err)
			}
		}
		// v3 & v4：账号表补查价与手机号字段
		cols := []struct{ name, decl string }{
			{"price_country", "TEXT NOT NULL DEFAULT ''"},
			{"price_currency", "TEXT NOT NULL DEFAULT ''"},
			{"price_plus", "REAL NOT NULL DEFAULT 0"},
			{"price_pro", "REAL NOT NULL DEFAULT 0"},
			{"price_at", "INTEGER NOT NULL DEFAULT 0"},
			{"session_json", "TEXT NOT NULL DEFAULT ''"},
			{"session_at", "INTEGER NOT NULL DEFAULT 0"},
			{"phone", "TEXT NOT NULL DEFAULT ''"},
			{"phone_country", "TEXT NOT NULL DEFAULT ''"},
			{"phone_state", "TEXT NOT NULL DEFAULT ''"},
		}
		for _, c := range cols {
			var n int
			_ = s.db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM pragma_table_info('accounts') WHERE name=?`, c.name).Scan(&n)
			if n == 0 {
				if _, err := s.db.ExecContext(ctx,
					`ALTER TABLE accounts ADD COLUMN `+c.name+` `+c.decl); err != nil {
					return fmt.Errorf("migrate accounts %s: %w", c.name, err)
				}
			}
		}
		// v4：设置表补 add-phone 相关字段
		scols := []struct{ name, decl string }{
			{"add_phone", "INTEGER NOT NULL DEFAULT 0"},
			{"phone_service", "TEXT NOT NULL DEFAULT 'dr'"},
			{"phone_min_price", "REAL NOT NULL DEFAULT 0.03"},
			{"phone_max_price", "REAL NOT NULL DEFAULT 0.09"},
			{"phone_country", "TEXT NOT NULL DEFAULT ''"},
		}
		for _, c := range scols {
			var n int
			_ = s.db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM pragma_table_info('settings') WHERE name=?`, c.name).Scan(&n)
			if n == 0 {
				if _, err := s.db.ExecContext(ctx,
					`ALTER TABLE settings ADD COLUMN `+c.name+` `+c.decl); err != nil {
					return fmt.Errorf("migrate settings %s: %w", c.name, err)
				}
			}
		}
		_, err = s.db.ExecContext(ctx,
			`UPDATE meta SET val=? WHERE key='schema'`, schemaVersion)
	}
	return err
}

// SchemaVersion 供测试核对迁移结果。
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx,
		`SELECT CAST(val AS INTEGER) FROM meta WHERE key='schema'`).Scan(&v)
	return v, err
}

// now 统一时间戳，便于测试替换。
var now = func() int64 { return time.Now().Unix() }
