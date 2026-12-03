package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"newpress.local/newpress/internal/articlewidgets"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

var errComponentUnavailable = errors.New("component unavailable")
var errComponentChanged = errors.New("component changed")

// Resolve without writing a response so a store-bound authorization check can
// re-read publication, ownership and configuration after a lock or I/O wait.
func (s *Server) resolveComponentTarget(ctx context.Context, r *http.Request) (componentOwner, articlewidgets.Config, error) {
	if err := ctx.Err(); err != nil {
		return componentOwner{}, articlewidgets.Config{}, err
	}
	if strings.HasPrefix(r.PathValue("post"), "shop:") {
		return s.resolveShopComponentTarget(ctx, r)
	}
	id, err := strconv.ParseInt(r.PathValue("post"), 10, 64)
	if err != nil || id < 1 || !articlewidgets.ValidID(r.PathValue("widget")) {
		return componentOwner{}, articlewidgets.Config{}, articlewidgets.ErrInvalid
	}
	p, err := s.repository.GetByID(ctx, id)
	if err != nil || !content.PublicAt(p, time.Now()) || p.Type != content.TypePost && p.Type != content.TypePage {
		return componentOwner{}, articlewidgets.Config{}, errComponentUnavailable
	}
	c, found := articlewidgets.Find(p.ContentHTML, r.PathValue("widget"))
	if !found {
		return componentOwner{}, articlewidgets.Config{}, errComponentUnavailable
	}
	return componentOwner{ID: p.ID, AuthorID: p.AuthorID}, c, ctx.Err()
}

func (s *Server) componentWriteAccess(r *http.Request, owner componentOwner, config articlewidgets.Config, user int64) func(context.Context) error {
	initial, token, hadSession := s.currentAdminSession(r)
	return func(ctx context.Context) error {
		currentOwner, currentConfig, err := s.resolveComponentTarget(ctx, r)
		if err != nil {
			return err
		}
		if currentOwner != owner || currentConfig.Fingerprint() != config.Fingerprint() {
			return errComponentChanged
		}
		if user > 0 {
			if !hadSession {
				return auth.ErrSessionNotFound
			}
			current, err := s.auth.ResolveSession(ctx, token)
			if err != nil {
				return err
			}
			if current.UserID != user || current.UserID != initial.UserID || current.Username != initial.Username {
				return auth.ErrSessionForbidden
			}
			if len(r.Header.Values("X-CSRF-Token")) != 1 || !s.auth.CheckCSRF(current, r.Header.Get("X-CSRF-Token")) {
				return auth.ErrSessionForbidden
			}
		}
		return ctx.Err()
	}
}
