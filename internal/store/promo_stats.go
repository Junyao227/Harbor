package store

import (
	"context"
	"sort"
	"strings"

	"github.com/chixi/harbor/internal/netx"
)

// PromoCountryStat 按注册/归属国家统计 Free 账号的优惠资格分布与转化率。
type PromoCountryStat struct {
	Country       string  `json:"country"`
	CountryName   string  `json:"country_name"`
	Total         int     `json:"total"`
	FreeCount     int     `json:"free_count"`
	PaidCount     int     `json:"paid_count"`
	Checked       int     `json:"checked"`
	NoSession     int     `json:"no_session"`
	Unchecked     int     `json:"unchecked"`
	Eligible      int     `json:"eligible"`
	EligibleBoth  int     `json:"eligible_both"`
	TeamFree      int     `json:"team_free"`
	GoFree        int     `json:"go_free"`
	Team1USD      int     `json:"team_1usd"`
	Discount      int     `json:"discount"`
	NoneCount     int     `json:"none_count"`
	ZeroTrial     int     `json:"zero_trial"`
	PromoCount    int     `json:"promo_count"`
	ZeroTrialRate float64 `json:"zero_trial_rate"`
	PromoRate     float64 `json:"promo_rate"`
	PlusFreeRate  float64 `json:"plus_free_rate"`
}

// PromoCountryStats 汇总所有未删除账号在各国家下的 Free 与优惠资格统计。
func (s *Store) PromoCountryStats(ctx context.Context) ([]PromoCountryStat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT price_country, proxy, plan_type, promo_state
		FROM accounts
		WHERE deleted = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byCC := make(map[string]*PromoCountryStat)
	for rows.Next() {
		var priceCC, proxy, planType, promoState string
		if err := rows.Scan(&priceCC, &proxy, &planType, &promoState); err != nil {
			continue
		}
		cc := strings.ToUpper(strings.TrimSpace(priceCC))
		if len(cc) != 2 || cc == netx.RandCode || cc == netx.MultiRandCode {
			cc = netx.RegionOf(proxy)
		}
		if len(cc) != 2 {
			cc = "UNKNOWN"
		}
		st, ok := byCC[cc]
		if !ok {
			name := cc
			if cc == "UNKNOWN" {
				name = "未知地区"
			} else if r, found := netx.FindRegion(cc); found && r.ZH != "" {
				name = r.ZH
			}
			st = &PromoCountryStat{Country: cc, CountryName: name}
			byCC[cc] = st
		}
		st.Total++

		plan := strings.ToLower(strings.TrimSpace(planType))
		isFree := plan == "" || plan == "free"
		if !isFree {
			st.PaidCount++
			continue
		}
		st.FreeCount++

		switch strings.TrimSpace(promoState) {
		case "eligible":
			st.Eligible++
			st.Checked++
		case "eligible_both":
			st.EligibleBoth++
			st.Checked++
		case "team_free":
			st.TeamFree++
			st.Checked++
		case "go_free":
			st.GoFree++
			st.Checked++
		case "team_1usd":
			st.Team1USD++
			st.Checked++
		case "discount":
			st.Discount++
			st.Checked++
		case "none":
			st.NoneCount++
			st.Checked++
		case "no_session":
			st.NoSession++
		default:
			st.Unchecked++
		}
	}

	out := make([]PromoCountryStat, 0, len(byCC))
	for _, st := range byCC {
		st.ZeroTrial = st.Eligible + st.EligibleBoth + st.TeamFree + st.GoFree
		st.PromoCount = st.ZeroTrial + st.Team1USD + st.Discount
		if st.Checked > 0 {
			st.ZeroTrialRate = float64(st.ZeroTrial) * 100 / float64(st.Checked)
			st.PromoRate = float64(st.PromoCount) * 100 / float64(st.Checked)
			st.PlusFreeRate = float64(st.Eligible+st.EligibleBoth) * 100 / float64(st.Checked)
		}
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Checked != out[j].Checked {
			return out[i].Checked > out[j].Checked
		}
		return out[i].Total > out[j].Total
	})
	return out, nil
}
