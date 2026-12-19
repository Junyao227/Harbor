package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/flow"
	"github.com/chixi/harbor/internal/netx"
	"github.com/chixi/harbor/internal/store"
)

// sessionSummary 是从 /api/auth/session 里挑出来给界面看的字段。
type sessionSummary struct {
	Plan     string `json:"plan"`
	Country  string `json:"country"`
	Region   string `json:"region"`
	IP       string `json:"ip"`
	Expires  string `json:"expires"`
	Email    string `json:"email"`
	DeviceID string `json:"device_id"`
}

// sessionRow 是单个账号的刷新结果。
type sessionRow struct {
	ID      int64           `json:"id"`
	Email   string          `json:"email"`
	OK      bool            `json:"ok"`
	Summary *sessionSummary `json:"summary,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// handleAccountSession 用账号自己的密码+双因子登录，取 /api/auth/session。
//
// 拿到的是账号真实数据：套餐、国家/地区、真实出口 IP、令牌与到期时间。
func (s *Server) handleAccountSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs     []int64 `json:"ids"`
		All     bool    `json:"all"`
		Workers int     `json:"workers"`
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
	if in.Workers < 1 || in.Workers > 4 {
		in.Workers = 2
	}

	out := make([]sessionRow, len(ids))
	sem := make(chan struct{}, in.Workers)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = s.refreshSession(r.Context(), id)
		}(i, id)
	}
	wg.Wait()

	ok := 0
	for _, row := range out {
		if row.OK {
			ok++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": ok, "failed": len(out) - ok, "rows": out,
	})
}

// RefreshSessionAfterMFA 在 Q5 绑完 2FA 后立刻用账号固定 Mac 指纹换取带 2FA 认证的长效会话。
func (s *Server) RefreshSessionAfterMFA(ctx context.Context, id int64) {
	res := s.refreshSession(ctx, id)
	if res.OK {
		if s.Hub != nil {
			s.Hub.Logf("%s 2FA 绑定后已保存长效会话（Session）", res.Email)
		}
	} else if s.Hub != nil && res.Error != "" {
		s.Hub.Logf("%s 2FA 后刷新会话失败（后台巡检会自动补刷）：%s", res.Email, res.Error)
	}
}

// refreshSession 对单个账号执行一次会话刷新。
func (s *Server) refreshSession(ctx context.Context, id int64) sessionRow {
	res := sessionRow{ID: id}
	acc, err := s.Store.GetAccount(ctx, id)
	if err != nil {
		res.Error = "账号不存在"
		return res
	}
	res.Email = acc.Email
	if acc.Password == "" {
		res.Error = "没有密码"
		return res
	}

	st, _ := s.Store.GetSettings(ctx)

	// 终身 1 号 1 固定设备指纹：读取已绑定的设备指纹；老号首次刷新时生成并固化落库。
	fp, hasFP := fingerprint.Parse(acc.FPJSON)
	if !hasFP {
		reg := acc.PriceCountry
		if reg == "" || reg == netx.RandCode {
			reg = netx.RegionOf(acc.Proxy)
		}
		if reg == "" || reg == netx.RandCode {
			reg = st.Region
		}
		fp = fingerprint.NewForRegion(reg)
		_ = s.Store.SetAccountFP(ctx, id, fp.Marshal())
	}
	ctx = flow.WithProfile(ctx, fp)

	// 优先使用设置里新鲜轮换的 sid 出口（避免账号旧 sid 过期导致请求间漂移 IP 触发 409），
	// 准备两份独立的新出口，遇到网络错误或 409 会话失效时自动换新出口重试一次。
	var proxies []string
	if st.Proxy != "" {
		region := netx.RegionOf(acc.Proxy)
		if region == "" || region == netx.RandCode {
			region = st.Region
		}
		proxies = append(proxies,
			netx.WithRegion(netx.Rotate(st.Proxy), region),
			netx.WithRegion(netx.Rotate(st.Proxy), region),
		)
	} else if acc.Proxy != "" {
		proxies = append(proxies, acc.Proxy)
	}

	var (
		sum     *sessionSummary
		token   string
		raw     []byte
		lastErr error
	)
	for _, proxy := range proxies {
		if proxy == "" {
			continue
		}
		sum, token, raw, lastErr = s.fetchSession(ctx, acc.Email, acc.Password, acc.TotpSecret, proxy)
		if lastErr == nil {
			break
		}
		if store.IsAccountDeletedErr(lastErr) {
			break
		}
		// 网络错误或 409 会话失效（代理漂移 IP）值得换新 sid 出口重试
		if !transportErr(lastErr) && !strings.Contains(lastErr.Error(), "409") && !strings.Contains(lastErr.Error(), "no longer valid") {
			break
		}
	}
	if lastErr != nil {
		if store.IsAccountDeletedErr(lastErr) {
			_ = s.Store.MarkAccountDeleted(ctx, id, lastErr.Error())
		}
		res.Error = lastErr.Error()
		return res
	}

	_ = s.Store.SetAccountSession(ctx, id, string(raw), time.Now().Unix())
	if sum.Country != "" {
		_ = s.Store.SetAccountCountry(ctx, id, sum.Country)
	}
	if sum.Plan != "" {
		_ = s.Store.SetAccountPlan(ctx, id, strings.ToLower(strings.TrimSpace(sum.Plan)))
	}
	if token != "" {
		_ = s.Store.SetAccountToken(ctx, id, token)
	}

	res.OK = true
	res.Summary = sum
	return res
}

func parseSession(raw []byte) (*sessionSummary, error) {
	var d struct {
		AccessToken string `json:"accessToken"`
		Expires     string `json:"expires"`
		Account     struct {
			PlanType string `json:"planType"`
		} `json:"account"`
		User struct {
			Email string `json:"email"`
		} `json:"user"`
		Statsig struct {
			Country  string `json:"country"`
			Region   string `json:"region"`
			IP       string `json:"ip"`
			DeviceID string `json:"deviceId"`
		} `json:"statsigContext"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, errors.New("会话不是合法 JSON")
	}
	if d.AccessToken == "" && d.User.Email == "" {
		return nil, errors.New("会话为空，可能没登录成功")
	}
	return &sessionSummary{
		Plan: d.Account.PlanType, Country: d.Statsig.Country, Region: d.Statsig.Region,
		IP: d.Statsig.IP, Expires: d.Expires, Email: d.User.Email, DeviceID: d.Statsig.DeviceID,
	}, nil
}

// fetchSession 用给定出口登录并取一次会话。
func (s *Server) fetchSession(ctx context.Context, email, password, secret, proxy string) (*sessionSummary, string, []byte, error) {
	sess, err := flow.New(ctx, proxy)
	if err != nil {
		return nil, "", nil, errors.New("代理不可用: " + err.Error())
	}
	defer sess.Close()

	token, err := flow.PasswordLoginTOTP(ctx, sess, email, password, secret)
	if err != nil {
		return nil, "", nil, err
	}
	code, raw, err := sess.Fetch(ctx, "https://chatgpt.com/api/auth/session")
	if err != nil {
		return nil, "", nil, err
	}
	if code != 200 {
		return nil, "", nil, errors.New("取会话 HTTP " + strconv.Itoa(code))
	}
	sum, err := parseSession(raw)
	if err != nil {
		return nil, "", nil, err
	}
	return sum, token, raw, nil
}

// transportErr 判断是不是出口/网络层面的问题，这类才值得换代理重试。
func transportErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	for _, k := range []string{"EOF", "deadline exceeded", "timeout", "connection reset",
		"connection refused", "no such host", "proxyconnect"} {
		if strings.Contains(msg, k) {
			return true
		}
	}
	return false
}
