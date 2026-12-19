package pricing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"

	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/netx"
)

const (
	CouponPlusFree = "plus-1-month-free"
	CouponTeamFree = "team-1-month-free"
)

// AccountPromo 表示单个账号的真实优惠资格查询结果。
type AccountPromo struct {
	State      string  // eligible_both / eligible / team_free / go_free / team_1usd / discount / none / no_session / banned / error
	Label      string  // 展示文案，例如「Plus 首月免费」「Plus+Team 免费」「Team 首月免费」「无优惠」
	PlanType   string  // 当前套餐：free / plus / team / pro
	Country    string  // 国家代码
	Currency   string  // 货币代码
	PlusAmount float64 // 折后/标价 Plus 金额（免费为 0）
	ProAmount  float64 // Pro 标价
	CampaignID string  // 命中的活动 ID
	Error      string  // 失败原因（仅异常时）
}

type promoCampaign struct {
	ID      string
	Pct     float64
	HasPct  bool
	Amt     float64
	HasAmt  bool
	Periods int
}

// ExtractTokenAndAccountID 从 session_json 或裸 JWT token 中提取 accessToken 与 chatgpt_account_id。
func ExtractTokenAndAccountID(sessionJSON, rawToken string) (token, accountID string) {
	if strings.TrimSpace(sessionJSON) != "" {
		var sess struct {
			AccessToken string `json:"accessToken"`
			Account     struct {
				ID string `json:"id"`
			} `json:"account"`
		}
		if json.Unmarshal([]byte(sessionJSON), &sess) == nil {
			token = strings.TrimSpace(sess.AccessToken)
			accountID = strings.TrimSpace(sess.Account.ID)
		}
	}
	if token == "" {
		token = strings.TrimSpace(rawToken)
	}
	if accountID == "" && token != "" {
		accountID = jwtAccountID(token)
	}
	return token, accountID
}

func jwtAccountID(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return ""
	}
	payload := parts[1]
	if m := len(payload) % 4; m != 0 {
		payload += strings.Repeat("=", 4-m)
	}
	raw, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			return ""
		}
	}
	var claims map[string]any
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	if auth, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
		if id, ok := auth["chatgpt_account_id"].(string); ok {
			return strings.TrimSpace(id)
		}
	}
	return ""
}

// CheckAccountPromo 用账号自己的 accessToken 查询真实优惠资格（兼容无 fpJSON 调用）。
func (c *Client) CheckAccountPromo(ctx context.Context, token, accountID, region string) AccountPromo {
	return c.CheckAccountPromoWithFP(ctx, token, accountID, region, "")
}

