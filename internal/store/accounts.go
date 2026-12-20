package store

import (
	"context"
	"fmt"
	"strings"
)

// ListAccounts 按页签分页。
func (s *Store) ListAccounts(ctx context.Context, kind string, page, size int, q string) ([]Account, int, error) {
	return s.ListAccountsFiltered(ctx, kind, "", page, size, q)
}

// ListAccountsFiltered 按页签与可选优惠子分类分页。
func (s *Store) ListAccountsFiltered(ctx context.Context, kind, promo string, page, size int, q string) ([]Account, int, error) {
	return s.ListAccountsSorted(ctx, kind, promo, "", "", page, size, q)
}

func accountOrderBy(sortBy, sortDir string) string {
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(sortDir), "asc") {
		dir = "ASC"
	}
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "plan":
		return fmt.Sprintf(`(CASE LOWER(plan_type)
			WHEN 'pro' THEN 5
			WHEN 'team' THEN 4
			WHEN 'business' THEN 4
			WHEN 'plus' THEN 3
			WHEN 'free' THEN 2
			ELSE 1 END) %s, plan_type %s, id DESC`, dir, dir)
	case "region":
		return fmt.Sprintf(`(CASE WHEN price_country = '' THEN 1 ELSE 0 END) ASC, price_country %s, id DESC`, dir)
	case "promo":
		return fmt.Sprintf(`(CASE promo_state
			WHEN 'eligible_both' THEN 7
			WHEN 'eligible' THEN 6
			WHEN 'team_free' THEN 5
			WHEN 'go_free' THEN 4
			WHEN 'team_1usd' THEN 3
			WHEN 'discount' THEN 2
			WHEN 'none' THEN 1
			ELSE 0 END) %s, price_plus %s, id DESC`, dir, dir)
	case "state":
		return fmt.Sprintf(`deleted %s, mfa_state %s, id DESC`, dir, dir)
	case "created", "created_at":
		return fmt.Sprintf(`created_at %s, id %s`, dir, dir)
	default:
		return "id DESC"
	}
}

