package httpserver

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/theme"
)

func (s *Server) appearancePreview(w http.ResponseWriter, r *http.Request) {
	p, readOnly, ok := s.requireAdminPageCapability(w, r, auth.CapabilityAppearanceManage)
	if !ok {
		return
	}
	authorize := func() error { return s.adminReadAccess(r, auth.CapabilityAppearanceManage) }
	access := authorize
	onError := func(err error) {
		if errors.Is(err, theme.ErrPreviewChanged) {
			writePrivateJSON(w, r, http.StatusConflict, map[string]string{"error": "preview_theme_changed"}, nil, authorize, func(err error) { s.diagnosticReadError(w, r, err) })
			return
		}
		s.diagnosticReadError(w, r, err)
	}
	check := func() bool {
		if err := access(); err != nil {
			onError(err)
			return false
		}
		return true
	}
	respond := func(status int, value any) {
		writePrivateJSON(w, r, status, value, nil, access, onError)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	query, ok := s.strictAPIQuery(w, r, map[string]bool{"page": true})
	if !ok {
		return
	}
	page := query.Get("page")
	if page != "home" && page != "article" {
		respond(http.StatusBadRequest, map[string]string{"error": "preview_page_invalid"})
		return
	}
	current, target, err := s.themes.CapturePreviewContext(r.Context())
	if err != nil {
		s.diagnosticReadError(w, r, err)
		return
	}
	access = func() error {
		if err := authorize(); err != nil {
			return err
		}
		return s.themes.CheckPreviewContext(r.Context(), target)
	}
	values := current.Values
	if r.Method == http.MethodPost {
		if readOnly || !s.sameOriginRequest(r) {
			respond(http.StatusForbidden, map[string]string{"error": "preview_forbidden"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
		if err := r.ParseForm(); err != nil {
			respond(http.StatusBadRequest, map[string]string{"error": "preview_form_invalid"})
			return
		}
		if len(r.PostForm["csrf_token"]) != 1 || !s.auth.CheckCSRF(p, r.PostForm.Get("csrf_token")) {
			respond(http.StatusForbidden, map[string]string{"error": "csrf_validation_failed"})
			return
		}
		if !check() {
			return
		}
		// Browser forms carry the revision they were rendered with. Reject a
		// stale form even when the theme changed before this request began.
		if revisions, present := r.PostForm["revision"]; present && (len(revisions) != 1 || revisions[0] != current.Revision) {
			onError(theme.ErrPreviewChanged)
			return
		}
		var fields map[string]string
		values, fields, err = s.themes.ParseSettingsFormContext(r.Context(), r.PostForm)
		if err != nil {
			s.diagnosticReadError(w, r, err)
			return
		}
		if len(fields) > 0 {
			respond(http.StatusUnprocessableEntity, map[string]any{"error": "preview_settings_invalid", "fields": fields})
			return
		}
	}
	snapshot, css, classes, fields, err := s.themes.PreviewSettingsContext(r.Context(), values)
	if err != nil {
		s.diagnosticReadError(w, r, err)
		return
	}
	if len(fields) > 0 {
		respond(http.StatusUnprocessableEntity, map[string]any{"error": "preview_settings_invalid", "fields": fields})
		return
	}
	var data pageView
	templateName := "home"
	if page == "home" {
		previewRequest := r.Clone(r.Context())
		copyURL := *r.URL
		copyURL.Path, copyURL.RawQuery = "/", ""
		previewRequest.URL = &copyURL
		data, err = s.homePage(previewRequest, snapshot.Values)
	} else {
		posts, loadErr := s.repository.ListPublished(r.Context(), 1)
		err = loadErr
		if !check() {
			return
		}
		if err == nil && len(posts) == 0 {
			respond(http.StatusNotFound, map[string]string{"error": "preview_article_missing"})
			return
		}
		if err == nil {
			post := posts[0]
			data = s.baseViewFor(w, post.Title, post.Excerpt, s.permalinkBuilderContext(r.Context())(post))
			data.Post, data.BodyClass, templateName = post, "is-single", "single"
		}
	}
	if !check() {
		return
	}
	if err != nil {
		slog.Warn("appearance preview content", "error", err)
		respond(http.StatusServiceUnavailable, map[string]string{"error": "preview_content_unavailable"})
		return
	}
	data.IsPreview, data.ThemeValues, data.ThemeClass = true, snapshot.Values, classes
	s.prepareResources(r.Context(), &data)
	s.prepareArticleWidgets(r.Context(), &data)
	s.prepareArticleComponents(r.Context(), &data)
	s.prepareResponsiveImages(&data)
	s.prepareSiteIntegrations(w, http.StatusOK, &data, templateName)
	data.Kind = templateName
	if !check() {
		return
	}
	var html theme.RenderBuffer
	if err := s.renderThemeContext(r.Context(), &html, templateName, data); err != nil {
		slog.Error("appearance preview render", "error", err)
		respond(http.StatusInternalServerError, map[string]string{"error": "preview_render_failed"})
		return
	}
	payload := withSelectAssets(html.Bytes(), templateName)
	payload = withFeedbackAssets(payload)
	if strings.Contains(data.Post.ContentHTML, `data-np-config=`) {
		payload = withArticleComponentAssets(payload)
	} else if strings.Contains(data.Post.ContentHTML, `data-np-widget="post"`) {
		payload = withArticleWidgetStyles(payload)
	}
	if strings.Contains(data.Post.ContentHTML, `data-npr-resource=`) {
		payload = withResourceAssets(payload)
	}
	if len(payload) > theme.MaxRenderBytes {
		slog.Error("appearance preview render", "error", theme.ErrRenderLimit)
		respond(http.StatusInternalServerError, map[string]string{"error": "preview_render_failed"})
		return
	}
	respond(http.StatusOK, map[string]string{"html": string(payload), "css": css})
}
