package httpserver

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/waf"
)

type wafAdminView struct{ StateJSON string }

func (s *Server) registerWAFRoutes(mux routeRegistrar) {
	mux.HandleFunc("GET /admin/waf/{$}", s.adminWAF)
	mux.HandleFunc("GET /admin/plugins/waf/{$}", s.adminWAF)
	mux.HandleFunc("GET /api/v1/admin/plugins/waf/status", s.wafStatus)
	mux.HandleFunc("PUT /api/v1/admin/plugins/waf/settings", s.wafSave)
	mux.HandleFunc("POST /api/v1/admin/plugins/waf/simulate", s.wafSimulate)
	mux.HandleFunc("GET /api/v1/admin/plugins/waf/export", s.wafExport)
	mux.HandleFunc("POST /api/v1/admin/plugins/waf/geo/lookup", s.wafGeoLookup)
}

func (s *Server) wafGeoLookup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminJSONWrite(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return
	}
	var body struct {
		IP             string `json:"ip"`
		ExpectedUserID int64  `json:"expected_user_id"`
	}
	if _, ok = s.decodeStrictAPIJSONLimit(w, r, &body, 4096, "4 KiB"); !ok || !s.pluginIdentity(w, r, p, body.ExpectedUserID) {
		return
	}
	result, err := s.waf.LookupGeography(r.Context(), body.IP)
	if err != nil {
		s.wafError(w, r, err)
		return
	}
	s.wafJSON(w, r, result)
}

func (s *Server) wafProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		// Public asset delivery and liveness do not enter the application firewall.
		if path == "/health/live" || path == "/health/ready" || strings.HasPrefix(path, "/core-assets/") || strings.HasPrefix(path, "/theme-assets/") {
			next.ServeHTTP(w, r)
			return
		}
		// Verified administrators must be able to publish code and recover a bad
		// policy. A caller-supplied cookie/header alone never grants this exemption.
		if strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/api/v1/admin/") {
			if p, ok := s.currentAdmin(r); ok && p.Can(auth.CapabilityAdminAccess) {
				next.ServeHTTP(w, r)
				return
			}
		}
		result := s.waf.Inspect(r, s.clientIPs.string(r))
		if result.Action != "block" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		status := http.StatusForbidden
		if result.RuleID == "rate" {
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "60")
		}
		if strings.HasPrefix(path, "/api/") || strings.Contains(r.Header.Get("Accept"), "application/json") {
			s.writeAPIError(w, r, status, "waf.blocked", "此请求被站点安全策略拦截，请联系管理员并提供请求编号", nil)
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("请求被安全策略拦截。\n如为正常访问，请联系站点管理员。\n请求编号：" + r.Header.Get("X-Request-ID")))
		}
	})
}

func (s *Server) wafError(w http.ResponseWriter, r *http.Request, err error) {
	if s.settingsWriteAccessError(w, r, err) {
		return
	}
	status, code, message := 400, "waf.invalid", err.Error()
	if errors.Is(err, waf.ErrConflict) {
		status, code = 409, "waf.conflict"
	}
	if errors.Is(err, plugin.ErrInactive) {
		status, code, message = 409, "waf.inactive", "WAF 插件未安装或安装状态已变化"
	}
	s.writeAPIError(w, r, status, code, message, nil)
}

func (s *Server) adminWAF(w http.ResponseWriter, r *http.Request) {
	p, readOnly, ok := s.requireAdminPageCapability(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return
	}
	if _, ok = s.strictAPIQuery(w, r, map[string]bool{}); !ok {
		return
	}
	state := waf.Status{Settings: waf.Defaults(), Rules: waf.Rules(), Events: []waf.Event{}, Buckets: []waf.Bucket{}, MaxEvents: waf.MaxEvents, Now: time.Now()}
	if !readOnly {
		var err error
		state, err = s.waf.Status(r.Context())
		if err != nil {
			if errors.Is(err, plugin.ErrInactive) {
				s.renderError(w, 404, "请先在插件管理中安装 WAF 安全防护插件")
			} else {
				s.renderError(w, http.StatusServiceUnavailable, "WAF 配置读取失败，防护暂未启动。请检查插件 data/settings.json 文件后重试。")
			}
			return
		}
	}
	data := s.baseViewFor(w, "WAF 安全防护", "监控站点请求，管理防护策略与访问规则。", "/admin/waf/")
	data.IsAdmin, data.BodyClass = true, "is-admin is-admin-waf"
	data.Admin = s.adminView("waf", p, readOnly)
	data.Admin.DetailTitle = "WAF 安全防护"
	b, _ := json.Marshal(state)
	data.WAF = wafAdminView{string(b)}
	if _, ok = s.recheckAdminRead(w, r, auth.CapabilityPluginsManage); !ok {
		return
	}
	s.render(w, 200, "admin-waf", data)
}

func (s *Server) wafRead(w http.ResponseWriter, r *http.Request) (waf.Status, bool) {
	_, preview, ok := s.requireAdminJSONReadCapability(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return waf.Status{}, false
	}
	if preview {
		s.writeAPIError(w, r, 403, "waf.authentication", "请登录后查看防护数据", nil)
		return waf.Status{}, false
	}
	state, err := s.waf.Status(r.Context())
	if err != nil {
		s.wafError(w, r, err)
		return state, false
	}
	return state, true
}