// ListAccountsSorted 按页签、优惠子分类与排序字段分页。
func (s *Store) ListAccountsSorted(ctx context.Context, kind, promo, sortBy, sortDir string, page, size int, q string) ([]Account, int, error) {
	where, args := kindFilter(kind)
	if kind == "promo" && strings.TrimSpace(promo) != "" {
		where += " AND promo_state = ?"
		args = append(args, strings.TrimSpace(promo))
	}
	if strings.TrimSpace(q) != "" {
		where += " AND email LIKE ?"
		args = append(args, "%"+strings.TrimSpace(q)+"%")
	}
	if page < 1 {
		page = 1
	}
	switch {
	case size < 1:
		size = 20
	case size > 100:
		size = 100
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM accounts WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	orderBy := accountOrderBy(sortBy, sortDir)
	sqlText := fmt.Sprintf(
		`SELECT id,email,password,totp_secret,name,birthdate,proxy,ip,
			has_password,mfa_state,attempts,error,
			price_country,price_currency,price_plus,price_pro,price_at,promo_state,promo_label,plan_type,session_at,
			phone,phone_country,phone_state,deleted,created_at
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
		var hp, del int
		if err := rows.Scan(&a.ID, &a.Email, &a.Password, &a.TotpSecret, &a.Name,
			&a.Birthdate, &a.Proxy, &a.IP, &hp, &a.MFAState, &a.Attempts,
			&a.Error, &a.PriceCountry, &a.PriceCurrency, &a.PricePlus, &a.PricePro,
			&a.PriceAt, &a.PromoState, &a.PromoLabel, &a.PlanType, &a.SessionAt, &a.Phone, &a.PhoneCountry, &a.PhoneState, &del, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		a.HasPassword = hp == 1
		a.Deleted = del == 1
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// kindFilter 给出页签条件。
func kindFilter(kind string) (string, []any) {
	switch kind {
	case "normal":
		return "deleted = 0 AND totp_secret <> '' AND phone <> ''", nil
	case "no_mfa":
		return "deleted = 0 AND totp_secret = '' AND phone <> ''", nil
	case "no_phone":
		return "deleted = 0 AND totp_secret <> '' AND phone = ''", nil
	case "no_both":
		return "deleted = 0 AND totp_secret = '' AND phone = ''", nil
	case "promo":
		return "deleted = 0 AND LOWER(TRIM(COALESCE(plan_type,''))) IN ('','free') AND promo_state IN ('eligible_both','eligible','team_free','go_free','team_1usd','discount')", nil
	case "deleted":
		return "deleted = 1", nil
	case "mfa":
		return "deleted = 0 AND totp_secret <> ''", nil
	default:
		return "deleted = 0 AND totp_secret = ''", nil
	}
}

// CountPromoByState 返回各优惠子分类的账号数量。
func (s *Store) CountPromoByState(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT promo_state, COUNT(*)
		FROM accounts
		WHERE deleted = 0 AND LOWER(TRIM(COALESCE(plan_type,''))) IN ('','free') AND promo_state IN ('eligible_both','eligible','team_free','go_free','team_1usd','discount')
		GROUP BY promo_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{
		"eligible_both": 0,
		"eligible":      0,
		"team_free":     0,
		"go_free":       0,
		"team_1usd":     0,
		"discount":      0,
	}
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err == nil {
			out[st] = cnt
		}
	}
	return out, rows.Err()
}

// ExportLines 按 id 列表或整页签导出，返回 txt 行（自动保留密码、2FA 密钥与手机号）。
func (s *Store) ExportLines(ctx context.Context, kind string, ids []int64) ([]string, error) {
	where, args := kindFilter(kind)
	if len(ids) > 0 {
		ph := make([]string, len(ids))
		for i, id := range ids {
			ph[i] = "?"
			args = append(args, id)
		}
		where += " AND id IN (" + strings.Join(ph, ",") + ")"
	}
	rs, err := s.db.QueryContext(ctx,
		`SELECT email,password,totp_secret,phone FROM accounts WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()

	lines := make([]string, 0, len(ids)+8)
	for rs.Next() {
		var email, pw, secret, phone string
		if err := rs.Scan(&email, &pw, &secret, &phone); err != nil {
			return nil, err
		}
		parts := []string{email, pw}
		if secret != "" {
			parts = append(parts, secret)
		}
		if phone != "" && phone != "verified" {
			parts = append(parts, phone)
		}
		lines = append(lines, strings.Join(parts, "----"))
	}
	return lines, rs.Err()
}

// AllIDs 返回某页签全部 id，供全选使用。
func (s *Store) AllIDs(ctx context.Context, kind, q string) ([]int64, error) {
	return s.AllIDsFiltered(ctx, kind, "", q)
}

// AllIDsFiltered 返回某页签（及可选优惠子分类）全部 id。
func (s *Store) AllIDsFiltered(ctx context.Context, kind, promo, q string) ([]int64, error) {
	where, args := kindFilter(kind)
	if kind == "promo" && strings.TrimSpace(promo) != "" {
		where += " AND promo_state = ?"
		args = append(args, strings.TrimSpace(promo))
	}
	if strings.TrimSpace(q) != "" {
		where += " AND email LIKE ?"
		args = append(args, "%"+strings.TrimSpace(q)+"%")
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM accounts WHERE `+where+` ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AllAccountEmails 返回库中全部账号邮箱（小写集合），用于自定义邮箱去重与在库过滤。
func (s *Store) AllAccountEmails(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT LOWER(email) FROM accounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var em string
		if err := rows.Scan(&em); err != nil {
			return nil, err
		}
		if em != "" {
			out[em] = struct{}{}
		}
	}
	return out, rows.Err()
}
