package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chixi/harbor/internal/flow"
	"github.com/chixi/harbor/internal/netx"
	"github.com/chixi/harbor/internal/store"
)

// WatchRecord 记录最近一次巡检或查价事件，便于页面直观展示。
type WatchRecord struct {
	At       int64   `json:"at"`
	Email    string  `json:"email"`
	Action   string  `json:"action"`
	OK       bool    `json:"ok"`
	Country  string  `json:"country,omitempty"`
	Currency string  `json:"currency,omitempty"`
	Plus     float64 `json:"plus,omitempty"`
	Detail   string  `json:"detail,omitempty"`
}

// SessionWatcherState 记录后台定时会话巡检的运行状态。
type SessionWatcherState struct {
	Enabled                 bool                  `json:"enabled"`
	IntervalHours           float64               `json:"interval_hours"`
	SessionWatchConcurrency int                   `json:"session_watch_concurrency"`
	PriceWatchConcurrency   int                   `json:"price_watch_concurrency"`
	Running                 bool                  `json:"running"`
	LastTickAt              int64                 `json:"last_tick_at"`
	CheckedTotal            int                   `json:"checked_total"`
	RefreshedOK             int                   `json:"refreshed_ok"`
	DeletedFound            int                   `json:"deleted_found"`
	PricedOK                int                   `json:"priced_ok"`
	FailedTotal             int                   `json:"failed_total"`
	Overview                store.SessionOverview `json:"overview"`
	RecentSessions          []WatchRecord         `json:"recent_sessions"`
	RecentPrices            []WatchRecord         `json:"recent_prices"`
}

