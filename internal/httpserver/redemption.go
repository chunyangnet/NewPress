package httpserver

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/commerce"
	"newpress.local/newpress/internal/progression"
	"newpress.local/newpress/internal/recognition"
	"newpress.local/newpress/internal/shop"
	"newpress.local/newpress/internal/virtualcurrency"
)

func (s *Server) registerRedemptionRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /admin/redemptions/{$}", s.redemptionAdminPage)
	mux.HandleFunc("GET /redeem/{$}", func(w http.ResponseWriter, r *http.Request) {
		data := s.baseViewFor(w, "兑换中心", "领取站内资产并查看个人兑换记录", "/redeem/")
		data.BodyClass = "is-redeem"
		data.ActiveNav = "account"
		data.Site.Robots = "noindex, nofollow, noarchive"
		data.Canonical = ""
		w.Header().Set("X-Robots-Tag", data.Site.Robots)
		w.Header().Add("Vary", "Cookie")
		s.render(w, http.StatusOK, "redeem", data)
	})
	for pattern, handle := range map[string]http.HandlerFunc{
		"GET /api/v1/admin/redemptions":               s.redemptionAdminList,
		"POST /api/v1/admin/redemptions":              s.redemptionIssue,
		"POST /api/v1/admin/redemptions/{id}/disable": s.redemptionDisable,
		"GET /api/v1/social/redemptions":              s.redemptionHistory,
		"POST /api/v1/social/redemptions":             s.redemptionClaim,
		"POST /api/v1/social/redemptions/preview":     s.redemptionPreview,
		"POST /api/v1/social/redemptions/{id}/retry":  s.redemptionRetry,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Add("Vary", "Cookie")
			if s.commerce == nil {
				s.redemptionError(w, r, commerce.ErrUnavailable)
				return
			}
			handle(w, r)
		})
	}
}
func (s *Server) redemptionAdminPage(w http.ResponseWriter, r *http.Request) {
	p, ro, ok := s.requireAdminPageCapability(w, r, auth.CapabilitySettingsManage)
	if !ok {
		return
	}
	data := s.baseViewFor(w, "兑换码", "发放站内资产并查看兑换记录", "/admin/redemptions/")
	data.IsAdmin = true
	data.BodyClass = "is-admin is-admin-redemptions"
	data.Admin = s.adminView("redemptions", p, ro)
	s.render(w, 200, "admin-redemptions", data)
}
func (s *Server) redemptionError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return
	}
	status, code, text := 503, "unconfirmed", "结果暂未确认，请查看记录或使用原兑换码重试。"
	switch {
	case errors.Is(err, commerce.ErrCodeUnavailable):
		status, code, text = 409, "unavailable", "兑换码无效、已过期、已停用或已领完。请核对后再试。"
	case errors.Is(err, commerce.ErrInvalid):
		status, code, text = 422, "invalid", "请核对资产、发放数量和有效期。"
	case errors.Is(err, commerce.ErrCodeBatch):
		status, code, text = 409, "batch_issued", "这批兑换码已生成。请先核对发放记录，遗失的码可停用后重新生成。"
	case errors.Is(err, commerce.ErrRedemptionCapacity):
		status, code, text = 409, "capacity", "站点发放记录已达容量上限，请联系管理员。"
	case errors.Is(err, commerce.ErrCodeAsset), errors.Is(err, virtualcurrency.ErrDisabled), errors.Is(err, virtualcurrency.ErrCurrencyNotFound), errors.Is(err, progression.ErrDisabled), errors.Is(err, recognition.ErrDisabled), errors.Is(err, shop.ErrDisabled), errors.Is(err, shop.ErrNotFound):
		status, code, text = 409, "asset_unavailable", "这项资产当前无法发放，请联系发码方。"
	case errors.Is(err, virtualcurrency.ErrBalanceLimit), errors.Is(err, progression.ErrLimit):
		status, code, text = 409, "limit", "领取后会超过账户上限，本次未占用兑换名额。"
	case errors.Is(err, progression.ErrMemberConflict), errors.Is(err, progression.ErrPending):
		status, code, text = 409, "membership_conflict", "当前会员方案或待处理订单与这张券冲突，原有会员权益已保留。"
	case errors.Is(err, recognition.ErrConflict):
		status, code, text = 409, "owned", "你的账户已拥有这项长期权益。"
	case errors.Is(err, shop.ErrStock), errors.Is(err, shop.ErrIneligible):
		status, code, text = 409, "coupon_limit", "当前账户不符合领券条件或优惠券名额已用完。"
	case errors.Is(err, progression.ErrIneligible):
		status, code, text = 403, "ineligible", "请使用正常状态的账户领取。"
	}
	s.writeAPIError(w, r, status, "redemption."+code, text, nil)
}
func (s *Server) redemptionWrite(w http.ResponseWriter, r *http.Request, admin bool) (auth.Principal, bool) {
	if _, ok := s.strictAPIQuery(w, r, nil); !ok {
		return auth.Principal{}, false
	}
	var p auth.Principal
	var ok bool
	if admin {
		p, ok = s.currencyAdminWrite(w, r)
	} else {
		p, ok = s.currencyPrincipal(w, r, true)
	}
	if !ok {
		return p, false
	}
	return p, s.currencyRate(w, r, "redemption:"+strconv.FormatBool(admin)+":"+stringIDCommerce(p.UserID), 20)
}
func (s *Server) redemptionJSON(w http.ResponseWriter, r *http.Request, user int64, value any) {
	writePrivateJSON(w, r, 200, value, nil, func() error {
		if user == 0 {
			return s.adminReadAccess(r, auth.CapabilitySettingsManage)
		}
		p, e := s.originalSessionPrincipal(r.Context(), r)
		if e != nil {
			return e
		}
		if p.UserID != user {
			return auth.ErrSessionNotFound
		}
		return nil
	}, func(err error) { s.redemptionError(w, r, err) })
}
func (s *Server) redemptionAdminList(w http.ResponseWriter, r *http.Request) {
	p, ro, ok := s.requireAdminJSONReadCapability(w, r, auth.CapabilitySettingsManage)
	if !ok {
		return
	}
	if ro || p.UserID <= 0 {
		s.redemptionError(w, r, auth.ErrSessionNotFound)
		return
	}
	q, ok := s.strictAPIQuery(w, r, map[string]bool{"page": true, "q": true, "status": true})
	if !ok {
		return
	}
	page := 1
	var err error
	if q.Has("page") {
		page, err = strconv.Atoi(q.Get("page"))
	}
	filter := strings.ToLower(strings.TrimSpace(q.Get("q")))
	status := q.Get("status")
	switch status {
	case "", "available", "exhausted", "expired", "disabled":
	default:
		s.redemptionError(w, r, commerce.ErrInvalid)
		return
	}
	if err != nil || page < 1 || page > 20000 || len(filter) > 240 {
		s.redemptionError(w, r, commerce.ErrInvalid)
		return
	}
	codes, history, err := s.commerce.RedemptionOverview(r.Context())
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	items := codes[:0]
	for _, c := range codes {
		if (status == "" || c.Status == status) && strings.Contains(strings.ToLower(c.Title+" "+c.Hint), filter) {
			items = append(items, c)
		}
	}
	const size = 30
	pages := max(1, (len(items)+size-1)/size)
	page = min(page, pages)
	start := (page - 1) * size
	options, err := s.commerce.RedemptionOptions(r.Context())
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, 0, map[string]any{"codes": items[start:min(start+size, len(items))], "total": len(items), "page": page, "pages": pages, "history": history, "options": options})
}
func (s *Server) redemptionIssue(w http.ResponseWriter, r *http.Request) {
	p, ok := s.redemptionWrite(w, r, true)
	if !ok {
		return
	}
	var in commerce.IssueCodesInput
	if !s.decodeCommerce(w, r, &in, 4096) {
		return
	}
	codes, err := s.commerce.IssueCodes(r.Context(), p.UserID, in)
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, 0, map[string]any{"codes": codes})
}
func (s *Server) redemptionDisable(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.redemptionWrite(w, r, true); !ok {
		return
	}
	if !s.decodeCommerce(w, r, &struct{}{}, 1024) {
		return
	}
	if err := s.commerce.DisableCode(r.Context(), r.PathValue("id")); err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, 0, map[string]bool{"disabled": true})
}
func (s *Server) redemptionHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.strictAPIQuery(w, r, nil); !ok {
		return
	}
	p, ok := s.currencyPrincipal(w, r, false)
	if !ok {
		return
	}
	records, err := s.commerce.RedemptionHistory(r.Context(), p.UserID)
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, p.UserID, map[string]any{"history": records})
}
func (s *Server) redemptionCodeInput(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	p, ok := s.redemptionWrite(w, r, false)
	if !ok {
		return 0, "", false
	}
	var in struct {
		Code string `json:"code"`
	}
	if !s.decodeCommerce(w, r, &in, 1024) {
		return 0, "", false
	}
	return p.UserID, in.Code, true
}
func (s *Server) redemptionPreview(w http.ResponseWriter, r *http.Request) {
	user, code, ok := s.redemptionCodeInput(w, r)
	if !ok {
		return
	}
	preview, err := s.commerce.PreviewCode(r.Context(), user, code)
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, user, preview)
}
func (s *Server) redemptionClaim(w http.ResponseWriter, r *http.Request) {
	user, code, ok := s.redemptionCodeInput(w, r)
	if !ok {
		return
	}
	receipt, replayed, err := s.commerce.RedeemCode(r.Context(), user, code)
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, user, map[string]any{"receipt": receipt, "replayed": replayed})
}

func (s *Server) redemptionRetry(w http.ResponseWriter, r *http.Request) {
	p, ok := s.redemptionWrite(w, r, false)
	if !ok {
		return
	}
	if !s.decodeCommerce(w, r, &struct{}{}, 1024) {
		return
	}
	receipt, replayed, err := s.commerce.RetryRedemption(r.Context(), p.UserID, r.PathValue("id"))
	if err != nil {
		s.redemptionError(w, r, err)
		return
	}
	s.redemptionJSON(w, r, p.UserID, map[string]any{"receipt": receipt, "replayed": replayed})
}
