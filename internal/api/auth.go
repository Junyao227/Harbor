package api

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/chixi/harbor/internal/store"
)

const (
	// DefaultAuthBrokerURL 是默认的 Linux.do 统一认证中心地址。
	DefaultAuthBrokerURL = "https://auth.chixiaotao.cn"
	// DefaultAuthPublicKeyB64 是认证中心签发 Ed25519 登录票据对应的公钥（32 字节 raw base64，公开安全）。
	DefaultAuthPublicKeyB64 = "CQxdKEKiEm0bMvLz7PTklGB96ti3KFJGxjZlypvhYls="

	authSessionCookie = "harbor_session"
	authStateCookie   = "harbor_oauth_state"
	authSessionTTL    = 7 * 24 * time.Hour
	authStateTTL      = 10 * time.Minute
	metaAuthOwner     = "auth_owner"
	metaAuthSecret    = "auth_session_secret"
)

// AuthGate 实现基于统一认证中心（Linux.do OAuth2 + Ed25519 票据）的全站无密码登录门禁。
type AuthGate struct {
	BrokerURL     string
	PublicURL     string
	PublicKey     ed25519.PublicKey
	SessionSecret []byte
	AllowedUsers  map[string]struct{}
	AllowAnyUser  bool
	MinTrustLevel int
	Store         *store.Store
	Now           func() time.Time
}

type brokerTicket struct {
	Sub      string `json:"sub"`
	Username string `json:"username"`
	Name     string `json:"name"`
	TL       int    `json:"tl"`
	Aud      string `json:"aud"`
	Iat      int64  `json:"iat"`
	Exp      int64  `json:"exp"`
}

type sessionClaims struct {
	Sub      string `json:"sub"`
	Username string `json:"username"`
	Name     string `json:"name"`
	TL       int    `json:"tl"`
	Exp      int64  `json:"exp"`
}

// NewAuthGateFromEnv 从环境变量与 SQLite meta 构造认证门禁。
// 默认启用；若设置 HARBOR_AUTH_DISABLED=1/true 则返回 nil（关闭门禁，便于本地调试）。
func NewAuthGateFromEnv(st *store.Store) (*AuthGate, error) {
	dis := strings.ToLower(strings.TrimSpace(os.Getenv("HARBOR_AUTH_DISABLED")))
	if dis == "1" || dis == "true" || dis == "yes" {
		return nil, nil
	}

	broker := strings.TrimRight(strings.TrimSpace(os.Getenv("HARBOR_AUTH_BROKER_URL")), "/")
	if broker == "" {
		broker = DefaultAuthBrokerURL
	}
	pubB64 := strings.TrimSpace(os.Getenv("HARBOR_AUTH_PUBLIC_KEY"))
	if pubB64 == "" {
		pubB64 = DefaultAuthPublicKeyB64
	}
	pubBytes, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid HARBOR_AUTH_PUBLIC_KEY")
	}

	secretStr := strings.TrimSpace(os.Getenv("HARBOR_AUTH_SECRET"))
	if secretStr == "" && st != nil {
		rnd := randomHex(32)
		if persisted, err := st.SetMetaIfAbsent(context.Background(), metaAuthSecret, rnd); err == nil && persisted != "" {
			secretStr = persisted
		} else {
			secretStr = rnd
		}
	}
	if secretStr == "" {
		secretStr = randomHex(32)
	}

	allowed := map[string]struct{}{}
	allowAny := false
	for _, part := range strings.Split(os.Getenv("HARBOR_ALLOWED_USERS"), ",") {
		u := strings.ToLower(strings.TrimSpace(part))
		if u == "" {
			continue
		}
		if u == "*" {
			allowAny = true
			continue
		}
		allowed[u] = struct{}{}
	}

	return &AuthGate{
		BrokerURL:     broker,
		PublicURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("HARBOR_PUBLIC_URL")), "/"),
		PublicKey:     ed25519.PublicKey(pubBytes),
		SessionSecret: []byte(secretStr),
		AllowedUsers:  allowed,
		AllowAnyUser:  allowAny,
		MinTrustLevel: 1,
		Store:         st,
		Now:           time.Now,
	}, nil
}

