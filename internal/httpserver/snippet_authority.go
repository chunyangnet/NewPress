package httpserver

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

type snippetHTTPAccessKey struct{}

var errSnippetSettingsBusy = errors.New("snippet settings update in progress")

func (s *Server) snippetContentAPI() error {
	enabled, available := s.siteSettings.TryAdminContentAPIEnabled()
	if !available {
		return errSnippetSettingsBusy
	}
	if !enabled {
		return errContentAPIDisabled
	}
	return nil
}

type snippetHTTPAccess struct {
	original content.SnippetAccess
	write    bool
}

func (s *Server) bindSnippetRequest(r *http.Request, a content.SnippetAccess, write, manage, api bool) *http.Request {
	original := r.WithContext(r.Context())
	ctx := content.WithSnippetAccess(r.Context(), func(ctx context.Context) (content.SnippetAccess, error) {
		// Never wait behind a settings writer while holding a content lock or
		// the database connection that the settings writer may need.
		if api {
			if err := s.snippetContentAPI(); err != nil {
				return content.SnippetAccess{}, err
			}
		}
		p, err := s.originalSessionPrincipal(ctx, original)
		if err != nil {
			return content.SnippetAccess{}, err
		}
		if !s.auth.Configured() || p.Username == "" {
			return content.SnippetAccess{}, auth.ErrSessionNotFound
		}
		if !p.Can(auth.CapabilityAdminAccess) {
			return content.SnippetAccess{}, auth.ErrSessionForbidden
		}
		if write && (!s.sameOriginRequest(original) || len(original.Header.Values("X-CSRF-Token")) != 1 || !s.auth.CheckCSRF(p, original.Header.Get("X-CSRF-Token"))) {
			return content.SnippetAccess{}, auth.ErrSessionForbidden
		}
		current := snippetAccess(p)
		if err := content.CheckSnippetAccess(current, write); err != nil {
			return current, err
		}
		if manage && !current.Manage {
			return current, content.ErrSnippetPermission
		}
		if !api {
			previous, _ := s.currentAdmin(original)
			// Navigation and editor controls are capability-dependent too.
			if !slices.Equal(previous.Capabilities, p.Capabilities) {
				return current, auth.ErrSessionForbidden
			}
		}
		if api {
			if err := s.snippetContentAPI(); err != nil {
				return current, err
			}
		}
		return current, ctx.Err()
	})
	ctx = context.WithValue(ctx, snippetHTTPAccessKey{}, snippetHTTPAccess{a, write})
	return r.WithContext(ctx)
}

func snippetRequestCheck(r *http.Request) error {
	if state, ok := r.Context().Value(snippetHTTPAccessKey{}).(snippetHTTPAccess); ok {
		_, err := content.ResolveSnippetAccess(r.Context(), state.original, state.write)
		return err
	}
	return r.Context().Err()
}

func (s *Server) snippetAuthorityError(w http.ResponseWriter, r *http.Request, err error) bool {
	for _, name := range []string{"ETag", "Location", "Content-Length"} {
		w.Header().Del(name)
	}
	if r.Context().Err() != nil || (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, auth.ErrSessionUnavailable) {
		panic(http.ErrAbortHandler)
	}
	if s.privateReadAuthError(w, r, err) {
		return true
	}
	if errors.Is(err, errSnippetSettingsBusy) {
		s.writeAPIError(w, r, 409, "snippets.settings_updating", "内容设置正在更新，请保留当前输入并稍后核对", nil)
		return true
	}
	if errors.Is(err, errContentAPIDisabled) {
		s.writeAPIError(w, r, 404, "request.not_found", "资源不存在", nil)
		return true
	}
	return false
}

func (s *Server) writeSnippetJSON(w http.ResponseWriter, r *http.Request, status int, value any, headers func(), guard *content.SnippetReadGuard, a content.SnippetAccess) {
	access := func() error {
		if guard != nil {
			return s.repository.CheckSnippetRead(r.Context(), *guard, a)
		}
		return snippetRequestCheck(r)
	}
	writePrivateJSON(w, r, status, value, headers, access, func(err error) { s.snippetError(w, r, err) })
}

func snippetImpactSelections(items []content.SnippetImpact) []content.SnippetSelection {
	result := make([]content.SnippetSelection, len(items))
	for i, p := range items {
		result[i] = content.SnippetSelection{ID: p.ID, Version: p.Version}
	}
	return result
}
