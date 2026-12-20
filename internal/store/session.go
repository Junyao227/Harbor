package store

import (
	"context"
	"fmt"
	"strings"
)

// SessionOverview 汇总未删除账号的会话与优惠价覆盖情况。
type SessionOverview struct {
	Total       int `json:"total"`
	Refreshed   int `json:"refreshed"`
	Unrefreshed int `json:"unrefreshed"`
	Due         int `json:"due"`
	Priced      int `json:"priced"`
	Unpriced    int `json:"unpriced"`
}

// GetSessionOverview 统计未删除且已绑 2FA 账号的会话与查价进度（查价池仅含 free 或未识别套餐账号）。
func (s *Store) GetSessionOverview(ctx context.Context, cutoffUnix int64) (SessionOverview, error) {
	var ov SessionOverview
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN session_at > 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN session_at = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN password <> '' AND NOT (price_at > 0 AND LOWER(TRIM(COALESCE(promo_state, ''))) = 'none') AND (CASE WHEN session_checked_at > session_at THEN session_checked_at ELSE session_at END) <= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (plan_type = '' OR LOWER(plan_type) = 'free') AND price_at > 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN (plan_type = '' OR LOWER(plan_type) = 'free') AND price_at = 0 THEN 1 ELSE 0 END), 0)
		FROM accounts
		WHERE deleted = 0 AND totp_secret <> ''
	`, cutoffUnix).Scan(&ov.Total, &ov.Refreshed, &ov.Unrefreshed, &ov.Due, &ov.Priced, &ov.Unpriced)
	return ov, err
}

// ListWatchAccounts 分页查询用于「定时会话巡检」与「自动查优惠价」页面的账号列表（仅限已绑 2FA、未删除账号，不限是否接码）。
func (s *Store) ListWatchAccounts(ctx context.Context, filter string, cutoffUnix int64, page, size int, q string) ([]Account, int, error) {
	where := "deleted = 0 AND totp_secret <> ''"
	var args []any
	switch filter {
	case "unrefreshed":
		where += " AND session_at = 0"
	case "refreshed":
		where += " AND session_at > 0"
	case "due":
		where += " AND password <> '' AND NOT (price_at > 0 AND LOWER(TRIM(COALESCE(promo_state, ''))) = 'none') AND (CASE WHEN session_checked_at > session_at THEN session_checked_at ELSE session_at END) <= ?"
		args = append(args, cutoffUnix)
	case "priced":
		where += " AND (plan_type = '' OR LOWER(plan_type) = 'free') AND price_at > 0"
	case "unpriced":
		where += " AND (plan_type = '' OR LOWER(plan_type) = 'free') AND price_at = 0"
	}
	if strings.TrimSpace(q) != "" {
		where += " AND email LIKE ?"
		args = append(args, "%"+strings.TrimSpace(q)+"%")
	}
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	orderBy := "session_checked_at DESC, session_at DESC, id DESC"
	if filter == "priced" {
		orderBy = "price_at DESC, id DESC"
	} else if filter == "unpriced" || filter == "unrefreshed" || filter == "due" {
		orderBy = "id DESC"
	}
	sqlText := fmt.Sprintf(`
		SELECT id, email, totp_secret, phone, phone_country, mfa_state, error,
		       session_at, session_checked_at,
		       price_country, price_currency, price_plus, price_pro, price_at, promo_state, promo_label
		FROM accounts WHERE %s ORDER BY %s LIMIT ? OFFSET ?`, where, orderBy)
	pageArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := s.db.QueryContext(ctx, sqlText, pageArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]Account, 0, size)
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email, &a.TotpSecret, &a.Phone, &a.PhoneCountry, &a.MFAState, &a.Error,
			&a.SessionAt, &a.SessionCheckedAt,
			&a.PriceCountry, &a.PriceCurrency, &a.PricePlus, &a.PricePro, &a.PriceAt, &a.PromoState, &a.PromoLabel); err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// SetAccountSession 保存账号的会话快照（/api/auth/session 原文），同时更新最近检查时间。
func (s *Store) SetAccountSession(ctx context.Context, id int64, raw string, at int64) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET session_json=?, session_at=?, session_checked_at=?, updated_at=? WHERE id=?`,
		raw, at, at, now(), id)
	return affected(res, err)
}

// TouchSessionChecked 记录该账号完成了一次会话定时检查，用于按账号独立计算下次检查时间。
func (s *Store) TouchSessionChecked(ctx context.Context, id int64, at int64) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET session_checked_at=?, updated_at=? WHERE id=?`,
		at, now(), id)
	return affected(res, err)
}

// ResetUnrefreshedSessionChecks 清零所有已绑 2FA 且未刷新账号的巡检冷却时间，使其立即进入待巡检队列。
func (s *Store) ResetUnrefreshedSessionChecks(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET session_checked_at=0, updated_at=? WHERE deleted=0 AND totp_secret<>'' AND session_at=0`,
		now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DuePriceAccounts 返回已绑 2FA、未删除、套餐为 free（或未识别）、未确认无优惠（promo_state<>'none'）且距上次查价超过 cutoffUnix 的账号。
func (s *Store) DuePriceAccounts(ctx context.Context, cutoffUnix int64, limit int) ([]Account, error) {
	if limit < 1 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, totp_secret, plan_type, price_country, price_at
		 FROM accounts
		 WHERE deleted = 0
		   AND totp_secret <> ''
		   AND (plan_type = '' OR LOWER(plan_type) = 'free')
		   AND LOWER(TRIM(COALESCE(promo_state, ''))) <> 'none'
		   AND price_at <= ?
		 ORDER BY (CASE WHEN price_at = 0 THEN 0 ELSE 1 END) ASC, price_at ASC, id DESC
		 LIMIT ?`, cutoffUnix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Account, 0, limit)
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email, &a.TotpSecret, &a.PlanType, &a.PriceCountry, &a.PriceAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DueSessionCheckAccounts 返回已到检查时间（距上次检查/刷新超过设定间隔）且未删除、已绑 2FA、有密码、且未确认无优惠（promo_state<>'none'）的账号。
func (s *Store) DueSessionCheckAccounts(ctx context.Context, cutoffUnix int64, limit int) ([]Account, error) {
	if limit < 1 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, password, totp_secret, token, proxy, session_at, session_checked_at, price_country, price_at, promo_state, plan_type
		 FROM accounts
		 WHERE deleted = 0
		   AND totp_secret <> ''
		   AND password <> ''
		   AND NOT (price_at > 0 AND LOWER(TRIM(COALESCE(promo_state, ''))) = 'none')
		   AND (CASE WHEN session_checked_at > session_at THEN session_checked_at ELSE session_at END) <= ?
		 ORDER BY (CASE WHEN session_at = 0 THEN 0 ELSE 1 END) ASC,
		          (CASE WHEN session_checked_at > session_at THEN session_checked_at ELSE session_at END) ASC,
		          id DESC
		 LIMIT ?`, cutoffUnix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Account, 0, limit)
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email, &a.Password, &a.TotpSecret, &a.Token, &a.Proxy,
			&a.SessionAt, &a.SessionCheckedAt, &a.PriceCountry, &a.PriceAt, &a.PromoState, &a.PlanType); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AccountSession 读回会话快照。
func (s *Store) AccountSession(ctx context.Context, id int64) (string, int64, error) {
	var raw string
	var at int64
	err := s.db.QueryRowContext(ctx,
		`SELECT session_json, session_at FROM accounts WHERE id=?`, id).Scan(&raw, &at)
	return raw, at, err
}
