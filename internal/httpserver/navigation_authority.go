package httpserver

import (
	"net/http"
	"strings"

	"newpress.local/newpress/internal/auth"
)

func (s *Server) navigationAccess(r *http.Request) error {
	return s.adminReadAccess(r, auth.CapabilityNavigationManage)
}

func (s *Server) navigationAccessError(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Del("Idempotency-Replayed")
	s.diagnosticReadError(w, r, err)
}

func (s *Server) recheckNavigationAccess(w http.ResponseWriter, r *http.Request) bool {
	if err := s.navigationAccess(r); err != nil {
		s.navigationAccessError(w, r, err)
		return false
	}
	return true
}

// Re-resolve only the session chosen on entry, then check current permission,
// origin and CSRF after body I/O and immediately before a store mutation.
func (s *Server) refreshNavigationWrite(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	current, ok := s.freshSessionRequest(w, r)
	if !ok {
		return auth.Principal{}, false
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return s.requireAdminJSONWrite(w, current, auth.CapabilityNavigationManage)
	}
	p, readOnly, ok := s.requireAdminPageCapability(w, current, auth.CapabilityNavigationManage)
	if !ok {
		return auth.Principal{}, false
	}
	if readOnly || !s.auth.Configured() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_credentials_not_configured"})
		return auth.Principal{}, false
	}
	if !s.sameOriginRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross_site_request_rejected"})
		return auth.Principal{}, false
	}
	tokens := r.PostForm["csrf_token"]
	if len(tokens) != 1 || !s.auth.CheckCSRF(p, tokens[0]) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf_validation_failed"})
		return auth.Principal{}, false
	}
	return p, true
}

func (s *Server) writeNavigationJSON(w http.ResponseWriter, r *http.Request, status int, value any, headers func()) {
	writePrivateJSON(w, r, status, value, headers, func() error { return s.navigationAccess(r) },
		func(err error) { s.navigationAccessError(w, r, err) })
}
