// Package flow 实现上游交互全流程。
package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"

	"github.com/chixi/harbor/internal/fingerprint"
	"github.com/chixi/harbor/internal/netx"
)

// 上游地址。
const (
	home         = "https://chatgpt.com"
	promoLanding = home + "/?promo_campaign=plus-1-month-free"
	authBase     = "https://auth.openai.com"
	guardBase    = "https://sentinel.openai.com"
	callback     = home + "/api/auth/callback/openai"
)

// ErrBlocked 表示出口被拦，值得换 IP 重试。
var ErrBlocked = errors.New("出口被拦")

// Session 是一条任务的会话，出口固定。
type Session struct {
	Profile fingerprint.Profile
	Client  httpClient
	Device  string
	proxy   string
	token   string
}

type httpClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// New 用给定出口建会话。
type fpCtxKey struct{}

// WithProfile 将账号的固定设备指纹绑定到上下文，后续 flow.New 会优先复用该设备指纹。
func WithProfile(ctx context.Context, p fingerprint.Profile) context.Context {
	return context.WithValue(ctx, fpCtxKey{}, p)
}

// ProfileFromContext 从上下文读取绑定的固定设备指纹。
func ProfileFromContext(ctx context.Context) (fingerprint.Profile, bool) {
	if ctx == nil {
		return fingerprint.Profile{}, false
	}
	p, ok := ctx.Value(fpCtxKey{}).(fingerprint.Profile)
	return p, ok && p.DeviceID != "" && p.UA != ""
}

// New 造一个绑定出口的会话；若上下文携带账号固定指纹则复用之，否则按代理地区生成新指纹。
func New(ctx context.Context, proxy string) (*Session, error) {
	if p, ok := ProfileFromContext(ctx); ok {
		return NewWithProfile(ctx, proxy, p)
	}
	return NewWithProfile(ctx, proxy, fingerprint.NewForRegion(netx.RegionOf(proxy)))
}

// NewWithProfile 使用指定设备指纹造一个绑定出口的会话。
func NewWithProfile(ctx context.Context, proxy string, p fingerprint.Profile) (*Session, error) {
	c, err := netx.NewClientWithProfile(proxy, p.UA, p.TLSProfile)
	if err != nil {
		return nil, err
	}
	return &Session{Profile: p, Client: c, Device: p.DeviceID, proxy: proxy}, nil
}

// Close 释放底层连接。
func (s *Session) Close() {
	if closer, ok := s.Client.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// Fetch 用当前会话取一个地址，返回状态码与响应体。
func (s *Session) Fetch(ctx context.Context, url string) (int, []byte, error) {
	resp, raw, err := s.do(ctx, http.MethodGet, url, nil, map[string]string{
		"accept":  "application/json",
		"referer": home + "/",
	})
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, raw, nil
}

func (s *Session) hdr(extra map[string]string) http.Header {
	h := http.Header{}
	for k, v := range s.Profile.Headers() {
		h.Set(k, v)
	}
	for k, v := range extra {
		h.Set(k, v)
	}
	// 按当前账号的浏览器类型（Chrome / Safari）固定 HTTP/2 伪头与普通头顺序，避免 Go map 遍历乱序特征
	if s.Profile.IsSafari {
		h[http.PHeaderOrderKey] = []string{":method", ":scheme", ":path", ":authority"}
		h[http.HeaderOrderKey] = []string{
			"accept",
			"content-type",
			"content-length",
			"origin",
			"authorization",
			"chatgpt-account-id",
			"oai-device-id",
			"oai-did",
			"oai-language",
			"x-access-flow-invocation-id",
			"openai-sentinel-token",
			"openai-sentinel-so-token",
			"user-agent",
			"referer",
			"upgrade-insecure-requests",
			"sec-fetch-dest",
			"sec-fetch-mode",
			"sec-fetch-site",
			"accept-language",
			"accept-encoding",
			"cookie",
		}
	} else {
		h[http.PHeaderOrderKey] = []string{":method", ":authority", ":scheme", ":path"}
		h[http.HeaderOrderKey] = []string{
			"content-length",
			"sec-ch-ua-platform",
			"sec-ch-ua",
			"sec-ch-ua-mobile",
			"user-agent",
			"authorization",
			"chatgpt-account-id",
			"oai-device-id",
			"oai-did",
			"oai-language",
			"x-access-flow-invocation-id",
			"openai-sentinel-token",
			"openai-sentinel-so-token",
			"content-type",
			"accept",
			"upgrade-insecure-requests",
			"origin",
			"sec-fetch-site",
			"sec-fetch-mode",
			"sec-fetch-dest",
			"referer",
			"accept-encoding",
			"accept-language",
			"cookie",
		}
	}
	return h
}

func (s *Session) do(ctx context.Context, method, url string, body io.Reader, extra map[string]string) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header = s.hdr(extra)
	resp, err := s.Client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp, nil, err
	}
	return resp, raw, nil
}