func (s *Server) wafJSON(w http.ResponseWriter, r *http.Request, value any) {
	writePrivateJSON(w, r, 200, value, nil, func() error { return s.adminReadAccess(r, auth.CapabilityPluginsManage) }, func(err error) { s.privateReadAuthError(w, r, err) })
}

func (s *Server) wafStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.strictAPIQuery(w, r, map[string]bool{}); !ok {
		return
	}
	if state, ok := s.wafRead(w, r); ok {
		s.wafJSON(w, r, state)
	}
}

func (s *Server) wafSave(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminJSONWrite(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return
	}
	var body struct {
		Settings       waf.Settings `json:"settings"`
		ExpectedUserID int64        `json:"expected_user_id"`
	}
	if _, ok = s.decodeStrictAPIJSONLimit(w, r, &body, 256<<10, "256 KiB"); !ok || !s.pluginIdentity(w, r, p, body.ExpectedUserID) {
		return
	}
	r = r.WithContext(s.settingsWriteContext(r, auth.CapabilityPluginsManage, p.CSRFToken))
	settings, err := s.waf.Save(r.Context(), body.Settings)
	if err != nil {
		s.wafError(w, r, err)
		return
	}
	s.writeSettingsJSON(w, r, 200, map[string]any{"ok": true, "settings": settings})
}

func (s *Server) wafSimulate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminJSONWrite(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return
	}
	var body struct {
		Settings       waf.Settings `json:"settings"`
		Input          waf.Input    `json:"input"`
		ExpectedUserID int64        `json:"expected_user_id"`
	}
	if _, ok = s.decodeStrictAPIJSONLimit(w, r, &body, 256<<10, "256 KiB"); !ok || !s.pluginIdentity(w, r, p, body.ExpectedUserID) {
		return
	}
	if _, err := s.waf.Status(r.Context()); err != nil {
		s.wafError(w, r, err)
		return
	}
	if err := waf.Validate(body.Settings); err != nil {
		s.wafError(w, r, err)
		return
	}
	address, err := netip.ParseAddr(body.Input.IP)
	if err != nil || address.Zone() != "" {
		s.writeAPIError(w, r, http.StatusBadRequest, "waf.input", "请输入有效的模拟来源 IP（IPv4 或 IPv6）", nil)
		return
	}
	body.Input.IP = address.Unmap().String()
	if len(body.Input.Body) > body.Settings.BodyLimitKiB<<10 {
		body.Input.Boundary = "文本请求体超出配置的检查上限"
	}
	s.wafJSON(w, r, waf.Evaluate(body.Settings, body.Input, time.Now()))
}

func (s *Server) wafExport(w http.ResponseWriter, r *http.Request) {
	query, ok := s.strictAPIQuery(w, r, map[string]bool{"action": true, "q": true, "country": true, "severity": true, "rule": true, "method": true, "path": true, "hour": true, "since": true, "until": true})
	if !ok {
		return
	}
	state, ok := s.wafRead(w, r)
	if !ok {
		return
	}
	if query.Get("action") != "" && query.Get("action") != "block" && query.Get("action") != "log" || len(query.Get("q")) > 200 {
		s.writeAPIError(w, r, 400, "waf.query", "筛选参数无效", nil)
		return
	}
	filter, err := waf.ParseEventFilter(query)
	if err != nil {
		s.writeAPIError(w, r, 400, "waf.query", "图表筛选参数无效", nil)
		return
	}
	var buffer bytes.Buffer
	buffer.WriteString("\xef\xbb\xbf")
	csvWriter := csv.NewWriter(&buffer)
	_ = csvWriter.Write([]string{"时间 (UTC)", "事件 ID", "来源 IP", "方法", "路径", "规则", "处理动作", "请求编号", "地区代码", "定位状态", "国家置信度评分", "一致来源数", "有效来源数"})
	safe := func(v string) string {
		if strings.HasPrefix(v, "=") || strings.HasPrefix(v, "+") || strings.HasPrefix(v, "-") || strings.HasPrefix(v, "@") || strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\r") {
			return "'" + v
		}
		return v
	}
	for i := len(state.Events) - 1; i >= 0; i-- {
		e := state.Events[i]
		if !filter.Matches(e) {
			continue
		}
		if query.Get("action") != "" && e.Action != query.Get("action") {
			continue
		}
		if q := strings.ToLower(query.Get("q")); q != "" && !strings.Contains(strings.ToLower(e.IP+" "+e.Path+" "+e.RuleName+" "+e.RequestID), q) {
			continue
		}
		geo := state.Geography[e.IP]
		score := ""
		if geo.Responded > 0 {
			score = strconv.Itoa(geo.Score)
		}
		_ = csvWriter.Write([]string{e.Time.UTC().Format(time.RFC3339), strconv.FormatUint(e.ID, 10), safe(e.IP), safe(e.Method), safe(e.Path), safe(e.RuleName), e.Action, safe(e.RequestID), e.CountryCode, geo.Status, score, strconv.Itoa(geo.Agreement), strconv.Itoa(geo.Responded)})
	}
	csvWriter.Flush()
	access := func() error { return s.adminReadAccess(r, auth.CapabilityPluginsManage) }
	if err := access(); err != nil {
		s.privateReadAuthError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="newpress-waf-events.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	output := privateResponse(w, r, access)
	output.WriteHeader(200)
	if _, err := output.Write(buffer.Bytes()); err != nil {
		panic(http.ErrAbortHandler)
	}
}
