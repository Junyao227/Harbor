package store

import "context"

const (
	ProviderFailCooldownThreshold = 5
	ProviderCooldownSeconds       = 24 * 3600
)

// PhoneProviderStat 表示单个国家下某个卡商（provider_id）的接码统计与冷却状态。
type PhoneProviderStat struct {
	CountryID        string  `json:"country_id"`
	ProviderID       string  `json:"provider_id"`
	Price            float64 `json:"price"`
	Stock            int     `json:"stock"`
	OK               int     `json:"ok"`
	Fail             int     `json:"fail"`
	Total            int     `json:"total"`
	Rate             float64 `json:"rate"`
	Used             bool    `json:"used"`
	ConsecutiveFails int     `json:"consecutive_fails"`
	CooldownUntil    int64   `json:"cooldown_until"`
	InCooldown       bool    `json:"in_cooldown"`
	UpdatedAt        int64   `json:"updated_at"`
}

// PhoneCountryStat 表示单个国家手机号的接码成功/失败统计（含其下全部卡商明细）。
type PhoneCountryStat struct {
	CountryID   string              `json:"country_id"`
	CountryName string              `json:"country_name"`
	OK          int                 `json:"ok"`
	Fail        int                 `json:"fail"`
	Total       int                 `json:"total"`
	Rate        float64             `json:"rate"`
	UpdatedAt   int64               `json:"updated_at"`
	Providers   []PhoneProviderStat `json:"providers"`
}

// RecordPhoneCountry 累加某个国家（及对应卡商）手机号的一次尝试结果（成功或失败）。
// 返回 enteredCooldown=true 表示该卡商本次刚好触发连续失败 >=5 次进入 24 小时冷却。
func (s *Store) RecordPhoneCountry(ctx context.Context, countryID, countryName, providerID string, ok bool) (enteredCooldown bool, err error) {
	if countryID == "" {
		return false, nil
	}
	okInc, failInc := 0, 1
	if ok {
		okInc, failInc = 1, 0
	}
	ts := now()
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO phone_country_stats(country_id, country_name, ok_count, fail_count, updated_at)
		 VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(country_id) DO UPDATE SET
			country_name = CASE WHEN excluded.country_name <> '' THEN excluded.country_name ELSE phone_country_stats.country_name END,
			ok_count = phone_country_stats.ok_count + excluded.ok_count,
			fail_count = phone_country_stats.fail_count + excluded.fail_count,
			updated_at = excluded.updated_at`,
		countryID, countryName, okInc, failInc, ts); err != nil {
		return false, err
	}
	if providerID != "" {
		if ok {
			_, err = s.db.ExecContext(ctx,
				`INSERT INTO phone_provider_stats(country_id, provider_id, ok_count, fail_count, consecutive_fails, cooldown_until, updated_at)
				 VALUES(?, ?, 1, 0, 0, 0, ?)
				 ON CONFLICT(country_id, provider_id) DO UPDATE SET
					ok_count = phone_provider_stats.ok_count + 1,
					consecutive_fails = 0,
					cooldown_until = 0,
					updated_at = excluded.updated_at`,
				countryID, providerID, ts)
			return false, err
		}
		var prevConsec int
		var prevCool int64
		_ = s.db.QueryRowContext(ctx,
			`SELECT consecutive_fails, cooldown_until FROM phone_provider_stats WHERE country_id=? AND provider_id=?`,
			countryID, providerID).Scan(&prevConsec, &prevCool)
		newConsec := prevConsec + 1
		newCool := prevCool
		if newConsec >= ProviderFailCooldownThreshold && prevCool <= ts {
			newCool = ts + ProviderCooldownSeconds
			enteredCooldown = true
		}
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO phone_provider_stats(country_id, provider_id, ok_count, fail_count, consecutive_fails, cooldown_until, updated_at)
			 VALUES(?, ?, 0, 1, ?, ?, ?)
			 ON CONFLICT(country_id, provider_id) DO UPDATE SET
				fail_count = phone_provider_stats.fail_count + 1,
				consecutive_fails = excluded.consecutive_fails,
				cooldown_until = excluded.cooldown_until,
				updated_at = excluded.updated_at`,
			countryID, providerID, newConsec, newCool, ts)
		return enteredCooldown, err
	}
	return false, nil
}

// ActiveCooldownProviders 返回当前处于 24 小时冷却期内的 (country_id -> map[provider_id]struct{})。
func (s *Store) ActiveCooldownProviders(ctx context.Context) (map[string]map[string]struct{}, error) {
	ts := now()
	rows, err := s.db.QueryContext(ctx,
		`SELECT country_id, provider_id FROM phone_provider_stats WHERE cooldown_until > ?`, ts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]map[string]struct{})
	for rows.Next() {
		var cid, pid string
		if err := rows.Scan(&cid, &pid); err != nil {
			return nil, err
		}
		if out[cid] == nil {
			out[cid] = make(map[string]struct{})
		}
		out[cid][pid] = struct{}{}
	}
	return out, rows.Err()
}

// ClearProviderCooldown 手动解除某个卡商的冷却状态。
func (s *Store) ClearProviderCooldown(ctx context.Context, countryID, providerID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE phone_provider_stats SET consecutive_fails=0, cooldown_until=0, updated_at=? WHERE country_id=? AND provider_id=?`,
		now(), countryID, providerID)
	return err
}

// ListPhoneCountryStats 返回所有用过的国家的接码统计（含已记录卡商统计与冷却状态）。
func (s *Store) ListPhoneCountryStats(ctx context.Context) ([]PhoneCountryStat, error) {
	ts := now()
	rows, err := s.db.QueryContext(ctx,
		`SELECT country_id, country_name, ok_count, fail_count, updated_at
		 FROM phone_country_stats ORDER BY ok_count DESC, fail_count ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PhoneCountryStat, 0, 32)
	byID := make(map[string]int, 32)
	for rows.Next() {
		var st PhoneCountryStat
		if err := rows.Scan(&st.CountryID, &st.CountryName, &st.OK, &st.Fail, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.Total = st.OK + st.Fail
		if st.Total > 0 {
			st.Rate = float64(st.OK) * 100 / float64(st.Total)
		}
		byID[st.CountryID] = len(out)
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	prows, err := s.db.QueryContext(ctx,
		`SELECT country_id, provider_id, ok_count, fail_count, consecutive_fails, cooldown_until, updated_at
		 FROM phone_provider_stats ORDER BY ok_count DESC, fail_count ASC`)
	if err == nil {
		defer prows.Close()
		for prows.Next() {
			var p PhoneProviderStat
			if err := prows.Scan(&p.CountryID, &p.ProviderID, &p.OK, &p.Fail, &p.ConsecutiveFails, &p.CooldownUntil, &p.UpdatedAt); err != nil {
				continue
			}
			p.Total = p.OK + p.Fail
			if p.Total > 0 {
				p.Rate = float64(p.OK) * 100 / float64(p.Total)
				p.Used = true
			}
			p.InCooldown = p.CooldownUntil > ts
			if idx, ok := byID[p.CountryID]; ok {
				out[idx].Providers = append(out[idx].Providers, p)
			}
		}
	}
	return out, nil
}

// ResetPhoneCountryStats 清空国家与卡商接码统计。
func (s *Store) ResetPhoneCountryStats(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM phone_provider_stats`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM phone_country_stats`)
	return err
}

// PendingPhoneIDs 返回已绑 2FA 但未接码的账号 ID 列表（排除已删除账号）。
func (s *Store) PendingPhoneIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM accounts WHERE deleted=0 AND totp_secret <> '' AND phone = '' ORDER BY id DESC`)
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
