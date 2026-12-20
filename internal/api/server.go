// Package api 提供 HTTP 路由与处理函数。
package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/chixi/harbor/internal/config"
	"github.com/chixi/harbor/internal/events"
	"github.com/chixi/harbor/internal/mailbox"
	"github.com/chixi/harbor/internal/mfa"
	"github.com/chixi/harbor/internal/netx"
	"github.com/chixi/harbor/internal/pricing"
	"github.com/chixi/harbor/internal/runner"
	"github.com/chixi/harbor/internal/smsphone"
	"github.com/chixi/harbor/internal/store"
)

// Server 聚合依赖。
type Server struct {
	Store  *store.Store
	Cfg    *config.Config
	Log    *slog.Logger
	WebDir string
	WebFS  fs.FS
	Hub    *events.Hub
	Runner *runner.Runner

	Version   string
	Commit    string
	BuildTime string

	// Price 是带缓存的查价器，首次使用时创建
	Price *pricing.Client
	MFA   *mfa.Engine
	Auth  *AuthGate

	watchMu      sync.Mutex
	watchRunning bool
	watchState   SessionWatcherState

	priceWatchMu      sync.Mutex
	priceWatchRunning bool
	priceFailUntil    map[int64]int64
}

// New 构造路由。
func New(s *Server) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(middleware.RealIP)
	if s.Auth != nil {
		r.Use(s.Auth.Middleware)
		r.Get("/auth/login", s.Auth.HandleLogin)
		r.Get("/auth/callback", s.Auth.HandleCallback)
		r.Get("/auth/logout", s.Auth.HandleLogout)
		r.Post("/auth/logout", s.Auth.HandleLogout)
		r.Get("/auth/me", s.Auth.HandleMe)
		r.Get("/auth/verify", s.Auth.HandleVerify)
	} else {
		r.Get("/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "authenticated": true})
		})
	}

	r.Get("/api/health", s.handleHealth)
	r.Get("/api/version", s.handleVersion)
	r.Route("/api", func(api chi.Router) {
		api.Get("/settings", s.handleGetSettings)
		api.Put("/settings", s.handlePutSettings)

		api.Get("/events", s.handleEvents)
		api.Get("/events/history", s.handleEventHistory)
		api.Get("/balance", s.handleBalance)
		api.Get("/regions", s.handleRegions)
		api.Post("/run/start", s.handleRunStart)
		api.Post("/run/stop", s.handleRunStop)
		api.Post("/run/custom-check", s.handleCustomCheck)
		api.Get("/run/stat", s.handleRunStat)
		api.Get("/run/items", s.handleRunItems)

		api.Get("/accounts", s.handleListAccounts)
		api.Get("/accounts/stats", s.handleAccountStats)
		api.Get("/accounts/{id}/code", s.handleAccountCode)
		api.Get("/accounts/{id}/session", s.handleAccountSessionData)
		api.Post("/accounts/select", s.handleSelectAll)
		api.Post("/accounts/export", s.handleExport)
		api.Post("/accounts/price", s.handleAccountPrice)
		api.Post("/accounts/session", s.handleAccountSession)
		api.Get("/accounts/session-watcher", s.handleSessionWatcherStatus)
		api.Post("/accounts/session-watcher/run", s.handleSessionWatcherRunNow)
		api.Post("/accounts/session-watcher/retry-unrefreshed", s.handleSessionWatcherRetryUnrefreshed)
		api.Get("/accounts/watch-list", s.handleWatchAccounts)
		api.Post("/accounts/price-watch/run", s.handlePriceWatchRun)
		api.Get("/accounts/promo-country-stats", s.handlePromoCountryStats)
		api.Get("/promo/country-stats", s.handlePromoCountryStats)

		api.Post("/mfa/start", s.handleMFAStart)
		api.Get("/mfa/board", s.handleMFABoard)
		api.Get("/mfa/failed", s.handleMFAFailed)
		api.Post("/mfa/retry", s.handleMFARetry)
		api.Post("/phone/start", s.handlePhoneStart)
		api.Post("/phone/stop", s.handlePhoneStop)
		api.Get("/phone/country-stats", s.handlePhoneCountryStats)
		api.Post("/phone/country-stats/reset", s.handlePhoneCountryStatsReset)
		api.Post("/phone/provider-uncooldown", s.handlePhoneProviderUncooldown)
		api.Get("/smsbower/offers", s.handleSMSBowerOffers)
	})

	r.Handle("/*", s.static())
	return r
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"version": s.Version, "commit": s.Commit, "built": s.BuildTime,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// static 优先用磁盘目录，没有就退回内嵌产物。
func (s *Server) static() http.Handler {
	if s.WebDir != "" {
		files := http.FileServer(http.Dir(s.WebDir))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := filepath.Join(s.WebDir, filepath.Clean(r.URL.Path))
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				if strings.HasPrefix(filepath.ToSlash(r.URL.Path), "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(s.WebDir, "index.html"))
		})
	}
	if s.WebFS != nil {
		files := http.FileServer(http.FS(s.WebFS))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
			if clean != "" {
				if st, err := fs.Stat(s.WebFS, clean); err == nil && !st.IsDir() {
					// 带 hash 的静态资源可长缓存，免每次重下
					if strings.HasPrefix(clean, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
			// 前端路由回退；壳文件每次都校验，发版即生效
			data, err := fs.ReadFile(s.WebFS, "index.html")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(data)
		})
	}
	return http.NotFoundHandler()
}

