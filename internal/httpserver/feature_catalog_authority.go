package httpserver

import (
	"errors"
	"net/http"

	"newpress.local/newpress/internal/feedback"
	"newpress.local/newpress/internal/linkpage"
)

func (s *Server) featureCatalogReadAccess(r *http.Request, feedbackVersions, linkVersions map[string]int64) func() error {
	authority := s.feedbackReadAccess(r, feedbackVersions, true)
	return func() error {
		// Resolve both stores before the original-session check. The overview
		// remains available for configuring modules that are already disabled.
		if err := linkpage.CheckReadVersions(r.Context(), s.linkPages, linkVersions); err != nil {
			if errors.Is(err, linkpage.ErrConflict) {
				return feedback.ErrConflict
			}
			return err
		}
		return authority()
	}
}