func (a *AuthGate) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *AuthGate) requestOrigin(r *http.Request) string {
	if a.PublicURL != "" {
		return a.PublicURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if xf := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); xf == "https" || xf == "http" {
		scheme = xf
	}
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a *AuthGate) signSession(c sessionClaims) (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, a.SessionSecret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func (a *AuthGate) verifySession(token string) (*sessionClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, false
	}
	mac := hmac.New(sha256.New, a.SessionSecret)
	mac.Write([]byte(parts[0]))
	wantSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(wantSig, gotSig) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	var c sessionClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, false
	}
	if c.Username == "" || c.Exp < a.now().Unix() {
		return nil, false
	}
	return &c, true
}

func (a *AuthGate) currentSession(r *http.Request) (*sessionClaims, bool) {
	ck, err := r.Cookie(authSessionCookie)
	if err != nil || ck.Value == "" {
		return nil, false
	}
	return a.verifySession(ck.Value)
}

func (a *AuthGate) verifyTicket(ticket string, expectedOrigin string) (*brokerTicket, error) {
	parts := strings.Split(strings.TrimSpace(ticket), ".")
	if len(parts) != 2 {
		return nil, errors.New("登录票据格式错误")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("登录票据签名无效")
	}
	if !ed25519.Verify(a.PublicKey, []byte(parts[0]), sig) {
		return nil, errors.New("登录票据验签失败")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("登录票据解码失败")
	}
	var t brokerTicket
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, errors.New("登录票据内容损坏")
	}
	now := a.now().Unix()
	if t.Exp < now {
		return nil, errors.New("登录票据已过期，请重试")
	}
	if t.Username == "" || t.Sub == "" {
		return nil, errors.New("登录票据缺少用户信息")
	}
	if a.MinTrustLevel > 0 && t.TL < a.MinTrustLevel {
		return nil, fmt.Errorf("Linux.do 信任等级不足（当前 %d 级，需至少 %d 级）", t.TL, a.MinTrustLevel)
	}
	if expectedOrigin != "" && t.Aud != "" && !strings.EqualFold(strings.TrimRight(t.Aud, "/"), strings.TrimRight(expectedOrigin, "/")) {
		return nil, errors.New("登录票据目标站点不匹配")
	}
	return &t, nil
}

func (a *AuthGate) checkOrBindOwner(ctx context.Context, username string) (owner string, allowed bool, err error) {
	low := strings.ToLower(strings.TrimSpace(username))
	if low == "" {
		return "", false, errors.New("empty username")
	}
	if a.AllowAnyUser {
		return "", true, nil
	}
	if _, ok := a.AllowedUsers[low]; ok {
		if a.Store != nil {
			owner, _ = a.Store.GetMeta(ctx, metaAuthOwner)
		}
		return owner, true, nil
	}
	// 若管理员显式配置了 HARBOR_ALLOWED_USERS 白名单，则严格按白名单放行。
	if len(a.AllowedUsers) > 0 {
		if a.Store != nil {
			owner, _ = a.Store.GetMeta(ctx, metaAuthOwner)
		}
		return owner, false, nil
	}
	// 未配置白名单时启用「首次登录自动绑定站长」，防止他人误登自己的后台。
	if a.Store != nil {
		bound, err := a.Store.SetMetaIfAbsent(ctx, metaAuthOwner, low)
		if err != nil {
			return "", false, err
		}
		return bound, strings.EqualFold(bound, low), nil
	}
	return low, true, nil
}

// Middleware 拦截未登录请求：浏览器页面展示登录首页（点击按钮再跳转 Linux.do OAuth），API 返回 401。
func (a *AuthGate) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api/health" ||
			p == "/auth/login" ||
			p == "/auth/callback" ||
			p == "/auth/logout" ||
			p == "/auth/verify" ||
			p == "/auth/me" ||
			p == "/logo-160.png" ||
			p == "/logo-80.png" ||
			p == "/favicon.ico" {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := a.currentSession(r); ok {
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "/api/") {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":     "unauthorized",
				"login_url": "/",
			})
			return
		}
		loginHref := "/auth/login"
		if p != "" && p != "/" && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
			nextPath := p
			if r.URL.RawQuery != "" {
				nextPath += "?" + r.URL.RawQuery
			}
			loginHref = "/auth/login?next=" + url.QueryEscape(nextPath)
		}
		writeAuthLoginPageHTML(w, loginHref, a.MinTrustLevel)
	})
}

