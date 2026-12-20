package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Settings 是落库的运行配置。
type Settings struct {
	APIKey                  string
	Proxy                   string
	Domain                  string
	Region                  string
	DefaultJobs             int
	DefaultWait             int
	AddPassword             bool
	AddMFA                  bool
	AddPhone                bool
	PhoneService            string
	PhoneMinPrice           float64
	PhoneMaxPrice           float64
	PhoneCountry            string
	AutoSessionCheck        bool
	SessionCheckHours       float64
	SessionWatchConcurrency int
	PriceWatchConcurrency   int
}

// DefaultSettings 返回首启默认。
func DefaultSettings() Settings {
	return Settings{
		Domain:                  "icloud.com",
		Region:                  "RAND",
		DefaultJobs:             1,
		DefaultWait:             5,
		AddPassword:             true,
		AddMFA:                  true,
		AddPhone:                false,
		PhoneService:            "dr",
		PhoneMinPrice:           0.03,
		PhoneMaxPrice:           0.09,
		PhoneCountry:            "",
		AutoSessionCheck:        true,
		SessionCheckHours:       24,
		SessionWatchConcurrency: 5,
		PriceWatchConcurrency:   10,
	}
}

func clampWatchConc(v, def int) int {
	if v < 1 {
		return def
	}
	if v > 1000 {
		return 1000
	}
	return v
}

// GetSettings 读配置；无行时返回默认值。
func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	var st Settings
	var pw, mfa, phone, autoCheck int
	err := s.db.QueryRowContext(ctx,
		`SELECT api_key, proxy, domain, region, default_jobs, default_wait,
			add_password, add_mfa, add_phone, phone_service, phone_min_price, phone_max_price, phone_country,
			auto_session_check, session_check_hours, session_watch_concurrency, price_watch_concurrency
		 FROM settings WHERE id=1`).
		Scan(&st.APIKey, &st.Proxy, &st.Domain, &st.Region, &st.DefaultJobs, &st.DefaultWait,
			&pw, &mfa, &phone, &st.PhoneService, &st.PhoneMinPrice, &st.PhoneMaxPrice, &st.PhoneCountry,
			&autoCheck, &st.SessionCheckHours, &st.SessionWatchConcurrency, &st.PriceWatchConcurrency)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	st.AddPassword = pw == 1
	st.AddMFA = mfa == 1
	st.AddPhone = phone == 1
	st.AutoSessionCheck = autoCheck == 1
	if st.PhoneService == "" {
		st.PhoneService = "dr"
	}
	if st.PhoneMaxPrice <= 0 {
		st.PhoneMinPrice = 0.03
		st.PhoneMaxPrice = 0.09
	}
	if st.SessionCheckHours <= 0 {
		st.SessionCheckHours = 6
	}
	st.SessionWatchConcurrency = clampWatchConc(st.SessionWatchConcurrency, 5)
	st.PriceWatchConcurrency = clampWatchConc(st.PriceWatchConcurrency, 10)
	return st, nil
}

// PutSettings 整行覆盖。
func (s *Store) PutSettings(ctx context.Context, st Settings) error {
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	if st.PhoneService == "" {
		st.PhoneService = "dr"
	}
	if st.PhoneMaxPrice <= 0 {
		st.PhoneMinPrice = 0.03
		st.PhoneMaxPrice = 0.09
	}
	if st.SessionCheckHours <= 0 {
		st.SessionCheckHours = 6
	}
	st.SessionWatchConcurrency = clampWatchConc(st.SessionWatchConcurrency, 5)
	st.PriceWatchConcurrency = clampWatchConc(st.PriceWatchConcurrency, 10)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(id, api_key, proxy, domain, region, default_jobs, default_wait,
			add_password, add_mfa, add_phone, phone_service, phone_min_price, phone_max_price, phone_country,
			auto_session_check, session_check_hours, session_watch_concurrency, price_watch_concurrency, updated_at)
		 VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
			api_key=excluded.api_key, proxy=excluded.proxy, domain=excluded.domain, region=excluded.region,
			default_jobs=excluded.default_jobs, default_wait=excluded.default_wait,
			add_password=excluded.add_password, add_mfa=excluded.add_mfa,
			add_phone=excluded.add_phone, phone_service=excluded.phone_service,
			phone_min_price=excluded.phone_min_price, phone_max_price=excluded.phone_max_price,
			phone_country=excluded.phone_country,
			auto_session_check=excluded.auto_session_check,
			session_check_hours=excluded.session_check_hours,
			session_watch_concurrency=excluded.session_watch_concurrency,
			price_watch_concurrency=excluded.price_watch_concurrency,
			updated_at=excluded.updated_at`,
		st.APIKey, st.Proxy, st.Domain, st.Region, st.DefaultJobs, st.DefaultWait,
		b(st.AddPassword), b(st.AddMFA), b(st.AddPhone), st.PhoneService,
		st.PhoneMinPrice, st.PhoneMaxPrice, st.PhoneCountry,
		b(st.AutoSessionCheck), st.SessionCheckHours, st.SessionWatchConcurrency, st.PriceWatchConcurrency, now())
	return err
}

// Account 是账号行。
type Account struct {
	ID          int64
	Email       string
	Password    string
	TotpSecret  string
	Name        string
	Birthdate   string
	Token       string
	Proxy       string
	IP          string
	HasPassword bool
	MFAState    string
	Attempts    int
	Error       string

	// 查价结果，账号页据此标注地区与价格
	PriceCountry     string
	PriceCurrency    string
	PricePlus        float64
	PricePro         float64
	PriceAt          int64
	PromoState       string
	PromoLabel       string
	PlanType         string
	SessionAt        int64
	SessionCheckedAt int64
	FPJSON           string

	// add-phone 绑定手机号结果
	Phone        string
	PhoneCountry string
	PhoneState   string
	Deleted      bool

	CreatedAt int64
	UpdatedAt int64
}

// InsertAccount 写入新账号，返回 id。
func (s *Store) InsertAccount(ctx context.Context, a Account) (int64, error) {
	ts := now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO accounts(email, password, totp_secret, name, birthdate, token,
			proxy, ip, has_password, mfa_state, fp_json, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.Email, a.Password, a.TotpSecret, a.Name, a.Birthdate, a.Token,
		a.Proxy, a.IP, b2i(a.HasPassword), a.MFAState, a.FPJSON, ts, ts)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetAccountFP 持久化账号的固定设备指纹 JSON（终身 1 号 1 指纹）。
func (s *Store) SetAccountFP(ctx context.Context, id int64, fpJSON string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET fp_json=?, updated_at=? WHERE id=?`, fpJSON, now(), id)
	return affected(res, err)
}

