package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
)

type pwdVerifyResult struct {
	ContinueURL string
	PageType    string
	FactorID    string
}

// PasswordLogin 用账号密码换新登录态，供异步任务在登录态失效时兜底。
func PasswordLogin(ctx context.Context, s *Session, email, password string) (string, error) {
	pv, err := passwordVerify(ctx, s, email, password)
	if err != nil {
		return "", err
	}
	if strings.Contains(pv.ContinueURL, "mfa") || strings.Contains(pv.PageType, "mfa") {
		return "", errors.New("账号开了双因子，需要验证码")
	}
	token, err := s.Callback(ctx, pv.ContinueURL)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("登录后没拿到登录态")
	}
	return token, nil
}

// PasswordLoginTOTP 带双因子的登录：密码通过后现算验证码走完挑战。
func PasswordLoginTOTP(ctx context.Context, s *Session, email, password, secret string) (string, error) {
	pv, err := passwordVerify(ctx, s, email, password)
	if err != nil {
		return "", err
	}
	next := pv.ContinueURL
	if strings.Contains(next, "mfa") || strings.Contains(pv.PageType, "mfa") {
		if secret == "" {
			return "", errors.New("账号需要双因子验证码，但没有密钥")
		}
		if next, err = solveMFA(ctx, s, pv, secret); err != nil {
			return "", err
		}
	}
	token, err := s.Callback(ctx, next)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errors.New("登录后没拿到登录态")
	}
	return token, nil
}