type settingsView struct {
	APIKeyMasked            string  `json:"api_key_masked"`
	ProxyMasked             string  `json:"proxy_masked"`
	HasAPIKey               bool    `json:"has_api_key"`
	ProxyHost               string  `json:"proxy_host"`
	ProxyCount              int     `json:"proxy_count"`
	Region                  string  `json:"region"`
	Domain                  string  `json:"domain"`
	DefaultJobs             int     `json:"default_jobs"`
	DefaultWait             int     `json:"default_wait"`
	AddPassword             bool    `json:"add_password"`
	AddMFA                  bool    `json:"add_mfa"`
	AddPhone                bool    `json:"add_phone"`
	PhoneService            string  `json:"phone_service"`
	PhoneMinPrice           float64 `json:"phone_min_price"`
	PhoneMaxPrice           float64 `json:"phone_max_price"`
	PhoneCountry            string  `json:"phone_country"`
	AutoSessionCheck        bool    `json:"auto_session_check"`
	SessionCheckHours       float64 `json:"session_check_hours"`
	SessionWatchConcurrency int     `json:"session_watch_concurrency"`
	PriceWatchConcurrency   int     `json:"price_watch_concurrency"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsView{
		APIKeyMasked:            config.Mask(st.APIKey),
		ProxyMasked:             config.Mask(st.Proxy),
		HasAPIKey:               st.APIKey != "",
		ProxyHost:               netx.HostsOf(st.Proxy),
		ProxyCount:              len(netx.SplitProxies(st.Proxy)),
		Region:                  st.Region,
		Domain:                  st.Domain,
		DefaultJobs:             st.DefaultJobs,
		DefaultWait:             st.DefaultWait,
		AddPassword:             st.AddPassword,
		AddMFA:                  st.AddMFA,
		AddPhone:                st.AddPhone,
		PhoneService:            st.PhoneService,
		PhoneMinPrice:           st.PhoneMinPrice,
		PhoneMaxPrice:           st.PhoneMaxPrice,
		PhoneCountry:            st.PhoneCountry,
		AutoSessionCheck:        st.AutoSessionCheck,
		SessionCheckHours:       st.SessionCheckHours,
		SessionWatchConcurrency: st.SessionWatchConcurrency,
		PriceWatchConcurrency:   st.PriceWatchConcurrency,
	})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		APIKey                  string   `json:"api_key"`
		APIKeyUnset             bool     `json:"api_key_unset"`
		Proxy                   string   `json:"proxy"`
		Region                  string   `json:"region"`
		Domain                  string   `json:"domain"`
		DefaultJobs             int      `json:"default_jobs"`
		DefaultWait             int      `json:"default_wait"`
		AddPassword             *bool    `json:"add_password"`
		AddMFA                  *bool    `json:"add_mfa"`
		AddPhone                *bool    `json:"add_phone"`
		PhoneService            *string  `json:"phone_service"`
		PhoneMinPrice           *float64 `json:"phone_min_price"`
		PhoneMaxPrice           *float64 `json:"phone_max_price"`
		PhoneCountry            *string  `json:"phone_country"`
		AutoSessionCheck        *bool    `json:"auto_session_check"`
		SessionCheckHours       *float64 `json:"session_check_hours"`
		SessionWatchConcurrency *int     `json:"session_watch_concurrency"`
		PriceWatchConcurrency   *int     `json:"price_watch_concurrency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	cur, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	// 空串表示沿用旧值，避免脱敏值被覆盖。
	if in.APIKey != "" && !in.APIKeyUnset {
		cur.APIKey = in.APIKey
	}
	if in.Proxy != "" {
		if list := netx.SplitProxies(in.Proxy); len(list) > 0 {
			cur.Proxy = strings.Join(list, "\n")
		} else {
			cur.Proxy = in.Proxy
		}
	}
	if in.Region != "" {
		cur.Region = strings.ToUpper(in.Region)
	}
	// 地区变了就把代理串里的 region 段改过去（MULTI 模式下保留模板，按单号随机抽选）
	if cur.Region != "" && cur.Region != netx.MultiRandCode && cur.Proxy != "" {
		cur.Proxy = netx.WithRegion(cur.Proxy, cur.Region)
	}
	if in.Domain != "" {
		cur.Domain = in.Domain
	}
	if in.DefaultJobs > 0 {
		cur.DefaultJobs = in.DefaultJobs
	}
	if in.DefaultWait >= 0 {
		cur.DefaultWait = in.DefaultWait
	}
	if in.AddPassword != nil {
		cur.AddPassword = *in.AddPassword
	}
	if in.AddMFA != nil {
		cur.AddMFA = *in.AddMFA
	}
	if in.AddPhone != nil {
		cur.AddPhone = *in.AddPhone
	}
	if in.PhoneService != nil && strings.TrimSpace(*in.PhoneService) != "" {
		cur.PhoneService = strings.TrimSpace(*in.PhoneService)
	}
	if in.PhoneMinPrice != nil && *in.PhoneMinPrice >= 0 {
		cur.PhoneMinPrice = *in.PhoneMinPrice
	}
	if in.PhoneMaxPrice != nil && *in.PhoneMaxPrice > 0 {
		cur.PhoneMaxPrice = *in.PhoneMaxPrice
	}
	if in.AutoSessionCheck != nil {
		cur.AutoSessionCheck = *in.AutoSessionCheck
	}
	if in.SessionCheckHours != nil && *in.SessionCheckHours > 0 {
		cur.SessionCheckHours = *in.SessionCheckHours
	}
	if in.SessionWatchConcurrency != nil {
		v := *in.SessionWatchConcurrency
		if v < 1 {
			v = 1
		}
		if v > 1000 {
			v = 1000
		}
		cur.SessionWatchConcurrency = v
	}
	if in.PriceWatchConcurrency != nil {
		v := *in.PriceWatchConcurrency
		if v < 1 {
			v = 1
		}
		if v > 100 {
			v = 100
		}
		cur.PriceWatchConcurrency = v
	}
	if in.PhoneCountry != nil {
		cur.PhoneCountry = strings.TrimSpace(*in.PhoneCountry)
	}

	if err := s.Store.PutSettings(r.Context(), cur); err != nil {
		s.fail(w, err)
		return
	}
	// 出口变了，查价器也跟着换，避免用旧出口
	if s.Price != nil {
		s.Price.SetProxy(cur.Proxy)
	}
	// 同步落一份到配置文件，便于人工查看与备份。
	if s.Cfg != nil {
		_ = s.Cfg.Update(config.Snapshot{
			APIKey:      cur.APIKey,
			Proxy:       cur.Proxy,
			Domain:      cur.Domain,
			DefaultJobs: cur.DefaultJobs,
			DefaultWait: cur.DefaultWait,
			AddPassword: cur.AddPassword,
			AddMFA:      cur.AddMFA,
		})
	}
	s.handleGetSettings(w, r)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	s.Hub.Serve(w, r)
}

