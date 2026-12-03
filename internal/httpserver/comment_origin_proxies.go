package httpserver

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/commentorigin"
)

// These additional hosts belong to the comment plugin. They must not grant
// credential-free admin preview or change authentication and rate-limit policy.
func (s *Server) commentOriginResolverFor(value string) (clientIPResolver, error) {
	prefixes, err := commentorigin.ParseTrustedProxies(value)
	if err != nil {
		return clientIPResolver{}, err
	}
	resolver := newClientIPResolver(s.clientIPs.trustedProxyCIDRs, s.clientIPs.cdnProxies...)
	for _, prefix := range prefixes {
		if resolver.provider(prefix.Addr()) != "" {
			return clientIPResolver{}, errors.New("该地址属于已配置的 CDN，请使用对应 CDN 来源验证，不能作为普通代理添加")
		}
		if !resolver.trusted(prefix.Addr()) {
			resolver.trustedProxyCIDRs = append(resolver.trustedProxyCIDRs, prefix)
		}
	}
	return resolver, nil
}

func (s *Server) commentOriginResolver() (clientIPResolver, error) {
	if s.commentOrigin == nil {
		return s.clientIPs, nil
	}
	settings, err := s.commentOrigin.Settings()
	if err != nil {
		return clientIPResolver{}, err
	}
	return s.commentOriginResolverFor(settings.TrustedProxies)
}

type originProxyCheck struct {
	InputProxies   string             `json:"input_proxies"`
	SuggestedProxy string             `json:"suggested_proxy"`
	Diagnostic     clientIPDiagnostic `json:"diagnostic"`
}

func (s *Server) checkCommentOriginProxy(r *http.Request, value string) (originProxyCheck, error) {
	view := originProxyCheck{InputProxies: value}
	resolver, err := s.commentOriginResolverFor(value)
	if err != nil {
		return view, err
	}
	result := resolver.resolve(r)
	// Suggest only the nearest untrusted private host seen across the current
	// trusted suffix. Never harvest arbitrary addresses from the left of XFF.
	if result.Reliable && (result.Source == "tcp" || result.Source == "xff") &&
		(result.Address.IsPrivate() || result.Address.IsLoopback()) {
		candidate := result.Address.String()
		trial := strings.TrimSpace(value) + "\n" + candidate
		if _, err := s.commentOriginResolverFor(trial); err != nil {
			return view, err
		}
		view.SuggestedProxy = candidate
		resolver.trustedProxyCIDRs = append(resolver.trustedProxyCIDRs, netip.PrefixFrom(result.Address, result.Address.BitLen()))
		result = resolver.resolve(r)
	}
	view.Diagnostic = s.describeClientIP(result, true, resolver)
	if result.Issue == "all_hops_trusted" || result.Issue == "missing_forwarded_chain" {
		view.Diagnostic.Detail = "转发链中没有访客地址，当前无法自动恢复。请更新并重新加载 NewPress 内置代理配置，并确认面板代理传递了访客 IP；旧配置可能已将原始地址覆盖。"
	}
	return view, nil
}

func (s *Server) pluginOriginProxyCheck(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminJSONWrite(w, r, auth.CapabilityPluginsManage)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !p.Can(auth.CapabilityCommentsModerate) {
		s.writeAPIError(w, r, http.StatusForbidden, "plugins.private_record_forbidden", "检测代理来源还需要评论审核权限。", nil)
		return
	}
	var body struct {
		TrustedProxies string `json:"trusted_proxies"`
		ExpectedUserID int64  `json:"expected_user_id"`
	}
	if _, ok = s.decodeStrictAPIJSONLimit(w, r, &body, 8<<10, "8 KiB"); !ok || !s.pluginIdentity(w, r, p, body.ExpectedUserID) {
		return
	}
	view, err := s.checkCommentOriginProxy(r, body.TrustedProxies)
	if err != nil {
		s.pluginError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