// HandleLogin 发起到统一认证中心的 Linux.do OAuth 登录跳转。
func (a *AuthGate) HandleLogin(w http.ResponseWriter, r *http.Request) {
	state := randomHex(16)
	nextPath := strings.TrimSpace(r.URL.Query().Get("next"))
	if !strings.HasPrefix(nextPath, "/") || strings.HasPrefix(nextPath, "//") {
		nextPath = "/"
	}
	cookieVal := state + "|" + base64.RawURLEncoding.EncodeToString([]byte(nextPath))
	http.SetCookie(w, &http.Cookie{
		Name:     authStateCookie,
		Value:    cookieVal,
		Path:     "/auth",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(authStateTTL.Seconds()),
	})

	origin := a.requestOrigin(r)
	q := url.Values{}
	q.Set("return_url", origin+"/auth/callback")
	q.Set("state", state)
	http.Redirect(w, r, a.BrokerURL+"/login?"+q.Encode(), http.StatusFound)
}

// HandleCallback 接收统一认证中心回跳的 Ed25519 票据，验签后签发本地会话 Cookie。
func (a *AuthGate) HandleCallback(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	ck, err := r.Cookie(authStateCookie)
	if err != nil || ck.Value == "" {
		writeAuthErrorHTML(w, http.StatusBadRequest, "登录状态已失效", "缺少 OAuth state Cookie，请重新发起登录。")
		return
	}
	parts := strings.SplitN(ck.Value, "|", 2)
	if len(parts) == 0 || parts[0] == "" || !hmac.Equal([]byte(parts[0]), []byte(state)) {
		writeAuthErrorHTML(w, http.StatusBadRequest, "登录校验失败", "OAuth state 不匹配，请重新发起登录。")
		return
	}
	nextPath := "/"
	if len(parts) == 2 {
		if dec, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			s := string(dec)
			if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
				nextPath = s
			}
		}
	}
	// 清除一次性 state Cookie
	http.SetCookie(w, &http.Cookie{
		Name:     authStateCookie,
		Value:    "",
		Path:     "/auth",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	t, err := a.verifyTicket(ticket, a.requestOrigin(r))
	if err != nil {
		writeAuthErrorHTML(w, http.StatusForbidden, "登录票据无效", err.Error())
		return
	}

	owner, ok, err := a.checkOrBindOwner(r.Context(), t.Username)
	if err != nil {
		writeAuthErrorHTML(w, http.StatusInternalServerError, "认证校验异常", err.Error())
		return
	}
	if !ok {
		msg := fmt.Sprintf("当前 Harbor 实例已绑定管理员 @%s，账号 @%s 不在允许名单内。如需授权多人访问，请在服务器环境变量中设置 HARBOR_ALLOWED_USERS。", owner, t.Username)
		writeAuthErrorHTML(w, http.StatusForbidden, "无权访问此实例", msg)
		return
	}

	sessToken, err := a.signSession(sessionClaims{
		Sub:      t.Sub,
		Username: t.Username,
		Name:     t.Name,
		TL:       t.TL,
		Exp:      a.now().Add(authSessionTTL).Unix(),
	})
	if err != nil {
		writeAuthErrorHTML(w, http.StatusInternalServerError, "签发会话失败", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authSessionCookie,
		Value:    sessToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(authSessionTTL.Seconds()),
	})
	http.Redirect(w, r, nextPath, http.StatusFound)
}

// HandleLogout 清除登录 Cookie 并跳回登录入口。
func (a *AuthGate) HandleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authSessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	if r.Method == http.MethodPost {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "login_url": "/"})
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// HandleMe 返回当前登录用户信息，供前端展示用户名与退出按钮。
func (a *AuthGate) HandleMe(w http.ResponseWriter, r *http.Request) {
	c, ok := a.currentSession(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"enabled":       true,
			"authenticated": false,
			"login_url":     "/auth/login",
		})
		return
	}
	owner := ""
	if a.Store != nil {
		owner, _ = a.Store.GetMeta(r.Context(), metaAuthOwner)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":       true,
		"authenticated": true,
		"sub":           c.Sub,
		"username":      c.Username,
		"name":          c.Name,
		"trust_level":   c.TL,
		"owner":         owner,
	})
}

