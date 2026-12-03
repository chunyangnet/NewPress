package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/media"
)

// A processing budget can expire while the HTTP request remains live. Keep the
// recoverable processing error, but still check the original request authority.
func (s *Server) mediaWorkAccessError(w http.ResponseWriter, r *http.Request, err error) bool {
	if r.Context().Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = nil
	}
	return s.mediaMutationAccessError(w, r, err)
}

func (s *Server) writeMediaWorkJSON(w http.ResponseWriter, r *http.Request, status int, value any, headers func()) {
	writePrivateJSON(w, r, status, value, headers, func() error { return media.CheckWriteAccess(r.Context()) }, func(err error) {
		w.Header().Del("ETag")
		if !s.mediaMutationAccessError(w, r, err) {
			s.writeAPIError(w, r, http.StatusInternalServerError, "media.response_failed", "媒体结果暂时无法返回，请重新读取媒体库确认", nil)
		}
	})
}

func (s *Server) writeMediaWorkError(w http.ResponseWriter, r *http.Request, status int, code, message string, details any, headers func()) {
	s.writeMediaWorkJSON(w, r, status, apiErrorEnvelope{Error: apiErrorBody{
		Code: code, Message: message, RequestID: r.Header.Get("X-Request-ID"), Details: details,
	}}, headers)
}

func (s *Server) writeMediaWorkNoContent(w http.ResponseWriter, r *http.Request) {
	if s.mediaMutationAccessError(w, r, nil) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if s.mediaMutationAccessError(w, r, nil) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) redirectMediaWork(w http.ResponseWriter, r *http.Request, location string) {
	if s.mediaMutationAccessError(w, r, nil) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", location)
	if s.mediaMutationAccessError(w, r, nil) {
		return
	}
	w.WriteHeader(http.StatusSeeOther)
}