// guard 领一次放行凭据。
func (s *Session) guard(ctx context.Context, kind string) (map[string]string, error) {
	body, err := fingerprint.ChallengeBody(s.Profile)
	if err != nil {
		return nil, err
	}
	resp, raw, err := s.do(ctx, http.MethodPost, guardBase+"/backend-api/sentinel/req",
		strings.NewReader(body), map[string]string{
			"content-type": "text/plain;charset=UTF-8",
			"origin":       guardBase,
			"referer":      guardBase + "/backend-api/sentinel/frame.html?sv=20260810913b",
		})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("放行接口 HTTP %d", resp.StatusCode)
	}
	var srv fingerprint.Server
	if err := json.Unmarshal(raw, &srv); err != nil {
		return nil, err
	}
	tok, err := fingerprint.Build(s.Profile, srv, kind)
	if err != nil {
		return nil, err
	}
	head, err := tok.Marshal()
	if err != nil {
		return nil, err
	}
	out := map[string]string{"openai-sentinel-token": head}
	if so, err := fingerprint.SOHeader(srv, s.Device, kind); err == nil && so != "" {
		out["openai-sentinel-so-token"] = so
	}
	return out, nil
}

func (s *Session) authHdr(ctx context.Context, kind, referer string, extra map[string]string) (map[string]string, error) {
	h := map[string]string{
		"accept":                      "application/json",
		"content-type":                "application/json",
		"origin":                      authBase,
		"referer":                     referer,
		"sec-fetch-dest":              "empty",
		"sec-fetch-mode":              "cors",
		"sec-fetch-site":              "same-origin",
		"x-access-flow-invocation-id": randUUID(),
	}
	g, err := s.guard(ctx, kind)
	if err != nil {
		return h, err
	}
	for k, v := range g {
		h[k] = v
	}
	for k, v := range extra {
		h[k] = v
	}
	return h, nil
}

// Bootstrap 打开带活动落地页来源的注册验证页（带 login_hint，适合免密 OTP 路径）。
func (s *Session) Bootstrap(ctx context.Context, email string) error {
	return s.bootstrap(ctx, email)
}

// BootstrapForPasswordSignup 打开标准密码注册页（不带 login_hint，停在 /log-in-or-create-account，
// 以便后续 authorize/continue -> user/register -> email-otp/send 严格按浏览器步骤推进）。
func (s *Session) BootstrapForPasswordSignup(ctx context.Context) error {
	return s.bootstrap(ctx, "")
}

