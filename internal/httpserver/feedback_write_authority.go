package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/feedback"
)

var errFeedbackWriteDisabled = errors.New("feedback writes disabled")

func (s *Server) feedbackWriteActor(ctx context.Context, r *http.Request) (feedback.Actor, error) {
	p, err := s.originalSessionPrincipal(ctx, r)
	if err != nil {
		return feedback.Actor{}, err
	}
	if p.UserID <= 0 {
		return feedback.Actor{}, auth.ErrSessionNotFound
	}
	if !s.auth.CheckCSRF(p, r.Header.Get("X-CSRF-Token")) {
		return feedback.Actor{}, auth.ErrSessionForbidden
	}
	if !s.moduleEnabled("feedback") {
		return feedback.Actor{}, errFeedbackWriteDisabled
	}
	return feedbackActor(p), ctx.Err()
}

func (s *Server) feedbackWriteContext(ctx context.Context, r *http.Request) context.Context {
	return feedback.WithWriteActor(ctx, func(bound context.Context) (feedback.Actor, error) {
		return s.feedbackWriteActor(bound, r)
	})
}

func (s *Server) feedbackWriteError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		panic(http.ErrAbortHandler)
	case errors.Is(err, errFeedbackWriteDisabled):
		s.writeAPIError(w, r, http.StatusNotFound, "module.disabled", "反馈功能已暂停", nil)
	default:
		if !s.privateReadAuthError(w, r, err) {
			s.feedbackError(w, r, err)
		}
	}
}