// CheckAccountPromoWithFP 复用账号绑定的固定 macOS 设备指纹查询真实优惠资格，避免设备 ID 与 TLS 漂移。
func (c *Client) CheckAccountPromoWithFP(ctx context.Context, token, accountID, region, fpJSON string) AccountPromo {
	cc := strings.ToUpper(strings.TrimSpace(region))
	if len(cc) != 2 || cc == netx.RandCode || cc == netx.MultiRandCode {
		cc = "US"
	}
	if token == "" || accountID == "" {
		return AccountPromo{
			State:   "no_session",
			Label:   "未登录/无Token",
			Country: cc,
			Error:   "未登录/无Token",
		}
	}

	fp, ok := fingerprint.Parse(fpJSON)
	if !ok {
		fp = fingerprint.NewForRegion(cc)
	}

	c.mu.Lock()
	baseProxy := c.proxy
	c.mu.Unlock()

	camps, planType, reuseCl, errState, errReason := c.fetchCampaigns(ctx, token, accountID, cc, baseProxy, fp)
	if errState != "" {
		return AccountPromo{
			State:    errState,
			Label:    errReason,
			PlanType: planType,
			Country:  cc,
			Error:    errReason,
		}
	}

	plusC, hasPlus := camps["plus"]
	plusFree := hasPlus && (plusC.ID == CouponPlusFree || (plusC.HasPct && plusC.Pct >= 100) || strings.Contains(strings.ToLower(plusC.ID), "free"))
	plusCouponOK := true
	if !plusFree {
		st, ok := c.checkCoupon(ctx, reuseCl, fp, token, accountID, cc, baseProxy, CouponPlusFree)
		plusCouponOK = ok
		if ok && st == "eligible" {
			plusFree = true
			if !hasPlus {
				plusC = promoCampaign{ID: CouponPlusFree, Pct: 100, HasPct: true, Periods: 1}
				hasPlus = true
			}
		}
	}

	teamC, hasTeam := camps["team"]
	if !hasTeam {
		teamC, hasTeam = camps["business"]
	}
	teamFree := hasTeam && (teamC.ID == CouponTeamFree || (teamC.HasPct && teamC.Pct >= 100) || strings.Contains(strings.ToLower(teamC.ID), "free"))
	if !teamFree {
		if st, ok := c.checkCoupon(ctx, reuseCl, fp, token, accountID, cc, baseProxy, CouponTeamFree); ok && st == "eligible" {
			teamFree = true
			if !hasTeam {
				teamC = promoCampaign{ID: CouponTeamFree, Pct: 100, HasPct: true, Periods: 1}
				hasTeam = true
			}
		}
	}

	goC, hasGo := camps["go"]
	goFree := hasGo && ((goC.HasPct && goC.Pct >= 100) || strings.Contains(strings.ToLower(goC.ID), "free"))

	// 取国家标价（走按国家 30 分钟缓存 + singleflight，几乎零耗时）
	retailCur := ""
	retailPlus := 0.0
	retailPro := 0.0
	if p, err := c.Get(ctx, cc); err == nil {
		retailCur = p.Currency
		if a, ok := p.Plans["plus"]; ok {
			if a.Month > 0 {
				retailPlus = a.Month
			} else {
				retailPlus = a.Year
			}
		}
		if a, ok := p.Plans["pro"]; ok {
			if a.Month > 0 {
				retailPro = a.Month
			} else {
				retailPro = a.Year
			}
		}
	}

	if plusFree && teamFree {
		return AccountPromo{
			State:      "eligible_both",
			Label:      "Plus+Team 免费",
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: 0,
			ProAmount:  retailPro,
			CampaignID: plusC.ID + "+" + teamC.ID,
		}
	}
	if plusFree {
		return AccountPromo{
			State:      "eligible",
			Label:      "Plus 首月免费",
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: 0,
			ProAmount:  retailPro,
			CampaignID: plusC.ID,
		}
	}
	if teamFree {
		return AccountPromo{
			State:      "team_free",
			Label:      "Team 首月免费",
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: retailPlus,
			ProAmount:  retailPro,
			CampaignID: teamC.ID,
		}
	}
	if goFree {
		return AccountPromo{
			State:      "go_free",
			Label:      "Go 免费",
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: retailPlus,
			ProAmount:  retailPro,
			CampaignID: goC.ID,
		}
	}
	if hasTeam && (strings.Contains(strings.ToLower(teamC.ID), "one_dollar") || strings.Contains(strings.ToLower(teamC.ID), "1-dollar") || (teamC.HasAmt && teamC.Amt == 1)) {
		return AccountPromo{
			State:      "team_1usd",
			Label:      "Team $1",
			PlanType:   planType,
			Country:    cc,
			Currency:   "USD",
			PlusAmount: 1,
			ProAmount:  retailPro,
			CampaignID: teamC.ID,
		}
	}
	if hasPlus && plusC.HasPct && plusC.Pct > 0 {
		eff := retailPlus * (1 - plusC.Pct/100)
		return AccountPromo{
			State:      "discount",
			Label:      fmt.Sprintf("Plus -%.0f%%", plusC.Pct),
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: eff,
			ProAmount:  retailPro,
			CampaignID: plusC.ID,
		}
	}
	if hasPlus && plusC.HasAmt && plusC.Amt > 0 {
		return AccountPromo{
			State:      "discount",
			Label:      fmt.Sprintf("Plus 优惠 %.2f", plusC.Amt),
			PlanType:   planType,
			Country:    cc,
			Currency:   retailCur,
			PlusAmount: plusC.Amt,
			ProAmount:  retailPro,
			CampaignID: plusC.ID,
		}
	}

	if !plusCouponOK {
		return AccountPromo{
			State:    "error",
			Label:    "查券受限(保留原状态)",
			PlanType: planType,
			Country:  cc,
			Error:    "check_coupon 接口失败或被风控拦截，保留原状态",
		}
	}

	label := "无优惠"
	if retailPlus > 0 && retailCur != "" {
		label = fmt.Sprintf("无优惠 (%s %.0f)", retailCur, retailPlus)
	}
	return AccountPromo{
		State:      "none",
		Label:      label,
		PlanType:   planType,
		Country:    cc,
		Currency:   retailCur,
		PlusAmount: retailPlus,
		ProAmount:  retailPro,
	}
}

