package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/linkpage"
)

func (s *Server) linkPageMetadataError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
		panic(http.ErrAbortHandler)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		s.writeAPIError(w, r, http.StatusGatewayTimeout, "links.metadata_timeout", "信息提取超时，可重试或手动填写。", nil)
		return
	}
	var remote *linkpage.MetadataError
	if errors.As(err, &remote) {
		s.writeAPIError(w, r, http.StatusUnprocessableEntity, "links.metadata_unavailable", remote.Error(), nil)
		return
	}
	s.linkPageWriteError(w, r, err)
}
