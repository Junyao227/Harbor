package api

import "net/http"

// handlePromoCountryStats 返回按国家汇总的 Free 账号优惠资格计数与转化率。
func (s *Server) handlePromoCountryStats(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.PromoCountryStats(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
