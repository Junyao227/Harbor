package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chixi/harbor/internal/store"
)

func makeSignedTicket(t *testing.T, priv ed25519.PrivateKey, payload brokerTicket) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	b := base64.RawURLEncoding.EncodeToString(raw)
	sig := ed25519.Sign(priv, []byte(b))
	return b + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestAuthGateFullFlowAndOwnerBind(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	gate := &AuthGate{
		BrokerURL:     "https://auth.example.com",
		PublicKey:     pub,
		SessionSecret: []byte("unit-test-secret-0123456789"),
		AllowedUsers:  map[string]struct{}{},
		MinTrustLevel: 1,
		Store:         st,
		Now:           time.Now,
	}
	h := New(&Server{Store: st, Auth: gate})

	// 1. /api/health stays public
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://harbor.example.com/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health expected 200, got %d", rec.Code)
	}

	// 2. Unauthenticated browser request shows login landing page with /auth/login link
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://harbor.example.com/accounts", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/auth/login?next=%2Faccounts") {
		t.Fatalf("expected 200 login page containing /auth/login link, got %d", rec.Code)
	}

	// 3. Unauthenticated API returns 401 JSON
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://harbor.example.com/api/settings", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for api, got %d", rec.Code)
	}

	// 4. /auth/login sets state cookie and redirects to broker
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://harbor.example.com/auth/login?next=%2Faccounts", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("login expected 302, got %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Host != "auth.example.com" || loc.Path != "/login" {
		t.Fatalf("unexpected broker redirect: %q", rec.Header().Get("Location"))
	}
	state := loc.Query().Get("state")
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == authStateCookie {
			stateCookie = c
		}
	}
	if state == "" || stateCookie == nil {
		t.Fatal("missing state or state cookie")
	}

	// 5. Valid Ed25519 ticket logs in alice and binds alice as owner
	now := time.Now().Unix()
	ticket := makeSignedTicket(t, priv, brokerTicket{
		Sub: "1001", Username: "alice", Name: "Alice", TL: 1,
		Aud: "https://harbor.example.com", Iat: now, Exp: now + 60,
	})
	cbReq := httptest.NewRequest(http.MethodGet, "https://harbor.example.com/auth/callback?state="+url.QueryEscape(state)+"&ticket="+url.QueryEscape(ticket), nil)
	cbReq.AddCookie(stateCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, cbReq)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/accounts" {
		t.Fatalf("callback expected 302 /accounts, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	var sessCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == authSessionCookie {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}

	// 6. Authenticated /auth/verify & /auth/me succeed
	vReq := httptest.NewRequest(http.MethodGet, "https://harbor.example.com/auth/verify", nil)
	vReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, vReq)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Harbor-User") != "alice" {
		t.Fatalf("verify expected 200 alice, got %d %q", rec.Code, rec.Header().Get("X-Harbor-User"))
	}

	// 7. Second user bob is rejected with 403 because alice is bound as owner
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "https://harbor.example.com/auth/login", nil))
	loc2, _ := url.Parse(rec2.Header().Get("Location"))
	state2 := loc2.Query().Get("state")
	var sc2 *http.Cookie
	for _, c := range rec2.Result().Cookies() {
		if c.Name == authStateCookie {
			sc2 = c
		}
	}
	bobTicket := makeSignedTicket(t, priv, brokerTicket{
		Sub: "1002", Username: "bob", Name: "Bob", TL: 2,
		Aud: "https://harbor.example.com", Iat: now, Exp: now + 60,
	})
	bobReq := httptest.NewRequest(http.MethodGet, "https://harbor.example.com/auth/callback?state="+url.QueryEscape(state2)+"&ticket="+url.QueryEscape(bobTicket), nil)
	bobReq.AddCookie(sc2)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bobReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner bob, got %d", rec.Code)
	}

	// 8. Expired ticket is rejected
	expTicket := makeSignedTicket(t, priv, brokerTicket{
		Sub: "1001", Username: "alice", Name: "Alice", TL: 1,
		Aud: "https://harbor.example.com", Iat: now - 120, Exp: now - 10,
	})
	if _, err := gate.verifyTicket(expTicket, "https://harbor.example.com"); err == nil {
		t.Fatal("expected expired ticket error")
	}
}
