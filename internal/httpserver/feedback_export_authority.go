package httpserver

import (
	"context"
	"errors"
	"net/http"
)

var errFeedbackExportDisabled = errors.New("feedback exports disabled")

func (s *Server) feedbackExportError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, errFeedbackExportDisabled) {
		s.writeAPIError(w, r, http.StatusNotFound, "module.disabled", "反馈功能已暂停", nil)
		return
	}
	if !s.privateReadAuthError(w, r, err) {
		s.feedbackError(w, r, err)
	}
}