func (s *Session) bootstrap(ctx context.Context, email string) error {
	resp, _, err := s.do(ctx, http.MethodGet, promoLanding, nil, map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "none",
		"upgrade-insecure-requests": "1",
	})
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("打开首页 HTTP %d", resp.StatusCode)
	}

	_, raw, err := s.do(ctx, http.MethodGet, home+"/api/auth/csrf", nil,
		map[string]string{"referer": promoLanding})
	if err != nil {
		return err
	}
	var csrf struct {
		Token string `json:"csrfToken"`
	}
	if err := json.Unmarshal(raw, &csrf); err != nil || csrf.Token == "" {
		return fmt.Errorf("取 csrf 失败")
	}

	u := fmt.Sprintf("%s/api/auth/signin/openai?prompt=login&screen_hint=signup"+
		"&auth_session_logging_id=%s",
		home, randUUID())
	if strings.TrimSpace(email) != "" {
		u += "&login_hint=" + url.QueryEscape(email)
	}
	form := "callbackUrl=" + url.QueryEscape(promoLanding) + "&csrfToken=" + csrf.Token + "&json=true"
	resp, raw, err = s.do(ctx, http.MethodPost, u, strings.NewReader(form), map[string]string{
		"accept":         "*/*",
		"content-type":   "application/x-www-form-urlencoded;charset=UTF-8",
		"origin":         home,
		"referer":        promoLanding,
		"sec-fetch-dest": "empty",
		"sec-fetch-mode": "cors",
		"sec-fetch-site": "same-origin",
	})
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("登录请求 HTTP %d", resp.StatusCode)
	}
	var signed struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &signed); err != nil || signed.URL == "" {
		return fmt.Errorf("登录返回缺少跳转地址")
	}

	resp, _, err = s.do(ctx, http.MethodGet, signed.URL, nil, map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"referer":                   home + "/",
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "cross-site",
		"upgrade-insecure-requests": "1",
	})
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case 200:
		return nil
	case 403, 429:
		return fmt.Errorf("%w: 授权页 HTTP %d", ErrBlocked, resp.StatusCode)
	default:
		return fmt.Errorf("授权页 HTTP %d", resp.StatusCode)
	}
}

// RegisterWithPassword 走标准邮箱+密码注册路径（authorize/continue -> user/register），
// 成功后上游会自动发送邮箱验证码；若上游不接受则返回 false，由调用方平滑回退到免密 OTP 注册流。
func (s *Session) RegisterWithPassword(ctx context.Context, email, password string) (bool, error) {
	h1, err := s.authHdr(ctx, "authorize_continue", authBase+"/log-in-or-create-account", nil)
	if err != nil {
		return false, err
	}
	b1, _ := json.Marshal(map[string]any{
		"username":    map[string]string{"kind": "email", "value": email},
		"screen_hint": "signup",
	})
	resp1, raw1, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/authorize/continue",
		strings.NewReader(string(b1)), h1)
	if err != nil {
		return false, err
	}
	if resp1.StatusCode != 200 {
		return false, fmt.Errorf("authorize/continue HTTP %d: %s", resp1.StatusCode, snippet(raw1))
	}

	h2, err := s.authHdr(ctx, "username_password_create", authBase+"/create-account/password", nil)
	if err != nil {
		return false, err
	}
	b2, _ := json.Marshal(map[string]string{
		"username": email,
		"password": password,
	})
	resp2, raw2, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/user/register",
		strings.NewReader(string(b2)), h2)
	if err != nil {
		return false, err
	}
	if resp2.StatusCode != 200 {
		return false, fmt.Errorf("user/register HTTP %d: %s", resp2.StatusCode, snippet(raw2))
	}

	// 与真实浏览器一致：user/register 成功后立即 GET /api/accounts/email-otp/send 触发首封验证码邮件
	resp3, raw3, err := s.do(ctx, http.MethodGet, authBase+"/api/accounts/email-otp/send", nil, map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"referer":                   authBase + "/create-account/password",
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "same-origin",
		"upgrade-insecure-requests": "1",
	})
	if err != nil {
		return false, err
	}
	if resp3.StatusCode >= 400 {
		return false, fmt.Errorf("email-otp/send HTTP %d: %s", resp3.StatusCode, snippet(raw3))
	}
	return true, nil
}

// SendOTP 发验证码。
func (s *Session) SendOTP(ctx context.Context) error {
	h, err := s.authHdr(ctx, "email_otp_send", authBase+"/email-verification", nil)
	if err != nil {
		return err
	}
	resp, raw, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/passwordless/send-otp",
		strings.NewReader("{}"), h)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("发码 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	return nil
}

// ValidateOTP 校验验证码，返回页面类型。
func (s *Session) ValidateOTP(ctx context.Context, code string) (string, error) {
	h, err := s.authHdr(ctx, "email_otp_validate", authBase+"/email-verification", nil)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, raw, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/email-otp/validate",
		strings.NewReader(string(body)), h)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("校验码 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	return pageType(raw), nil
}

