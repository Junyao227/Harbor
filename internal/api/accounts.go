package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/chixi/harbor/internal/pricing"
)

type accountView struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Secret   string `json:"secret"`
	Name     string `json:"name"`
	IP       string `json:"ip"`
	MFAState string `json:"mfa_state"`
	Attempts int    `json:"attempts"`
	Error    string `json:"error"`
	Created  int64  `json:"created_at"`

	PriceCountry  string  `json:"price_country"`
	PriceCurrency string  `json:"price_currency"`
	PricePlus     float64 `json:"price_plus"`
	PricePro      float64 `json:"price_pro"`
	PriceAt       int64   `json:"price_at"`
	PromoState    string  `json:"promo_state"`
	PromoLabel    string  `json:"promo_label"`
	PlanType      string  `json:"plan_type"`
	SessionAt     int64   `json:"session_at"`
	HasToken      bool    `json:"has_token"`
	Phone         string  `json:"phone"`
	PhoneCountry  string  `json:"phone_country"`
	PhoneState    string  `json:"phone_state"`
	Deleted       bool    `json:"deleted"`
}

func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	kind := kindOf(r)
	promo := r.URL.Query().Get("promo")
	sortBy := r.URL.Query().Get("sort")
	sortDir := r.URL.Query().Get("dir")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	q := r.URL.Query().Get("q")

	rows, total, err := s.Store.ListAccountsSorted(r.Context(), kind, promo, sortBy, sortDir, page, size, q)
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

	out := make([]accountView, 0, len(rows))
	for _, a := range rows {
		out = append(out, accountView{
			ID: a.ID, Email: a.Email, Password: a.Password, Secret: a.TotpSecret,
			Name: a.Name, IP: a.IP, MFAState: a.MFAState, Attempts: a.Attempts,
			Error: a.Error, Created: a.CreatedAt,
			PriceCountry: a.PriceCountry, PriceCurrency: a.PriceCurrency,
			PricePlus: a.PricePlus, PricePro: a.PricePro, PriceAt: a.PriceAt,
			PromoState: a.PromoState, PromoLabel: a.PromoLabel, PlanType: a.PlanType,
			SessionAt: a.SessionAt, HasToken: a.Token != "" || a.SessionAt > 0, Phone: a.Phone, PhoneCountry: a.PhoneCountry, PhoneState: a.PhoneState, Deleted: a.Deleted,
		})
	}
	pages := (total + size - 1) / size
	writeJSON(w, http.StatusOK, map[string]any{
		"items": out, "total": total, "page": page, "size": size, "pages": pages,
	})
}

func (s *Server) handleSelectAll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind  string `json:"kind"`
		Promo string `json:"promo"`
		Q     string `json:"q"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	ids, err := s.Store.AllIDsFiltered(r.Context(), in.Kind, in.Promo, in.Q)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids, "total": len(ids)})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind  string  `json:"kind"`
		Promo string  `json:"promo"`
		IDs   []int64 `json:"ids"`
		All   bool    `json:"all"`
		Q     string  `json:"q"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	kind := in.Kind
	if kind == "" {
		kind = "plain"
	}
	ids := in.IDs
	if in.All || len(ids) == 0 {
		var err error
		ids, err = s.Store.AllIDsFiltered(r.Context(), kind, in.Promo, in.Q)
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	lines, err := s.Store.ExportLines(r.Context(), kind, ids)
	if err != nil {
		s.fail(w, err)
		return
	}
	name := "accounts-" + kind
	if kind == "promo" && strings.TrimSpace(in.Promo) != "" {
		name = "accounts-promo-" + strings.TrimSpace(in.Promo)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.txt"`, name))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
}

func (s *Server) handleAccountStats(w http.ResponseWriter, r *http.Request) {
	normal, err := s.Store.CountKind(r.Context(), "normal")
	if err != nil {
		s.fail(w, err)
		return
	}
	noMFA, err := s.Store.CountKind(r.Context(), "no_mfa")
	if err != nil {
		s.fail(w, err)
		return
	}
	noPhone, err := s.Store.CountKind(r.Context(), "no_phone")
	if err != nil {
		s.fail(w, err)
		return
	}
	noBoth, err := s.Store.CountKind(r.Context(), "no_both")
	if err != nil {
		s.fail(w, err)
		return
	}
	deleted, err := s.Store.CountKind(r.Context(), "deleted")
	if err != nil {
		s.fail(w, err)
		return
	}
	promoTotal, err := s.Store.CountKind(r.Context(), "promo")
	if err != nil {
		s.fail(w, err)
		return
	}
	promoCounts, _ := s.Store.CountPromoByState(r.Context())
	mfa, err := s.Store.CountKind(r.Context(), "mfa")
	if err != nil {
		s.fail(w, err)
		return
	}
	plain, err := s.Store.CountKind(r.Context(), "plain")
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"normal":       normal,
		"no_mfa":       noMFA,
		"no_phone":     noPhone,
		"no_both":      noBoth,
		"promo":        promoTotal,
		"promo_counts": promoCounts,
		"deleted":      deleted,
		"mfa":          mfa,
		"plain":        plain,
	})
}

func kindOf(r *http.Request) string {
	switch r.URL.Query().Get("kind") {
	case "normal", "no_mfa", "no_phone", "no_both", "promo", "deleted", "mfa", "plain":
		return r.URL.Query().Get("kind")
	default:
		return "normal"
	}
}

// handleAccountSessionData 返回单个账号的 AT (accessToken) 与完整 session JSON，供前端一键复制。
func (s *Server) handleAccountSessionData(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的账号 ID")
		return
	}
	acc, err := s.Store.GetAccount(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "账号不存在")
		return
	}
	sessRaw, sessAt, _ := s.Store.AccountSession(r.Context(), id)
	at, _ := pricing.ExtractTokenAndAccountID(sessRaw, acc.Token)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"email":      acc.Email,
		"at":         at,
		"session":    strings.TrimSpace(sessRaw),
		"session_at": sessAt,
	})
}