// HandleVerify 供 Nginx auth_request 校验 /api/oauth/* 等边车接口登录态。
func (a *AuthGate) HandleVerify(w http.ResponseWriter, r *http.Request) {
	c, ok := a.currentSession(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("X-Harbor-User", c.Username)
	w.WriteHeader(http.StatusOK)
}

func writeAuthLoginPageHTML(w http.ResponseWriter, loginHref string, minTL int) {
	if minTL < 1 {
		minTL = 1
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>登录 - 恶小梦 · Harbor</title>
<link rel="icon" href="/favicon.ico" />
<style>
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "PingFang SC", "Microsoft YaHei", sans-serif;
    background: radial-gradient(circle at 20%% 15%%, rgba(236, 72, 153, 0.14), transparent 45%%),
                radial-gradient(circle at 80%% 85%%, rgba(139, 92, 246, 0.16), transparent 45%%),
                #0d0f14;
    color: #f1f5f9;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
  }
  .card {
    width: 100%%;
    max-width: 420px;
    background: rgba(24, 27, 36, 0.92);
    border: 1px solid rgba(255, 255, 255, 0.08);
    border-radius: 18px;
    padding: 36px 30px 30px;
    text-align: center;
    box-shadow: 0 24px 64px rgba(0, 0, 0, 0.55);
    backdrop-filter: blur(12px);
  }
  .logo {
    width: 72px;
    height: 72px;
    border-radius: 18px;
    object-fit: cover;
    margin: 0 auto 16px;
    display: block;
    box-shadow: 0 8px 24px rgba(236, 72, 153, 0.28);
  }
  h1 {
    margin: 0 0 6px;
    font-size: 22px;
    font-weight: 700;
    letter-spacing: 0.4px;
  }
  .sub {
    margin: 0 0 26px;
    font-size: 13px;
    color: #94a3b8;
  }
  .btn {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 10px;
    width: 100%%;
    padding: 13px 18px;
    border-radius: 12px;
    background: linear-gradient(135deg, #ec4899, #8b5cf6);
    color: #fff;
    font-size: 15px;
    font-weight: 600;
    text-decoration: none;
    transition: transform .15s ease, filter .15s ease, box-shadow .15s ease;
    box-shadow: 0 8px 22px rgba(236, 72, 153, 0.32);
  }
  .btn:hover {
    filter: brightness(1.08);
    transform: translateY(-1px);
  }
  .btn:active {
    transform: translateY(0);
  }
  .hint {
    margin: 20px 0 0;
    font-size: 12px;
    line-height: 1.6;
    color: #94a3b8;
  }
  .badge {
    display: inline-block;
    margin-top: 10px;
    padding: 3px 10px;
    border-radius: 999px;
    font-size: 11px;
    color: #cbd5e1;
    background: rgba(255, 255, 255, 0.06);
    border: 1px solid rgba(255, 255, 255, 0.08);
  }
</style>
</head>
<body>
  <div class="card">
    <img class="logo" src="/logo-160.png" alt="恶小梦" />
    <h1>恶小梦 · Harbor</h1>
    <p class="sub">暴龙兽商户开户平台 · 仅支持 LINUX DO OAuth 授权登录</p>
    <a class="btn" href="%s">
      <span>使用 LINUX DO 授权登录</span>
    </a>
    <p class="hint">点击按钮后将跳转至 LINUX DO Connect 完成身份验证</p>
    <span class="badge">准入要求：LINUX DO %d 级及以上（含青春版 %d 级）</span>
  </div>
</body>
</html>`, html.EscapeString(loginHref), minTL, minTL)
}

func writeAuthErrorHTML(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>%s - Harbor</title>
<style>
  body { margin:0; font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif; background:#0f1117; color:#e5e7eb; display:flex; align-items:center; justify-content:center; min-height:100vh; }
  .card { max-width:460px; width:90%%; background:#181b24; border:1px solid #2b3040; border-radius:14px; padding:28px 24px; box-shadow:0 12px 36px rgba(0,0,0,.45); }
  h1 { margin:0 0 12px; font-size:20px; color:#f87171; }
  p { margin:0 0 18px; line-height:1.65; color:#cbd5e1; font-size:14px; }
  a.btn { display:inline-block; padding:8px 16px; border-radius:8px; background:#2563eb; color:#fff; text-decoration:none; font-size:14px; }
</style>
</head>
<body>
  <div class="card">
    <h1>%s</h1>
    <p>%s</p>
    <a class="btn" href="/auth/login">重新使用 Linux.do 登录</a>
  </div>
</body>
</html>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(detail))
}