// CreateAccount 建档，返回回调地址。
func (s *Session) CreateAccount(ctx context.Context, name, birthdate string) (string, error) {
	h, err := s.authHdr(ctx, "oauth_create_account", authBase+"/about-you", nil)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"name": name, "birthdate": birthdate})
	resp, raw, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/create_account",
		strings.NewReader(string(body)), h)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("建档 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	var out struct {
		Continue string `json:"continue_url"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Continue == "" {
		return "", fmt.Errorf("建档返回缺少跳转地址")
	}
	return out.Continue, nil
}

// Callback 跟随回调并把登录态取回来。
func (s *Session) Callback(ctx context.Context, u string) (string, error) {
	if _, _, err := s.do(ctx, http.MethodGet, u, nil, map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"referer":                   authBase + "/",
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "cross-site",
		"upgrade-insecure-requests": "1",
	}); err != nil {
		return "", err
	}
	_, raw, err := s.do(ctx, http.MethodGet, home+"/api/auth/session", nil,
		map[string]string{"referer": home + "/"})
	if err != nil {
		return "", err
	}
	var sess struct {
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(raw, &sess)
	return sess.AccessToken, nil
}

// SessionToken 读当前登录态。
func (s *Session) SessionToken(ctx context.Context) (string, error) {
	_, raw, err := s.do(ctx, http.MethodGet, home+"/api/auth/session", nil,
		map[string]string{"referer": home + "/"})
	if err != nil {
		return "", err
	}
	var sess struct {
		AccessToken string `json:"accessToken"`
	}
	_ = json.Unmarshal(raw, &sess)
	return sess.AccessToken, nil
}

// SetPassword 用第二封验证码写密码。
func (s *Session) SetPassword(ctx context.Context, email, password string, otp func() string) (string, bool) {
	_, raw, err := s.do(ctx, http.MethodGet, home+"/api/auth/csrf", nil,
		map[string]string{"referer": home + "/"})
	if err != nil {
		return "", false
	}
	var csrf struct {
		Token string `json:"csrfToken"`
	}
	if json.Unmarshal(raw, &csrf) != nil || csrf.Token == "" {
		return "", false
	}

	u := fmt.Sprintf("%s/api/auth/signin/openai?prompt=login&screen_hint=login_or_signup"+
		"&reauth=password&max_age=0&login_hint=%s&post_login_add_password=true",
		home, url.QueryEscape(email))
	form := "callbackUrl=" + url.QueryEscape(home+"/settings/security") +
		"&csrfToken=" + csrf.Token + "&json=true"
	resp, raw, err := s.do(ctx, http.MethodPost, u, strings.NewReader(form), map[string]string{
		"accept":         "*/*",
		"content-type":   "application/x-www-form-urlencoded;charset=UTF-8",
		"origin":         home,
		"referer":        home + "/",
		"sec-fetch-dest": "empty",
		"sec-fetch-mode": "cors",
		"sec-fetch-site": "same-origin",
	})
	if err != nil || resp.StatusCode != 200 {
		return "", false
	}
	var signed struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &signed) != nil || signed.URL == "" {
		return "", false
	}
	if _, _, err := s.do(ctx, http.MethodGet, signed.URL, nil,
		map[string]string{"accept": "text/html"}); err != nil {
		return "", false
	}

	if err := s.SendOTP(ctx); err != nil {
		return "", false
	}
	code := otp()
	if code == "" {
		return "", false
	}
	page, err := s.ValidateOTP(ctx, code)
	if err != nil || !strings.Contains(page, "password") {
		return "", false
	}
	h, err := s.authHdr(ctx, "password_add", authBase+"/reset-password/new-password", nil)
	if err != nil {
		return "", false
	}
	body, _ := json.Marshal(map[string]string{"password": password})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/password/add",
		strings.NewReader(string(body)), h)
	if err != nil || resp.StatusCode != 200 {
		return "", false
	}
	var out struct {
		Continue string `json:"continue_url"`
	}
	_ = json.Unmarshal(raw, &out)
	token := ""
	if out.Continue != "" {
		token, _ = s.Callback(ctx, out.Continue)
	}
	return token, true
}

func pageType(raw []byte) string {
	var v struct {
		Page struct {
			Type string `json:"type"`
		} `json:"page"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Page.Type
}

func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

func randUUID() string {
	return fingerprint.New().DeviceID
}

// 时序常量，测试可覆盖。
var pause = func(d time.Duration) {}
