package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/chixi/harbor/internal/flow"
	"github.com/chixi/harbor/internal/mfa"
	"github.com/chixi/harbor/internal/smsphone"
	"github.com/chixi/harbor/internal/store"
)

// handleAccountCode 现算某个账号的 6 位动态码。
func (s *Server) handleAccountCode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "id 不合法")
		return
	}
	acc, err := s.Store.GetAccount(r.Context(), id)
	if err == store.ErrNotFound {
		writeErr(w, http.StatusNotFound, "账号不存在")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if acc.TotpSecret == "" {
		writeErr(w, http.StatusBadRequest, "这个账号还没绑双因子")
		return
	}
	code, err := totpCode(acc.TotpSecret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "密钥无法解析")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":  code,
		"left":  secondsLeft(),
		"email": acc.Email,
	})
}

// totpCode / secondsLeft 由 flow 与时间推出，测试可替换。
var (
	totpCode    = func(secret string) (string, error) { return flow.TOTPCode(secret) }
	secondsLeft = func() int { return 30 - int(time.Now().Unix()%30) }
)

// handleMFAStart 投递异步任务。
func (s *Server) handleMFAStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs   []int64 `json:"ids"`
		All   bool    `json:"all"`
		Proxy string  `json:"proxy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	ids := in.IDs
	if in.All || len(ids) == 0 {
		var err error
		ids, err = s.Store.PendingMFAIDs(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	proxy := in.Proxy
	if proxy == "" {
		if st, err := s.Store.GetSettings(r.Context()); err == nil {
			proxy = st.Proxy
		}
	}
	n, err := s.MFA.Start(r.Context(), ids, proxy)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": n})
}

func (s *Server) handleMFABoard(w http.ResponseWriter, r *http.Request) {
	rows := s.MFA.Board()
	out := make([]mfa.BoardRow, 0, 16)
	for q := mfa.Q1; q <= mfa.Q6; q++ {
		out = append(out, rows[q]...)
	}
	pOK, pFail, pRate := s.MFA.PhoneStats()
	pQueued, pOKList, pFailList := s.MFA.PhoneLists()
	writeJSON(w, http.StatusOK, map[string]any{
		"running":         s.MFA.Running(),
		"rows":            out,
		"phone_ok":        pOK,
		"phone_fail":      pFail,
		"phone_rate":      pRate,
		"phone_queued":    pQueued,
		"phone_ok_list":   pOKList,
		"phone_fail_list": pFailList,
	})
}

// handlePhoneStart 批量接码：确保开启 add_phone 并按指定并发数把选中（或全部未接码）账号投递进 Q6。
func (s *Server) handlePhoneStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs         []int64 `json:"ids"`
		All         bool    `json:"all"`
		Concurrency int     `json:"concurrency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if in.Concurrency <= 0 {
		in.Concurrency = 5
	}
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if !st.AddPhone {
		st.AddPhone = true
		_ = s.Store.PutSettings(r.Context(), st)
	}
	ids := in.IDs
	if in.All || len(ids) == 0 {
		ids, err = s.Store.PendingPhoneIDs(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": 0})
		return
	}
	n, err := s.MFA.StartWithConcurrency(r.Context(), ids, st.Proxy, in.Concurrency)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": n})
}

// handlePhoneStop 立即停止正在运行的异步接码队列。
func (s *Server) handlePhoneStop(w http.ResponseWriter, r *http.Request) {
	if s.MFA != nil {
		s.MFA.Stop()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePhoneCountryStats(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListPhoneCountryStats(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	// 用 getPricesV3 把每个用过的国家下的全部卡商（含未使用卡商）合并进来
	if len(list) > 0 {
		if st, err := s.Store.GetSettings(r.Context()); err == nil && st.APIKey != "" {
			svc := st.PhoneService
			if svc == "" {
				svc = smsphone.DefaultService
			}
			cl := smsphone.New(st.APIKey)
			if v3Map, err := cl.LoadProvidersV3(r.Context(), svc); err == nil {
				for i := range list {
					cid := list[i].CountryID
					usedMap := make(map[string]store.PhoneProviderStat, len(list[i].Providers))
					for _, p := range list[i].Providers {
						usedMap[p.ProviderID] = p
					}
					merged := make([]store.PhoneProviderStat, 0, len(v3Map[cid])+len(usedMap))
					seen := make(map[string]struct{}, len(v3Map[cid]))
					for _, po := range v3Map[cid] {
						seen[po.ProviderID] = struct{}{}
						if existing, ok := usedMap[po.ProviderID]; ok {
							existing.Price = po.Price
							existing.Stock = po.Count
							merged = append(merged, existing)
						} else {
							merged = append(merged, store.PhoneProviderStat{
								CountryID:  cid,
								ProviderID: po.ProviderID,
								Price:      po.Price,
								Stock:      po.Count,
								Used:       false,
							})
						}
					}
					for pid, existing := range usedMap {
						if _, ok := seen[pid]; !ok {
							merged = append(merged, existing)
						}
					}
					list[i].Providers = merged
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": list})
}

func (s *Server) handlePhoneCountryStatsReset(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.ResetPhoneCountryStats(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePhoneProviderUncooldown(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CountryID  string `json:"country_id"`
		ProviderID string `json:"provider_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.CountryID == "" || in.ProviderID == "" {
		writeErr(w, http.StatusBadRequest, "缺少 country_id 或 provider_id")
		return
	}
	if err := s.Store.ClearProviderCooldown(r.Context(), in.CountryID, in.ProviderID); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMFAFailed(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.FailedMFA(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleMFARetry(w http.ResponseWriter, r *http.Request) {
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
		list, err := s.Store.FailedMFA(r.Context())
		if err != nil {
			s.fail(w, err)
			return
		}
		for _, f := range list {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": 0})
		return
	}
	// 失败的要先清状态才好重投。
	for _, id := range ids {
		_ = s.Store.SetMFAState(r.Context(), id, "none", "")
	}
	n, err := s.MFA.Start(r.Context(), ids, "")
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "queued": n})
}
