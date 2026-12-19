package flow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
)

// ErrPhoneRejected 表示手机号被上游风控拒绝（如 fraud_guard / VoIP / 已达上限 / 收码超时），可退费换号重试。
var ErrPhoneRejected = errors.New("手机号被上游拒绝")

// ErrPhoneAlreadyDone 表示该账号 OAuth 登录未触发 add-phone（可能已绑定或免手机验证）。
var ErrPhoneAlreadyDone = errors.New("账号未触发 add-phone")

const (
	codexClientID    = "app_EMoamEEZ73f0CkXaXp7hrann"
	codexRedirectURI = "http://localhost:1455/auth/callback"
	codexScope       = "openid profile email offline_access"
)

func randPKCE() (verifier, challenge, state string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	sb := make([]byte, 16)
	_, _ = rand.Read(sb)
	state = hex.EncodeToString(sb)
	return
}

// EnterAddPhoneSession 通过 Codex OAuth 授权登录（邮箱+密码+2FA）触发并进入 auth.openai.com/add-phone 会话。
// 若登录完成后直接跳过 add-phone（进入 consent 或回调），返回 ErrPhoneAlreadyDone。
func EnterAddPhoneSession(ctx context.Context, s *Session, email, password, totpSecret string, logf func(string, ...any)) error {
	log := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	if strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" {
		return errors.New("add-phone 需要账号邮箱与密码")
	}

	_, challenge, state := randPKCE()
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", codexClientID)
	q.Set("redirect_uri", codexRedirectURI)
	q.Set("scope", codexScope)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("id_token_add_organizations", "true")
	q.Set("codex_cli_simplified_flow", "true")
	q.Set("state", state)
	q.Set("originator", "codex_cli_rs")

	log("%s Q6 [1/5] 打开 OAuth 授权页…", email)
	authURL := authBase + "/oauth/authorize?" + q.Encode()
	resp, raw, err := s.do(ctx, http.MethodGet, authURL, nil, map[string]string{
		"accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	})
	if err != nil {
		return fmt.Errorf("打开 OAuth 授权页失败: %w", err)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("打开 OAuth 授权页 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}

	// 1. 提交邮箱 authorize/continue
	log("%s Q6 [2/5] 提交邮箱 (authorize/continue)…", email)
	h1, err := s.authHdr(ctx, "authorize_continue", authBase+"/log-in", nil)
	if err != nil {
		return fmt.Errorf("生成 authorize_continue 请求头失败: %w", err)
	}
	contBody, _ := json.Marshal(map[string]any{
		"username": map[string]string{"value": email, "kind": "email"},
	})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/authorize/continue",
		strings.NewReader(string(contBody)), h1)
	if err != nil {
		return fmt.Errorf("提交邮箱失败: %w", err)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("提交邮箱 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	var step1 struct {
		Continue string `json:"continue_url"`
		Page     struct {
			Type string `json:"type"`
		} `json:"page"`
	}
	_ = json.Unmarshal(raw, &step1)
	next := step1.Continue

	// 若命中邮箱验证码页，切换密码登录入口
	if strings.Contains(next, "email-verification") || step1.Page.Type == "email_otp_verification" {
		_, _, _ = s.do(ctx, http.MethodGet, authBase+"/log-in/password", nil, map[string]string{"accept": "text/html"})
	}

	// 2. 提交密码 password/verify
	log("%s Q6 [3/5] 校验密码 (password/verify)…", email)
	h2, err := s.authHdr(ctx, "password_verify", authBase+"/log-in/password", nil)
	if err != nil {
		return fmt.Errorf("生成 password_verify 请求头失败: %w", err)
	}
	pwBody, _ := json.Marshal(map[string]string{"password": password})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/password/verify",
		strings.NewReader(string(pwBody)), h2)
	if err != nil {
		return fmt.Errorf("密码校验失败: %w", err)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("密码校验 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	var step2 struct {
		Continue string `json:"continue_url"`
		Page     struct {
			Type string `json:"type"`
		} `json:"page"`
	}
	_ = json.Unmarshal(raw, &step2)
	next = step2.Continue

	// 3. 若触发 2FA 挑战，用已绑定的 TOTP 密钥完成校验
	if strings.Contains(next, "/mfa-challenge/") {
		if strings.TrimSpace(totpSecret) == "" {
			return errors.New("账号需要 2FA 校验但缺少 TOTP 密钥")
		}
		log("%s Q6 [4/5] 校验 2FA 动态码 (mfa-challenge)…", email)
		next, err = solveMFA(ctx, s, pwdVerifyResult{ContinueURL: next}, totpSecret)
		if err != nil {
			return fmt.Errorf("2FA 挑战失败: %w", err)
		}
	}

	// 4. 检查是否进入 add-phone
	if !strings.Contains(next, "/add-phone") && step2.Page.Type != "add_phone" {
		return fmt.Errorf("%w (next=%s)", ErrPhoneAlreadyDone, next)
	}

	// 加载 add-phone 页面上下文
	addPage := authBase + "/add-phone"
	if strings.HasPrefix(next, "http") {
		addPage = next
	} else if strings.HasPrefix(next, "/") {
		addPage = authBase + next
	}
	_, _, err = s.do(ctx, http.MethodGet, addPage, nil, map[string]string{
		"accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	})
	if err != nil {
		return fmt.Errorf("打开 add-phone 页面失败: %w", err)
	}
	log("%s Q6 [5/5] 已进入 add-phone 页面，开始向 smsbower 取号…", email)
	return nil
}

// SubmitAddPhone 在已进入 add-phone 的 OAuth 会话中发送手机验证码并校验 6 位短信码。
func SubmitAddPhone(ctx context.Context, s *Session, email, phoneE164 string, waitCode func(context.Context, time.Duration) string, logf func(string, ...any)) error {
	log := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	if strings.TrimSpace(phoneE164) == "" {
		return errors.New("缺少手机号")
	}
	if !strings.HasPrefix(phoneE164, "+") {
		phoneE164 = "+" + phoneE164
	}
	if waitCode == nil {
		return errors.New("未提供短信收码器")
	}

	addPhonePage := authBase + "/add-phone"
	hdr, err := s.authHdr(ctx, "add_phone", addPhonePage, nil)
	if err != nil {
		return fmt.Errorf("生成 add-phone 请求头失败: %w", err)
	}

	sendBody, _ := json.Marshal(map[string]any{
		"phone_number": phoneE164,
		"channel":      "sms",
	})
	log("%s Q6 正在向 %s 发送短信验证码…", email, phoneE164)
	resp, raw, err := s.do(ctx, http.MethodPost, authBase+"/api/accounts/add-phone/send",
		strings.NewReader(string(sendBody)), hdr)
	if err != nil {
		return fmt.Errorf("发送手机验证码失败: %w", err)
	}
	if resp.StatusCode != 200 {
		msg := snippet(raw)
		low := strings.ToLower(msg)
		if resp.StatusCode == 400 || resp.StatusCode == 422 ||
			strings.Contains(low, "fraud_guard") || strings.Contains(low, "phone_max_usage") ||
			strings.Contains(low, "voip") || strings.Contains(low, "unsupported") ||
			strings.Contains(low, "invalid_phone") {
			return fmt.Errorf("%w (HTTP %d): %s", ErrPhoneRejected, resp.StatusCode, msg)
		}
		return fmt.Errorf("发送手机验证码 HTTP %d: %s", resp.StatusCode, msg)
	}

	// 进入 phone-verification 页上下文
	verifyPage := authBase + "/phone-verification"
	_, _, _ = s.do(ctx, http.MethodGet, verifyPage, nil, map[string]string{
		"accept":  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"referer": addPhonePage,
	})

	// 轮询 smsbower 等待 6 位短信验证码（125 秒，避开 2 分钟 EARLY_CANCEL_DENIED 限制）
	log("%s Q6 短信已发送至 %s，正在轮询 smsbower 等待 6 位验证码（最长 125s）…", email, phoneE164)
	code := strings.TrimSpace(waitCode(ctx, 125*time.Second))
	if code == "" {
		return fmt.Errorf("%w: 等待短信验证码超时(125s)", ErrPhoneRejected)
	}

	// 提交 6 位验证码到 /api/accounts/phone-otp/validate
	log("%s Q6 收到短信验证码 %s，正在提交校验…", email, code)
	hdr2, err := s.authHdr(ctx, "verify_phone_otp", verifyPage, nil)
	if err != nil {
		return fmt.Errorf("生成 phone-otp/validate 请求头失败: %w", err)
	}
	valBody, _ := json.Marshal(map[string]string{"code": code})
	resp, raw, err = s.do(ctx, http.MethodPost, authBase+"/api/accounts/phone-otp/validate",
		strings.NewReader(string(valBody)), hdr2)
	if err != nil {
		return fmt.Errorf("提交手机验证码失败: %w", err)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("手机验证码校验 HTTP %d: %s", resp.StatusCode, snippet(raw))
	}
	return nil
}

// BindPhone 一步完成「OAuth 登录触发 add-phone -> 发送短信 -> 校验 6 位码」。
func BindPhone(ctx context.Context, s *Session, email, password, totpSecret, phoneE164 string, waitCode func(context.Context, time.Duration) string, logf func(string, ...any)) error {
	if err := EnterAddPhoneSession(ctx, s, email, password, totpSecret, logf); err != nil {
		return err
	}
	return SubmitAddPhone(ctx, s, email, phoneE164, waitCode, logf)
}