// UpdateToken 只改登录态。
func (s *Store) UpdateToken(ctx context.Context, id int64, token string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET token=?, updated_at=? WHERE id=?`, token, now(), id)
	return affected(res, err)
}

// SetMFAState 改异步状态与原因。
func (s *Store) SetMFAState(ctx context.Context, id int64, state, note string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET mfa_state=?, error=?, updated_at=? WHERE id=?`,
		state, note, now(), id)
	return affected(res, err)
}

// SetPhone 写入手机号绑定结果。
func (s *Store) SetPhone(ctx context.Context, id int64, phone, country, state string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET phone=?, phone_country=?, phone_state=?, updated_at=? WHERE id=?`,
		phone, country, state, now(), id)
	return affected(res, err)
}

// MarkAccountDeleted 将账号标记为已删除/停用，移入「已删除」页签并退出正常队列。
func (s *Store) MarkAccountDeleted(ctx context.Context, id int64, reason string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET deleted=1, mfa_state='deleted', phone_state='deleted', error=?, updated_at=? WHERE id=?`,
		reason, now(), id)
	return affected(res, err)
}

// IsAccountDeletedErr 判断上游报错是否为账号已被删除/停用。
func IsAccountDeletedErr(err error) bool {
	if err == nil {
		return false
	}
	return IsAccountDeletedMsg(err.Error())
}

// IsAccountDeletedMsg 判断错误文本是否表明账号已被删除或停用。
func IsAccountDeletedMsg(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "has been deleted or deact") ||
		strings.Contains(low, "been deleted or deactivated") ||
		strings.Contains(low, "do not have an account because it has been deleted") ||
		strings.Contains(low, "account_deleted")
}

// BumpAttempts 重试计数加一并返回新值。
func (s *Store) BumpAttempts(ctx context.Context, id int64) (int, error) {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET attempts=attempts+1, updated_at=? WHERE id=?`, now(), id); err != nil {
		return 0, err
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT attempts FROM accounts WHERE id=?`, id).Scan(&n)
	return n, err
}

// GetAccount 按 id 取一条。
func (s *Store) GetAccount(ctx context.Context, id int64) (Account, error) {
	var a Account
	var hp, del int
	err := s.db.QueryRowContext(ctx,
		`SELECT id,email,password,totp_secret,name,birthdate,token,proxy,ip,
			has_password,mfa_state,attempts,error,
			price_country,price_currency,price_plus,price_pro,price_at,promo_state,promo_label,plan_type,
			session_at,session_checked_at,fp_json,phone,phone_country,phone_state,deleted,created_at,updated_at
		 FROM accounts WHERE id=?`, id).
		Scan(&a.ID, &a.Email, &a.Password, &a.TotpSecret, &a.Name, &a.Birthdate,
			&a.Token, &a.Proxy, &a.IP, &hp, &a.MFAState, &a.Attempts, &a.Error,
			&a.PriceCountry, &a.PriceCurrency, &a.PricePlus, &a.PricePro, &a.PriceAt, &a.PromoState, &a.PromoLabel, &a.PlanType,
			&a.SessionAt, &a.SessionCheckedAt, &a.FPJSON,
			&a.Phone, &a.PhoneCountry, &a.PhoneState, &del,
			&a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.HasPassword = hp == 1
	a.Deleted = del == 1
	return a, err
}

func b2i(v bool) int {
	if v {
		return 1
	}
	return 0
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
