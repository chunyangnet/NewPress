package httpserver

import (
	"context"
	"io"
	"net/http"
	"strings"

	"newpress.local/newpress/internal/coreui"
	"newpress.local/newpress/internal/theme"
)

func privatePage(page string) bool {
	switch page {
	case "questions", "flash-submit", "flash-single", "single", "page", "series", "circles", "feedback", "billing", "redeem", "shop", "account", "account-access", "notification-unsubscribe", "maintenance":
		return true
	}
	return coreui.IsAdmin(page)
}
func trackingPage(page string) bool {
	switch page {
	case "account", "account-access", "billing", "redeem", "shop", "notification-unsubscribe", "maintenance", "404", "403", "500", "503", "error", "service-unavailable":
		return false
	}
	return !coreui.IsAdmin(page)
}

func (s *Server) pageAvailable(page string) bool {
	return s.themes.HasTemplate(page) || coreui.HasTemplate(page)
}

func (s *Server) pageAvailableContext(ctx context.Context, page string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if coreui.HasTemplate(page) {
		return true, nil
	}
	return s.themes.HasTemplateContext(ctx, page)
}

func (s *Server) renderTheme(w io.Writer, page string, data pageView) error {
	return s.renderThemeContext(context.Background(), w, page, data)
}

func (s *Server) renderThemeContext(ctx context.Context, w io.Writer, page string, data pageView) error {
	paths := s.permalinkBuilderContext(ctx)
	return s.themes.RenderPublicContext(ctx, w, page, chunnelPage(data, paths), publicPage(data, paths))
}

func (s *Server) prepareRenderer(page string, data *pageView) (string, bool) {
	return s.prepareRendererContext(context.Background(), page, data)
}

func (s *Server) activeThemeContext(ctx context.Context) theme.Manifest {
	manifest, err := s.themes.ActiveContext(ctx)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	return manifest
}

func (s *Server) prepareRendererContext(ctx context.Context, page string, data *pageView) (string, bool) {
	data.Kind = page
	data.IsAdmin = data.IsAdmin || coreui.IsAdmin(page)
	data.Admin.LayoutAvailable = s.activeThemeContext(ctx).Supports(theme.HomeLayoutV1)
	hasTemplate := func(page string) bool {
		found, err := s.themes.HasTemplateContext(ctx, page)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		return found
	}
	if page == "page" && !hasTemplate(page) {
		page = "single"
	}
	core := data.IsAdmin || !hasTemplate(page)
	if core {
		data.ThemeValues, data.ThemeClass = coreui.Defaults()
		data.ThemeCSSURL = coreui.AssetURL("css/core-defaults.css")
		data.UIAssetVersion = coreui.Revision()
		data.CDNAssetBase = ""
	}
	return page, core
}

func adminRequestPath(path string) bool {
	return path == "/admin" || strings.HasPrefix(path, "/admin/")
}