// handleEventHistory 给刷新后的页面补回最近日志。
func (s *Server) handleEventHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Hub.History())
}

func (s *Server) handleRunStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Count        int    `json:"count"`
		Threads      int    `json:"threads"`
		Delay        int    `json:"delay"`
		Domain       string `json:"domain"`
		CustomMails  string `json:"custom_mails"`
		AliasEnabled bool   `json:"alias_enabled"`
		SetPassword  *bool  `json:"set_password"`
		EnableMFA    *bool  `json:"enable_mfa"`
		AutoEnqueue  *bool  `json:"auto_enqueue"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	domain := firstNonEmpty(in.Domain, st.Domain)
	isCustom := strings.EqualFold(strings.TrimSpace(domain), "custom")

	if isCustom {
		if st.Proxy == "" {
			writeErr(w, http.StatusBadRequest, "还没填代理，先去设置页")
			return
		}
	} else {
		if st.APIKey == "" || st.Proxy == "" {
			writeErr(w, http.StatusBadRequest, "还没填 API Key 或代理，先去设置页")
			return
		}
	}

	var customEntries []mailbox.CustomEntry
	var skippedExisting int
	if isCustom {
		parsed := mailbox.ParseCustomList(in.CustomMails)
		if len(parsed) == 0 {
			writeErr(w, http.StatusBadRequest, "请先在自定义邮箱输入框中导入至少一条有效记录（格式：邮箱----取码链接）")
			return
		}
		existing, err := s.Store.AllAccountEmails(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		aliasCount := 0
		if in.AliasEnabled {
			aliasCount = 1
		}
		exp := mailbox.ExpandCustomEntries(parsed, aliasCount, existing)
		customEntries = exp.Expanded
		skippedExisting = exp.ExistingRemoved
		if len(customEntries) == 0 {
			writeErr(w, http.StatusBadRequest, "导入的自定义邮箱（含别名）均已在库中，无需重复开户")
			return
		}
		if s.Hub != nil {
			if in.AliasEnabled {
				s.Hub.Logf("自定义邮箱裂变已开启：原邮箱 %d + 别名 %d = 共 %d 条可用（跳过在库 %d）", exp.OrigAvailable, exp.AliasAvailable, len(customEntries), skippedExisting)
			} else if skippedExisting > 0 {
				s.Hub.Logf("自定义邮箱已自动跳过 %d 条在库账号，剩余 %d 条可用", skippedExisting, len(customEntries))
			}
		}
	}

	cfg := runner.Config{
		Count:       in.Count,
		Threads:     in.Threads,
		Delay:       time.Duration(in.Delay) * time.Second,
		Domain:      domain,
		CustomMails: customEntries,
		SetPassword: pickBool(in.SetPassword, st.AddPassword),
		EnableMFA:   pickBool(in.EnableMFA, st.AddMFA),
		AutoEnqueue: pickBool(in.AutoEnqueue, true),
		APIKey:      st.APIKey,
		Proxy:       st.Proxy,
		Region:      st.Region,
	}
	if isCustom {
		if cfg.Count < 1 || cfg.Count > len(customEntries) {
			cfg.Count = len(customEntries)
		}
	} else if cfg.Count < 1 {
		cfg.Count = 1
	}
	if s.MFA != nil {
		s.MFA.ResetPhoneStats()
	}
	if err := s.Runner.Start(cfg); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": cfg.Count, "skipped_existing": skippedExisting})
}

func (s *Server) handleCustomCheck(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CustomMails  string `json:"custom_mails"`
		AliasEnabled bool   `json:"alias_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	entries, dupCount, invalidCount := mailbox.ParseCustomListDetailed(in.CustomMails)
	existing, err := s.Store.AllAccountEmails(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	aliasCount := 0
	if in.AliasEnabled {
		aliasCount = 1
	}
	exp := mailbox.ExpandCustomEntries(entries, aliasCount, existing)
	lines := make([]string, 0, len(exp.KeptBase))
	for _, e := range exp.KeptBase {
		lines = append(lines, e.Email+"----"+e.URL)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"valid":            len(entries),
		"dup_removed":      dupCount,
		"existing_removed": exp.ExistingRemoved,
		"invalid_removed":  invalidCount,
		"orig_available":   exp.OrigAvailable,
		"alias_available":  exp.AliasAvailable,
		"remaining":        len(exp.Expanded),
		"base_remaining":   len(exp.KeptBase),
		"cleaned_text":     strings.Join(lines, "\n"),
	})
}

