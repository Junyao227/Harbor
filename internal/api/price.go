package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/netx"
	"github.com/chixi/harbor/internal/pricing"
	"github.com/chixi/harbor/internal/store"
)

// handleAccountPrice 给一批账号查优惠价，结果写回账号页。
//
// 地区取自账号出口代理里的 region 段；随机出口就按当前设置的地区兜底。
func (s *Server) handleAccountPrice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	ids := in.IDs
	if in.All || len(ids) == 0 {
		ids = nil
		for _, kind := range []string{"mfa", "plain"} {
			part, err := s.Store.AllIDs(r.Context(), kind, "")
			if err != nil {
				s.fail(w, err)
				return
			}
			ids = append(ids, part...)
		}
	}

	cl := s.priceClient(r)
	st, _ := s.Store.GetSettings(r.Context())

	type result struct {
		ID         int64   `json:"id"`
		Email      string  `json:"email"`
		Country    string  `json:"country"`
		Currency   string  `json:"currency"`
		Plus       float64 `json:"plus"`
		Pro        float64 `json:"pro"`
		PromoState string  `json:"promo_state"`
		PromoLabel string  `json:"promo_label"`
		Error      string  `json:"error,omitempty"`
	}
	conc := st.PriceWatchConcurrency
	if conc < 1 {
		conc = 10
	}
	if conc > 100 {
		conc = 100
	}
	out := make([]result, len(ids))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, failed := 0, 0

	for idx, id := range ids {
		wg.Add(1)
		go func(i int, accID int64) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			acc, err := s.Store.GetAccount(r.Context(), accID)
			if err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			promo, perr := s.checkPriceOne(r.Context(), accID)
			row := result{
				ID: accID, Email: acc.Email,
				Country: promo.Country, Currency: promo.Currency,
				Plus: promo.PlusAmount, Pro: promo.ProAmount,
				PromoState: promo.State, PromoLabel: promo.Label,
			}
			if perr != nil {
				row.Error = perr.Error()
				mu.Lock()
				failed++
				out[i] = row
				mu.Unlock()
				return
			}
			mu.Lock()
			ok++
			out[i] = row
			mu.Unlock()
		}(idx, id)
	}
	wg.Wait()
	_ = cl

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": ok, "failed": failed, "rows": out,
	})
}

// priceClient 复用带缓存的查价器，并确保同步设置页的代理出口。
func (s *Server) priceClient(*http.Request) *pricing.Client {
	if s.Price == nil {
		s.Price = pricing.New("")
	}
	if s.Store != nil {
		if st, err := s.Store.GetSettings(context.Background()); err == nil && st.Proxy != "" {
			s.Price.SetProxy(st.Proxy)
		}
	}
	return s.Price
}

// checkPriceOne 用账号自己的登录态（accessToken）查询真实优惠资格（Plus/Team/Go 首月免费、折扣或无优惠）并落库。
// 仅对 free（或未识别套餐）的账号执行查价；非 free 套餐自动跳过。
func (s *Server) checkPriceOne(ctx context.Context, id int64) (pricing.AccountPromo, error) {
	acc, err := s.Store.GetAccount(ctx, id)
	if err != nil {
		return pricing.AccountPromo{}, err
	}
	if acc.PlanType != "" && !strings.EqualFold(acc.PlanType, "free") {
		return pricing.AccountPromo{
			State:    "skipped_paid",
			Label:    "非Free套餐跳过(" + strings.ToUpper(acc.PlanType) + ")",
			PlanType: acc.PlanType,
			Country:  acc.PriceCountry,
		}, nil
	}
	st, _ := s.Store.GetSettings(ctx)
	cc := acc.PriceCountry
	if cc == "" || cc == netx.RandCode || cc == netx.MultiRandCode {
		cc = netx.RegionOf(acc.Proxy)
	}
	if cc == "" || cc == netx.RandCode || cc == netx.MultiRandCode {
		cc = st.Region
	}
	if cc == "" || cc == netx.RandCode || cc == netx.MultiRandCode {
		cc = "US"
	}

	fpJSON := acc.FPJSON
	if _, ok := fingerprint.Parse(fpJSON); !ok {
		fp := fingerprint.NewForRegion(cc)
		fpJSON = fp.Marshal()
		_ = s.Store.SetAccountFP(ctx, id, fpJSON)
	}

	sessRaw, _, _ := s.Store.AccountSession(ctx, id)
	token, aid := pricing.ExtractTokenAndAccountID(sessRaw, acc.Token)
	cl := s.priceClient(nil)
	promo := cl.CheckAccountPromoWithFP(ctx, token, aid, cc, fpJSON)

	if promo.State == "banned" {
		_ = s.Store.MarkAccountDeleted(ctx, id, promo.Error)
		return promo, errors.New(promo.Error)
	}
	if promo.State == "error" {
		return promo, errors.New(promo.Error)
	}
	if promo.State == "no_session" {
		// 若该账号此前已确认过优惠资格，登录态临时失效时保留原优惠记录，等待会话巡检刷新后再复查
		switch acc.PromoState {
		case "eligible", "eligible_both", "team_free", "go_free", "team_1usd", "discount":
			return promo, errors.New(promo.Label)
		}
	}

	_ = s.Store.SetAccountPrice(ctx, id, store.PriceInfo{
		Country:    promo.Country,
		Currency:   promo.Currency,
		Plus:       promo.PlusAmount,
		Pro:        promo.ProAmount,
		At:         time.Now().Unix(),
		PromoState: promo.State,
		PromoLabel: promo.Label,
		PlanType:   promo.PlanType,
	})
	if promo.State == "no_session" {
		return promo, errors.New(promo.Label)
	}
	return promo, nil
}

// amount 取某档月价，缺月价就退回年价。
func amount(p pricing.Price, plan string) float64 {
	a, ok := p.Plans[plan]
	if !ok {
		return 0
	}
	if a.Month > 0 {
		return a.Month
	}
	return a.Year
}

var _ = context.Background