type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func (c *Client) fetchCampaigns(ctx context.Context, token, accountID, cc, baseProxy string, fp fingerprint.Profile) (map[string]promoCampaign, string, httpDoer, string, string) {
	lastReason := "网络超时"
	did := fp.DeviceID
	if did == "" {
		did = deviceID()
	}
	for attempt := 0; attempt < 3; attempt++ {
		useProxy := netx.PickProxy(baseProxy)
		if useProxy != "" {
			useProxy = netx.WithRegion(netx.Rotate(useProxy), cc)
		}
		cl, err := netx.NewClientWithProfile(useProxy, fp.UA, fp.TLSProfile)
		if err != nil {
			lastReason = err.Error()
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://chatgpt.com/backend-api/accounts/check/v4-2023-04-27", nil)
		if err != nil {
			lastReason = err.Error()
			continue
		}
		for k, v := range fp.Headers() {
			req.Header.Set(k, v)
		}
		req.Header.Set("authorization", "Bearer "+token)
		req.Header.Set("chatgpt-account-id", accountID)
		req.Header.Set("oai-device-id", did)
		req.Header.Set("oai-did", did)
		req.Header.Set("oai-language", fp.Lang)
		req.Header.Set("originator", "Codex Browser")
		req.Header.Set("x-openai-codex-window-type", "browser")
		req.Header.Set("x-openai-web-frontend", "codex_webview")
		req.Header.Set("x-openai-trial-urgency-pill", "1")
		req.Header.Set("referer", "https://chatgpt.com/")
		req.Header.Set("accept", "application/json")

		resp, err := cl.Do(req)
		if err != nil {
			lastReason = "网络超时"
			time.Sleep(800 * time.Millisecond)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()

		if resp.StatusCode == 401 {
			return nil, "", nil, "no_session", "登录失效(401)"
		}
		if resp.StatusCode == 403 {
			low := strings.ToLower(string(raw))
			if strings.Contains(low, "deactivat") || strings.Contains(low, "suspend") || strings.Contains(low, "ban") || strings.Contains(low, "deleted") {
				return nil, "", nil, "banned", "账号封禁/已删除(403)"
			}
			if strings.Contains(low, "cloudflare") || strings.Contains(low, "just a moment") {
				lastReason = "风控拦截(403)"
				time.Sleep(1200 * time.Millisecond)
				continue
			}
			return nil, "", nil, "no_session", "登录异常(403)"
		}
		if resp.StatusCode != 200 {
			lastReason = fmt.Sprintf("接口异常(%d)", resp.StatusCode)
			time.Sleep(800 * time.Millisecond)
			continue
		}

		var body struct {
			Detail   any `json:"detail"`
			Accounts map[string]struct {
				Account struct {
					AccountID string `json:"account_id"`
					PlanType  string `json:"plan_type"`
				} `json:"account"`
				Entitlement struct {
					SubscriptionPlan string `json:"subscription_plan"`
				} `json:"entitlement"`
				EligiblePromoCampaigns map[string]struct {
					ID       string `json:"id"`
					Metadata struct {
						Discount struct {
							Percentage  *float64 `json:"percentage"`
							Amount      *float64 `json:"amount"`
							FixedAmount *float64 `json:"fixed_amount"`
						} `json:"discount"`
						Duration struct {
							NumPeriods int `json:"num_periods"`
						} `json:"duration"`
					} `json:"metadata"`
				} `json:"eligible_promo_campaigns"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			lastReason = "解析失败"
			continue
		}
		if body.Detail != nil && len(body.Accounts) == 0 {
			det := strings.ToLower(fmt.Sprint(body.Detail))
			if strings.Contains(det, "token") || strings.Contains(det, "auth") || strings.Contains(det, "login") || strings.Contains(det, "expired") || strings.Contains(det, "deactivat") {
				return nil, "", nil, "no_session", "登录失效"
			}
		}
		out := map[string]promoCampaign{}
		for _, v := range body.Accounts {
			if v.Account.AccountID != "" && v.Account.AccountID != accountID {
				continue
			}
			pt := strings.ToLower(strings.TrimSpace(v.Account.PlanType))
			if pt == "" {
				sp := strings.ToLower(strings.TrimSpace(v.Entitlement.SubscriptionPlan))
				switch {
				case strings.Contains(sp, "pro"):
					pt = "pro"
				case strings.Contains(sp, "team") || strings.Contains(sp, "business"):
					pt = "team"
				case strings.Contains(sp, "plus"):
					pt = "plus"
				case sp != "":
					pt = "free"
				}
			}
			for plan, camp := range v.EligiblePromoCampaigns {
				if camp.ID == "" {
					continue
				}
				pc := promoCampaign{ID: camp.ID, Periods: camp.Metadata.Duration.NumPeriods}
				if camp.Metadata.Discount.Percentage != nil {
					pc.Pct = *camp.Metadata.Discount.Percentage
					pc.HasPct = true
				}
				if camp.Metadata.Discount.Amount != nil {
					pc.Amt = *camp.Metadata.Discount.Amount
					pc.HasAmt = true
				} else if camp.Metadata.Discount.FixedAmount != nil {
					pc.Amt = *camp.Metadata.Discount.FixedAmount
					pc.HasAmt = true
				}
				out[plan] = pc
			}
			return out, pt, cl, "", ""
		}
		if len(body.Accounts) > 0 {
			return out, "", cl, "", ""
		}
	}
	return nil, "", nil, "error", lastReason
}

func (c *Client) checkCoupon(ctx context.Context, reuseCl httpDoer, fp fingerprint.Profile, token, accountID, cc, baseProxy, coupon string) (string, bool) {
	u := "https://chatgpt.com/backend-api/promo_campaign/check_coupon?coupon=" + coupon + "&is_coupon_from_query_param=true"
	did := fp.DeviceID
	if did == "" {
		did = deviceID()
	}
	for attempt := 0; attempt < 3; attempt++ {
		var cl httpDoer
		if attempt == 0 && reuseCl != nil {
			cl = reuseCl
		} else {
			useProxy := netx.PickProxy(baseProxy)
			if useProxy != "" {
				useProxy = netx.WithRegion(netx.Rotate(useProxy), cc)
			}
			ncl, err := netx.NewClientWithProfile(useProxy, fp.UA, fp.TLSProfile)
			if err != nil {
				continue
			}
			cl = ncl
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		for k, v := range fp.Headers() {
			req.Header.Set(k, v)
		}
		req.Header.Set("authorization", "Bearer "+token)
		req.Header.Set("chatgpt-account-id", accountID)
		req.Header.Set("oai-device-id", did)
		req.Header.Set("oai-did", did)
		req.Header.Set("oai-language", fp.Lang)
		req.Header.Set("originator", "Codex Browser")
		req.Header.Set("x-openai-codex-window-type", "browser")
		req.Header.Set("x-openai-web-frontend", "codex_webview")
		req.Header.Set("x-openai-trial-urgency-pill", "1")
		req.Header.Set("referer", "https://chatgpt.com/")
		req.Header.Set("origin", "https://chatgpt.com")
		req.Header.Set("accept", "application/json")
		resp, err := cl.Do(req)
		if err != nil {
			time.Sleep(600 * time.Millisecond)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			// 403 Cloudflare / 429 限流 / 5xx 均属于接口受限，重试换 IP，绝不当成无优惠
			time.Sleep(800 * time.Millisecond)
			continue
		}
		var out struct {
			State string `json:"state"`
		}
		if json.Unmarshal(raw, &out) == nil && out.State != "" {
			return out.State, true
		}
	}
	return "", false
}
