package httpserver

import (
	"context"
	"errors"
	"net/http"

	"newpress.local/newpress/internal/community"
)

var errCircleWriteDisabled = errors.New("community writes disabled")

func (s *Server) circleWriteContext(ctx context.Context, r *http.Request) context.Context {
	return community.WithWriteActor(ctx, func(bound context.Context) (community.Actor, error) {
		return s.circleUploadActor(bound, r)
	})
}