// StartPriceWatcher 启动后台独立的自动查优惠价循环：
// 只要存在已绑 2FA、未删除且尚未查过真实优惠资格（price_at=0）的账号，即按设置的「查价并发」持续自动补查；
// 单号临时失败（网络/401）在内存中短退避 10 分钟，避免死循环。
func (s *Server) StartPriceWatcher(ctx context.Context) {
	if s.Store == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(8 * time.Second):
		}
		for {
			more := s.runPriceWatchBatch(ctx)
			wait := 30 * time.Second
			if more {
				wait = 2 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

func (s *Server) runPriceWatchBatch(ctx context.Context) (hasMore bool) {
	s.priceWatchMu.Lock()
	if s.priceWatchRunning {
		s.priceWatchMu.Unlock()
		return false
	}
	if s.priceFailUntil == nil {
		s.priceFailUntil = make(map[int64]int64)
	}
	s.priceWatchRunning = true
	s.priceWatchMu.Unlock()

	defer func() {
		s.priceWatchMu.Lock()
		s.priceWatchRunning = false
		s.priceWatchMu.Unlock()
	}()

	st, err := s.Store.GetSettings(ctx)
	if err != nil || !st.AutoSessionCheck {
		return false
	}
	conc := st.PriceWatchConcurrency
	if conc < 1 {
		conc = 10
	}
	if conc > 100 {
		conc = 100
	}
	batchLimit := conc * 2
	if batchLimit < 20 {
		batchLimit = 20
	}
	if batchLimit > 100 {
		batchLimit = 100
	}

	cutoff := time.Now().Unix() - 86400 // 仅查未查过（price_at=0）或已超过 24 小时的账号
	rows, err := s.Store.DuePriceAccounts(ctx, cutoff, batchLimit)
	if err != nil || len(rows) == 0 {
		return false
	}

	nowTs := time.Now().Unix()
	var todo []store.Account
	s.priceWatchMu.Lock()
	for _, a := range rows {
		if until, ok := s.priceFailUntil[a.ID]; ok && until > nowTs {
			continue
		}
		todo = append(todo, a)
	}
	s.priceWatchMu.Unlock()

	if len(todo) == 0 {
		return false
	}

	var okCnt, failCnt int64
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for _, acc := range todo {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(a store.Account) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			promo, perr := s.checkPriceOne(ctx, a.ID)
			if perr == nil {
				if promo.State == "skipped_paid" {
					return
				}
				atomic.AddInt64(&okCnt, 1)
				s.watchMu.Lock()
				s.watchState.PricedOK++
				s.watchMu.Unlock()
				s.pushPriceRec(WatchRecord{Email: a.Email, Action: promo.Label, OK: true, Country: promo.Country, Currency: promo.Currency, Plus: promo.PlusAmount})
			} else {
				atomic.AddInt64(&failCnt, 1)
				if promo.State == "banned" {
					s.watchMu.Lock()
					s.watchState.DeletedFound++
					s.watchMu.Unlock()
				}
				s.priceWatchMu.Lock()
				s.priceFailUntil[a.ID] = time.Now().Unix() + 1200 // 401/失败退避 20 分钟
				s.priceWatchMu.Unlock()
				s.pushPriceRec(WatchRecord{Email: a.Email, Action: promo.Label, OK: false, Country: promo.Country, Detail: perr.Error()})
			}
		}(acc)
	}
	wg.Wait()
	s.logWatch("[自动查价] 后台批次完成（并发 %d）：成功 %d · 失败 %d", conc, okCnt, failCnt)
	return len(todo) >= conc
}

// StartSessionWatcher 启动后台定时会话检查循环：
// 每个账号按设置页配置的间隔（默认 6 小时）独立计时，到期后检查会话有效性；
// 失效/未刷新则自动重登并刷新会话，命中已删除自动归入「已删除」页，刷新成功后自动查优惠价。
func (s *Server) StartSessionWatcher(ctx context.Context) {
	if s.Store == nil {
		return
	}
	go func() {
		// 启动后稍等 5 秒再首次巡检
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}

		for {
			more := s.runSessionWatchBatch(ctx)
			wait := 45 * time.Second
			if more {
				// 还有待巡检账号时快速续跑下一批，不干等 45 秒
				wait = 1 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}()
}

func (s *Server) logWatch(f string, a ...any) {
	if s.Hub != nil {
		s.Hub.Logf(f, a...)
	}
}

func (s *Server) pushSessionRec(rec WatchRecord) {
	rec.At = time.Now().Unix()
	s.watchMu.Lock()
	s.watchState.RecentSessions = append([]WatchRecord{rec}, s.watchState.RecentSessions...)
	if len(s.watchState.RecentSessions) > 80 {
		s.watchState.RecentSessions = s.watchState.RecentSessions[:80]
	}
	s.watchMu.Unlock()
}

func (s *Server) pushPriceRec(rec WatchRecord) {
	rec.At = time.Now().Unix()
	s.watchMu.Lock()
	s.watchState.RecentPrices = append([]WatchRecord{rec}, s.watchState.RecentPrices...)
	if len(s.watchState.RecentPrices) > 80 {
		s.watchState.RecentPrices = s.watchState.RecentPrices[:80]
	}
	s.watchMu.Unlock()
}

func (s *Server) runSessionWatchBatch(ctx context.Context) (hasMore bool) {
	s.watchMu.Lock()
	if s.watchRunning {
		s.watchMu.Unlock()
		return false
	}
	s.watchRunning = true
	s.watchState.Running = true
	s.watchState.LastTickAt = time.Now().Unix()
	s.watchMu.Unlock()

	defer func() {
		s.watchMu.Lock()
		s.watchRunning = false
		s.watchState.Running = false
		s.watchMu.Unlock()
	}()

	st, err := s.Store.GetSettings(ctx)
	if err != nil {
		return false
	}
	hours := st.SessionCheckHours
	if hours <= 0 {
		hours = 6
	}
	s.watchMu.Lock()
	s.watchState.Enabled = st.AutoSessionCheck
	s.watchState.IntervalHours = hours
	s.watchMu.Unlock()

	if !st.AutoSessionCheck {
		return false
	}

	conc := st.SessionWatchConcurrency
	if conc < 1 {
		conc = 5
	}
	if conc > 1000 {
		conc = 1000
	}
	batchLimit := conc * 2
	if batchLimit < 6 {
		batchLimit = 6
	}
	if batchLimit > 2000 {
		batchLimit = 2000
	}

	cutoff := time.Now().Unix() - int64(hours*3600)
	due, err := s.Store.DueSessionCheckAccounts(ctx, cutoff, batchLimit)
	if err != nil || len(due) == 0 {
		return false
	}

	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for _, acc := range due {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(a store.Account) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			s.checkOneAccountSession(ctx, a, st)
		}(acc)
	}
	wg.Wait()
	return len(due) >= batchLimit
}

func (s *Server) checkOneAccountSession(ctx context.Context, acc store.Account, st store.Settings) {
	nowTs := time.Now().Unix()
	intervalSec := int64(st.SessionCheckHours * 3600)
	if intervalSec <= 0 {
		intervalSec = 6 * 3600
	}
	failedRefresh := false
	defer func() {
		ts := time.Now().Unix()
		if failedRefresh && intervalSec > 1200 {
			// 刷新失败退避 20 分钟（1200s）
			ts = ts - intervalSec + 1200
		}
		_ = s.Store.TouchSessionChecked(ctx, acc.ID, ts)
		s.watchMu.Lock()
		s.watchState.CheckedTotal++
		s.watchMu.Unlock()
	}()

	// 1. 若已有会话和 token，先探测是否仍然有效（使用新鲜轮换出口，避免旧 sid 过期导致假阴性）
	sessionValid := false
	if acc.SessionAt > 0 && acc.Token != "" {
		proxy := acc.Proxy
		if st.Proxy != "" {
			region := netx.RegionOf(acc.Proxy)
			if region == "" || region == netx.RandCode {
				region = st.Region
			}
			proxy = netx.WithRegion(netx.Rotate(st.Proxy), region)
		}
		if sess, err := flow.New(ctx, proxy); err == nil {
			sessionValid = flow.ProbeSession(ctx, sess, acc.Token)
			sess.Close()
		}
	}

	if sessionValid {
		s.pushSessionRec(WatchRecord{Email: acc.Email, Action: "会话有效", OK: true, Detail: "无需重登"})
		// 会话仍有效：仅对 free（或未识别）、未确认无优惠（promo_state<>none）的账号，且未查过或距上次查价超过 24 小时才补查真实优惠资格
		if (acc.PlanType == "" || strings.EqualFold(acc.PlanType, "free")) && !strings.EqualFold(strings.TrimSpace(acc.PromoState), "none") && (acc.PriceAt == 0 || nowTs-acc.PriceAt >= 86400) {
			promo, perr := s.checkPriceOne(ctx, acc.ID)
			if perr == nil && promo.State != "skipped_paid" {
				s.watchMu.Lock()
				s.watchState.PricedOK++
				s.watchMu.Unlock()
				s.pushPriceRec(WatchRecord{Email: acc.Email, Action: promo.Label, OK: true, Country: promo.Country, Currency: promo.Currency, Plus: promo.PlusAmount})
				s.logWatch("[定时巡检] %s 会话有效，优惠资格：%s（%s）", acc.Email, promo.Label, promo.Country)
			} else if promo.State == "banned" {
				s.watchMu.Lock()
				s.watchState.DeletedFound++
				s.watchMu.Unlock()
				s.pushPriceRec(WatchRecord{Email: acc.Email, Action: "封禁/已删除", OK: false, Country: promo.Country, Detail: promo.Error})
			}
		}
		return
	}

	// 2. 会话未刷新或已失效：自动重新登录并刷新会话
	s.logWatch("[定时巡检] %s 会话未刷新或已失效，开始自动重登刷新…", acc.Email)
	res := s.refreshSession(ctx, acc.ID)
	if !res.OK {
		if store.IsAccountDeletedMsg(res.Error) {
			s.watchMu.Lock()
			s.watchState.DeletedFound++
			s.watchMu.Unlock()
			s.pushSessionRec(WatchRecord{Email: acc.Email, Action: "已删除归类", OK: false, Detail: "账号已删除/停用"})
			s.logWatch("[定时巡检] %s 账号已删除/停用，已自动移入「已删除」页", acc.Email)
			return
		}
		failedRefresh = true
		s.watchMu.Lock()
		s.watchState.FailedTotal++
		s.watchMu.Unlock()
		s.pushSessionRec(WatchRecord{Email: acc.Email, Action: "刷新失败", OK: false, Detail: res.Error})
		s.logWatch("[定时巡检] %s 自动刷新会话失败（20 分钟后重试）：%s", acc.Email, res.Error)
		return
	}

	s.watchMu.Lock()
	s.watchState.RefreshedOK++
	s.watchMu.Unlock()
	country := ""
	if res.Summary != nil {
		country = res.Summary.Country
	}
	s.pushSessionRec(WatchRecord{Email: acc.Email, Action: "重登刷新成功", OK: true, Country: country})

	// 3. 刷新会话成功后自动执行真实优惠资格查询（跳过已确认无优惠账号）
	if strings.EqualFold(strings.TrimSpace(acc.PromoState), "none") && acc.PriceAt > 0 {
		return
	}
	promo, perr := s.checkPriceOne(ctx, acc.ID)
	if perr == nil {
		if promo.State != "skipped_paid" {
			s.watchMu.Lock()
			s.watchState.PricedOK++
			s.watchMu.Unlock()
			s.pushPriceRec(WatchRecord{Email: acc.Email, Action: promo.Label, OK: true, Country: promo.Country, Currency: promo.Currency, Plus: promo.PlusAmount})
			s.logWatch("[定时巡检] %s 会话刷新成功，优惠资格：%s（%s）", acc.Email, promo.Label, promo.Country)
		}
	} else {
		if promo.State == "banned" {
			s.watchMu.Lock()
			s.watchState.DeletedFound++
			s.watchMu.Unlock()
		}
		s.pushPriceRec(WatchRecord{Email: acc.Email, Action: "查优惠失败", OK: false, Country: promo.Country, Detail: perr.Error()})
		s.logWatch("[定时巡检] %s 会话刷新成功，但查优惠资格失败：%v", acc.Email, perr)
	}
}

func (s *Server) handleSessionWatcherStatus(w http.ResponseWriter, r *http.Request) {
	st, _ := s.Store.GetSettings(r.Context())
	hours := st.SessionCheckHours
	if hours <= 0 {
		hours = 6
	}
	cutoff := time.Now().Unix() - int64(hours*3600)
	ov, _ := s.Store.GetSessionOverview(r.Context(), cutoff)

	s.watchMu.Lock()
	snap := s.watchState
	snap.RecentSessions = make([]WatchRecord, len(s.watchState.RecentSessions))
	copy(snap.RecentSessions, s.watchState.RecentSessions)
	snap.RecentPrices = make([]WatchRecord, len(s.watchState.RecentPrices))
	copy(snap.RecentPrices, s.watchState.RecentPrices)
	s.watchMu.Unlock()

	snap.Enabled = st.AutoSessionCheck
	snap.IntervalHours = hours
	snap.SessionWatchConcurrency = st.SessionWatchConcurrency
	snap.PriceWatchConcurrency = st.PriceWatchConcurrency
	snap.Overview = ov
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSessionWatcherRunNow(w http.ResponseWriter, r *http.Request) {
	go s.runSessionWatchBatch(context.Background())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSessionWatcherRetryUnrefreshed(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.ResetUnrefreshedSessionChecks(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if n > 0 {
		s.logWatch("[定时巡检] 已重置 %d 个未刷新账号的冷却时间，立即开始重检…", n)
		go s.runSessionWatchBatch(context.Background())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "reset": n})
}

func (s *Server) handleWatchAccounts(w http.ResponseWriter, r *http.Request) {
	st, _ := s.Store.GetSettings(r.Context())
	hours := st.SessionCheckHours
	if hours <= 0 {
		hours = 6
	}
	cutoff := time.Now().Unix() - int64(hours*3600)
	filter := r.URL.Query().Get("filter")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	q := r.URL.Query().Get("q")

	rows, total, err := s.Store.ListWatchAccounts(r.Context(), filter, cutoff, page, size, q)
	if err != nil {
		s.fail(w, err)
		return
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	if page < 1 {
		page = 1
	}

	type watchRow struct {
		ID               int64   `json:"id"`
		Email            string  `json:"email"`
		Has2FA           bool    `json:"has_2fa"`
		Phone            string  `json:"phone"`
		PhoneCountry     string  `json:"phone_country"`
		MFAState         string  `json:"mfa_state"`
		Error            string  `json:"error"`
		SessionAt        int64   `json:"session_at"`
		SessionCheckedAt int64   `json:"session_checked_at"`
		NextCheckAt      int64   `json:"next_check_at"`
		PriceCountry     string  `json:"price_country"`
		PriceCurrency    string  `json:"price_currency"`
		PricePlus        float64 `json:"price_plus"`
		PricePro         float64 `json:"price_pro"`
		PriceAt          int64   `json:"price_at"`
		PromoState       string  `json:"promo_state"`
		PromoLabel       string  `json:"promo_label"`
	}
	intervalSec := int64(hours * 3600)
	out := make([]watchRow, 0, len(rows))
	for _, a := range rows {
		base := a.SessionCheckedAt
		if a.SessionAt > base {
			base = a.SessionAt
		}
		nextAt := int64(0)
		if base > 0 {
			nextAt = base + intervalSec
		}
		out = append(out, watchRow{
			ID: a.ID, Email: a.Email, Has2FA: a.TotpSecret != "",
			Phone: a.Phone, PhoneCountry: a.PhoneCountry, MFAState: a.MFAState, Error: a.Error,
			SessionAt: a.SessionAt, SessionCheckedAt: a.SessionCheckedAt, NextCheckAt: nextAt,
			PriceCountry: a.PriceCountry, PriceCurrency: a.PriceCurrency,
			PricePlus: a.PricePlus, PricePro: a.PricePro, PriceAt: a.PriceAt,
			PromoState: a.PromoState, PromoLabel: a.PromoLabel,
		})
	}
	pages := (total + size - 1) / size
	writeJSON(w, http.StatusOK, map[string]any{
		"items": out, "total": total, "page": page, "size": size, "pages": pages,
	})
}

func (s *Server) handlePriceWatchRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs   []int64 `json:"ids"`
		Limit int     `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	st, _ := s.Store.GetSettings(r.Context())
	conc := st.PriceWatchConcurrency
	if conc < 1 {
		conc = 10
	}
	if conc > 100 {
		conc = 100
	}
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = conc * 3
		if in.Limit < 30 {
			in.Limit = 30
		}
		if in.Limit > 200 {
			in.Limit = 200
		}
	}
	ids := in.IDs
	if len(ids) == 0 {
		rows, _, err := s.Store.ListWatchAccounts(r.Context(), "unpriced", 0, 1, in.Limit, "")
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, a := range rows {
			ids = append(ids, a.ID)
		}
	}
	var okCnt, failCnt int64
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(accID int64) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			acc, err := s.Store.GetAccount(r.Context(), accID)
			if err != nil || acc.Deleted || acc.TotpSecret == "" {
				return
			}
			if acc.PlanType != "" && !strings.EqualFold(acc.PlanType, "free") {
				return
			}
			promo, perr := s.checkPriceOne(r.Context(), accID)
			if perr == nil {
				if promo.State == "skipped_paid" {
					return
				}
				atomic.AddInt64(&okCnt, 1)
				s.watchMu.Lock()
				s.watchState.PricedOK++
				s.watchMu.Unlock()
				s.pushPriceRec(WatchRecord{Email: acc.Email, Action: promo.Label, OK: true, Country: promo.Country, Currency: promo.Currency, Plus: promo.PlusAmount})
			} else {
				atomic.AddInt64(&failCnt, 1)
				if promo.State == "banned" {
					s.watchMu.Lock()
					s.watchState.DeletedFound++
					s.watchMu.Unlock()
				}
				s.pushPriceRec(WatchRecord{Email: acc.Email, Action: promo.Label, OK: false, Country: promo.Country, Detail: perr.Error()})
			}
		}(id)
	}
	wg.Wait()
	s.logWatch("[自动查价] 批量查价完成（并发 %d）：成功 %d · 失败 %d", conc, okCnt, failCnt)
	writeJSON(w, http.StatusOK, map[string]any{"ok": okCnt, "failed": failCnt, "total": len(ids), "concurrency": conc, "msg": fmt.Sprintf("并发 %d · 成功 %d / 失败 %d", conc, okCnt, failCnt)})
}
