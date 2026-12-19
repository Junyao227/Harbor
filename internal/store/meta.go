package store

import (
	"context"
	"database/sql"
	"errors"
)

// GetMeta 读取 meta 表中的键值；不存在返回空串和 nil。
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT val FROM meta WHERE key=?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// SetMeta 写入或更新 meta 键值。
func (s *Store) SetMeta(ctx context.Context, key, val string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta(key, val) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET val=excluded.val`,
		key, val)
	return err
}

// SetMetaIfAbsent 仅在键不存在时原子写入，并返回最终落库的值。
func (s *Store) SetMetaIfAbsent(ctx context.Context, key, val string) (string, error) {
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO meta(key, val) VALUES(?, ?)`,
		key, val); err != nil {
		return "", err
	}
	return s.GetMeta(ctx, key)
}