func (s *Server) handleRunStop(w http.ResponseWriter, r *http.Request) {
	s.Runner.Stop()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRunStat(w http.ResponseWriter, r *http.Request) {
	st := s.Runner.Stats()
	var pOK, pFail int
	var pRate float64
	var mfaRun bool
	if s.MFA != nil {
		pOK, pFail, pRate = s.MFA.PhoneStats()
		mfaRun = s.MFA.Running()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"running":     st.Running,
		"mfa_running": mfaRun,
		"total":       st.Total,
		"done":        st.Done,
		"in_flight":   st.InFlight,
		"remaining":   st.Remaining,
		"ok":          st.OK,
		"fail":        st.Fail,
		"rate":        st.Rate(),
		"phone_ok":    pOK,
		"phone_fail":  pFail,
		"phone_done":  pOK + pFail,
		"phone_rate":  pRate,
	})
}

func (s *Server) handleRunItems(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Runner.Items())
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func pickBool(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

func hostOf(proxy string) string {
	at := -1
	for i := len(proxy) - 1; i >= 0; i-- {
		if proxy[i] == '@' {
			at = i
			break
		}
	}
	if at >= 0 {
		return proxy[at+1:]
	}
	return proxy
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	s.Log.Error("api", "err", err)
	writeErr(w, http.StatusInternalServerError, err.Error())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// Ctx 便于测试注入超时。
func Ctx() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}

// handleSMSBowerOffers 查询 smsbower 指定服务（默认 dr）在价格区间（默认 0.03-0.09）内的有货国家列表。
func (s *Server) handleSMSBowerOffers(w http.ResponseWriter, r *http.Request) {
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if strings.TrimSpace(st.APIKey) == "" {
		writeErr(w, http.StatusBadRequest, "请先在设置页填写 smsbower API Key")
		return
	}
	q := r.URL.Query()
	svc := strings.TrimSpace(q.Get("service"))
	if svc == "" {
		svc = st.PhoneService
	}
	if svc == "" {
		svc = smsphone.DefaultService
	}
	minP := st.PhoneMinPrice
	maxP := st.PhoneMaxPrice
	if maxP <= 0 {
		minP, maxP = smsphone.DefaultMinPrice, smsphone.DefaultMaxPrice
	}
	if v := strings.TrimSpace(q.Get("min")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			minP = f
		}
	}
	if v := strings.TrimSpace(q.Get("max")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			maxP = f
		}
	}
	cl := smsphone.New(st.APIKey)
	offers, err := cl.ListOffers(r.Context(), svc, minP, maxP)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"service":   svc,
		"min_price": minP,
		"max_price": maxP,
		"total":     len(offers),
		"offers":    offers,
	})
}
