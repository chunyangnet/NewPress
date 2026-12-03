package httpserver

import (
	"log/slog"
	"net/http"
	"strconv"
	"sync"

	"newpress.local/newpress/internal/messaging"
)

type homeUnreadView struct {
	UserID   string `json:"user_id"`
	Messages *int   `json:"messages"`
	Notices  *int   `json:"notices"`
}

// A bounded private read for badges. A failed source is unknown (null), never a
// false zero; independent badges and membership can still refresh normally.
func (s *Server) socialHomeUnread(w http.ResponseWriter, r *http.Request) {
	p, ok := s.socialPrincipal(w, r, false)
	if !ok {
		return
	}
	if _, ok := s.strictAPIQuery(w, r, nil); !ok {
		return
	}
	var messages messaging.UnreadCounts
	var activities int
	var messageErr, activityErr error
	var reads sync.WaitGroup
	if s.moduleEnabled("messaging") {
		reads.Go(func() { messages, messageErr = s.messages.Unread(r.Context(), p.UserID) })
	}
	reads.Go(func() { activities, activityErr = s.notifications.Store.UnreadCount(r.Context(), p.UserID) })
	reads.Wait()
	view := homeUnreadView{UserID: strconv.FormatInt(p.UserID, 10)}
	if messageErr == nil {
		view.Messages = &messages.Messages
	} else {
		slog.Error("home message count unavailable", "error", messageErr)
	}
	if activityErr != nil {
		slog.Error("home notification count unavailable", "error", activityErr)
	}
	if messageErr == nil && activityErr == nil {
		count := messages.Notices + activities
		view.Notices = &count
	}
	writeJSON(w, http.StatusOK, view)
}
