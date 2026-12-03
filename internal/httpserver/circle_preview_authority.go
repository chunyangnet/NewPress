package httpserver

import (
	"net/http"

	"newpress.local/newpress/internal/community"
)

// A preview can refer to restricted attachments. Keep their prepared facts
// tied to the circle version, then resolve the original session after the
// version read (which may wait on storage). Re-evaluate the circle permissions
// so an administrator who remains a member can still preview after a downgrade.
func (s *Server) circlePreviewAccess(r *http.Request, c community.Circle, files []community.Attachment) func() error {
	versions := map[string]int64{c.Slug: c.Version}
	return func() error {
		if err := community.CheckReadVersions(r.Context(), s.circles, versions); err != nil {
			return err
		}
		actor, err := s.circleUploadActor(r.Context(), r)
		if err != nil {
			return err
		}
		if !community.CanRead(c, actor) {
			return community.ErrForbidden
		}
		for _, file := range files {
			if !community.CanReadAttachment(c, file, actor) {
				return community.ErrForbidden
			}
		}
		return r.Context().Err()
	}
}