// passwordVerify 走标准 4 步（csrf -> signin -> authorize/continue -> password/verify），返回下一步与 MFA 因子信息。
func passwordVerify(ctx context.Context, s *Session, email, password string) (pwdVerifyResult, error) {
	var zero pwdVerifyResult
	resp, raw, err := s.do(ctx, http.MethodGet, home+"/api/auth/csrf", nil,
		map[string]string{"referer": home + "/", "accept": "application/json"})
	if err != nil {
		return zero, err
	}
	if resp.StatusCode != 200 {
		return zero, fmt.Errorf("取 csrf HTTP %d", resp.StatusCode)
	}
	var csrf struct {
		Token string `json:"csrfToken"`
	}
	if json.Unmarshal(raw, &csrf) != nil || csrf.Token == "" {
		return zero, errors.New("取 csrf 失败")
	}

	u := home + "/api/auth/signin/openai?prompt=login&screen_hint=login"
	form := "callbackUrl=" + url.QueryEscape(home+"/") + "&csrfToken=" + url.QueryEscape(csrf.Token) + "&json=true"
	resp, raw, err = s.do(ctx, http.MethodPost, u, strings.NewReader(form), map[string]string{
		"accept":         "*/*",
		"content-type":   "application/x-www-form-urlencoded;charset=UTF-8",
		"origin":         home,
		"referer":        home + "/",
		"sec-fetch-dest": "empty",
		"sec-fetch-mode": "cors",
		"sec-fetch-site": "same-origin",
	})
	if err != nil {
		return zero, err
	}
	if resp.StatusCode != 200 {
		return zero, fmt.Errorf("登录请求 HTTP %d", resp.StatusCode)
	}
	var signed struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &signed) != nil || signed.URL == "" {
		return zero, errors.New("登录返回缺少跳转地址")
	}

	resp0, _, err := s.do(ctx, http.MethodGet, signed.URL, nil, map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "same-site",
		"upgrade-insecure-requests": "1",
	})
	if err != nil {
		return zero, err
	}
	if resp0.StatusCode >= 400 {
		return zero, fmt.Errorf("访问授权页 HTTP %d", resp0.StatusCode)
	}
	// 同步服务端下发的 oai-did Cookie，确保后续 Sentinel 与授权会话绑定一致
	if jarCl, ok := s.Client.(interface{ GetCookies(*url.URL) []*http.Cookie }); ok {
		if authU, uerr := url.Parse(authBase); uerr == nil {
			for _, ck := range jarCl.GetCookies(authU) {
				if ck.Name == "oai-did" && strings.TrimSpace(ck.Value) != "" {
					s.Device = strings.TrimSpace(ck.Value)
					s.Profile.DeviceID = s.Device
					break
				}
			}
		}
	}

	// 先走 authorize/continue 校验邮箱（与真实网页登录一致，避免直接 password/verify 触发 409）
	h1, err := s.authHdr(ctx, "authorize_continue", authBase+"/log-in", nil)
	if err != nil {
		return zero, err
	}
	contBody, _ := json.Marshal(map[string]any{
		"username":    map[string]string{"value": email, "kind": "email"},
		"screen_hint": "login",
	})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/authorize/continue",
		strings.NewReader(string(contBody)), h1)
	if err != nil {
		return zero, err
	}
	if resp.StatusCode != 200 {
		return zero, fmt.Errorf("邮箱校验 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}

	h2, err := s.authHdr(ctx, "password_verify", authBase+"/log-in/password", nil)
	if err != nil {
		return zero, err
	}
	body, _ := json.Marshal(map[string]string{"password": password})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/password/verify",
		strings.NewReader(string(body)), h2)
	if err != nil {
		return zero, err
	}
	if resp.StatusCode != 200 {
		return zero, fmt.Errorf("密码校验 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	var out struct {
		Continue string `json:"continue_url"`
		Page     struct {
			Type    string `json:"type"`
			Payload struct {
				FactorID string `json:"factor_id"`
				Factors  []struct {
					ID         string `json:"id"`
					FactorType string `json:"factor_type"`
				} `json:"factors"`
			} `json:"payload"`
		} `json:"page"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.Continue == "" {
		return zero, errors.New("密码校验后没有跳转地址")
	}
	fid := strings.TrimSpace(out.Page.Payload.FactorID)
	if fid == "" {
		for _, fac := range out.Page.Payload.Factors {
			if fac.FactorType == "totp" && fac.ID != "" {
				fid = fac.ID
				break
			}
		}
		if fid == "" && len(out.Page.Payload.Factors) > 0 {
			fid = out.Page.Payload.Factors[0].ID
		}
	}
	if fid == "" && strings.Contains(out.Continue, "/mfa-challenge/") {
		clean := strings.SplitN(out.Continue, "?", 2)[0]
		clean = strings.TrimRight(clean, "/")
		if idx := strings.LastIndex(clean, "/"); idx >= 0 {
			fid = clean[idx+1:]
		}
	}
	return pwdVerifyResult{
		ContinueURL: out.Continue,
		PageType:    out.Page.Type,
		FactorID:    fid,
	}, nil
}

// solveMFA 走完 totp 挑战，返回下一步跳转地址。
func solveMFA(ctx context.Context, s *Session, pv pwdVerifyResult, secret string) (string, error) {
	id := strings.TrimSpace(pv.FactorID)
	if id == "" && strings.Contains(pv.ContinueURL, "/mfa-challenge/") {
		clean := strings.SplitN(pv.ContinueURL, "?", 2)[0]
		clean = strings.TrimRight(clean, "/")
		if idx := strings.LastIndex(clean, "/"); idx >= 0 {
			id = clean[idx+1:]
		}
	}
	if id == "" {
		return "", fmt.Errorf("认证页地址异常: %s", pv.ContinueURL)
	}
	page := pv.ContinueURL
	if !strings.HasPrefix(page, "http://") && !strings.HasPrefix(page, "https://") {
		page = authBase + page
	}
	if _, _, err := s.do(ctx, http.MethodGet, page, nil, map[string]string{
		"accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	}); err != nil {
		return "", err
	}

	mfaHdr := map[string]string{
		"accept":         "application/json",
		"content-type":   "application/json",
		"origin":         authBase,
		"referer":        page,
		"sec-fetch-dest": "empty",
		"sec-fetch-mode": "cors",
		"sec-fetch-site": "same-origin",
	}
	issue, _ := json.Marshal(map[string]string{"id": id, "type": "totp"})
	resp, raw, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/mfa/issue_challenge",
		strings.NewReader(string(issue)), mfaHdr)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("发起挑战 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}

	// 若当前 30 秒 TOTP 窗口剩余不足 2 秒，稍等切到下一窗口避免边界失效
	if rem := 30 - (time.Now().Unix() % 30); rem <= 2 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Duration(rem+1) * time.Second):
		}
	}
	code, err := TOTPCode(secret)
	if err != nil {
		return "", err
	}
	verify, _ := json.Marshal(map[string]string{"id": id, "type": "totp", "code": code})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/mfa/verify",
		strings.NewReader(string(verify)), mfaHdr)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("验证码校验 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	var out struct {
		Continue string `json:"continue_url"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Continue == "" {
		return "", errors.New("验证码通过后没有跳转地址")
	}
	return out.Continue, nil
}

// EnrollTOTP 只做登记，返回密钥与登记号。
func EnrollTOTP(ctx context.Context, s *Session, token string) (string, string, error) {
	if token == "" {
		return "", "", errors.New("没有登录态")
	}
	code, raw, err := s.backend(ctx, "/backend-api/accounts/mfa/enroll",
		map[string]string{"factor_type": "totp", "source": "settings"}, token)
	if err != nil {
		return "", "", err
	}
	if code != 200 {
		return "", "", fmt.Errorf("登记 HTTP %d: %s", code, snippet(raw))
	}
	var out struct {
		Secret    string `json:"secret"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Secret == "" {
		return "", "", errors.New("登记返回缺少密钥")
	}
	return out.Secret, out.SessionID, nil
}

// ActivateTOTP 提交动态码激活。
func ActivateTOTP(ctx context.Context, s *Session, token, sessionID, code string) error {
	if token == "" {
		return errors.New("没有登录态")
	}
	httpCode, raw, err := s.backend(ctx, "/backend-api/accounts/mfa/user/activate_enrollment",
		map[string]string{
			"factor_type": "totp",
			"session_id":  sessionID,
			"code":        code,
			"source":      "settings",
		}, token)
	if err != nil {
		return err
	}
	if httpCode != 200 {
		return fmt.Errorf("激活 HTTP %d: %s", httpCode, snippet(raw))
	}
	return nil
}

// FactorDecision 收尾确认。
func FactorDecision(ctx context.Context, s *Session, token string) error {
	if token == "" {
		return errors.New("没有登录态")
	}
	code, raw, err := s.backend(ctx, "/backend-api/accounts/mfa/factor_decision",
		map[string]string{"entrypoint": "post_totp"}, token)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("确认 HTTP %d: %s", code, snippet(raw))
	}
	return nil
}
