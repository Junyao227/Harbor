package store

import "context"

// PriceInfo 是一条账号的真实优惠资格与查价结果。
type PriceInfo struct {
	Country    string
	Currency   string
	Plus       float64
	Pro        float64
	At         int64
	PromoState string
	PromoLabel string
	PlanType   string
}

// SetAccountPrice 保存查价与优惠资格结果，账号页据此标注地区、套餐与优惠状态。
func (s *Store) SetAccountPrice(ctx context.Context, id int64, p PriceInfo) error {
	if p.PlanType != "" {
		res, err := s.db.ExecContext(ctx,
			`UPDATE accounts SET price_country=?, price_currency=?, price_plus=?,
				price_pro=?, price_at=?, promo_state=?, promo_label=?, plan_type=?, updated_at=? WHERE id=?`,
			p.Country, p.Currency, p.Plus, p.Pro, p.At, p.PromoState, p.PromoLabel, p.PlanType, now(), id)
		return affected(res, err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET price_country=?, price_currency=?, price_plus=?,
			price_pro=?, price_at=?, promo_state=?, promo_label=?, updated_at=? WHERE id=?`,
		p.Country, p.Currency, p.Plus, p.Pro, p.At, p.PromoState, p.PromoLabel, now(), id)
	return affected(res, err)
}

// SetAccountPlan 更新账号当前套餐类型（free / plus / team / pro）。
func (s *Store) SetAccountPlan(ctx context.Context, id int64, plan string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET plan_type=?, updated_at=? WHERE id=?`,
		plan, now(), id)
	return affected(res, err)
}

// AccountPrice 读回某账号的查价结果。
func (s *Store) AccountPrice(ctx context.Context, id int64) (PriceInfo, error) {
	var p PriceInfo
	err := s.db.QueryRowContext(ctx,
		`SELECT price_country, price_currency, price_plus, price_pro, price_at, promo_state, promo_label
		 FROM accounts WHERE id=?`, id).
		Scan(&p.Country, &p.Currency, &p.Plus, &p.Pro, &p.At, &p.PromoState, &p.PromoLabel)
	return p, err
}

// SetAccountCountry 只更新地区标注，价格保持原值。
func (s *Store) SetAccountCountry(ctx context.Context, id int64, country string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET price_country=?, updated_at=? WHERE id=?`,
		country, now(), id)
	return affected(res, err)
}

// SetAccountToken 刷新登录态。
func (s *Store) SetAccountToken(ctx context.Context, id int64, token string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET token=?, updated_at=? WHERE id=?`, token, now(), id)
	return affected(res, err)
}
