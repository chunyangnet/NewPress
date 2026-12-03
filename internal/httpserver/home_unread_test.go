package httpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/activity"
	"newpress.local/newpress/internal/messaging"
	"newpress.local/newpress/internal/notification"
)

func TestHomeUnreadPrivateReadOnlyCounts(t *testing.T) {
	s, handler, users, _, cookie, owner := newPersistentAdminTestServer(t)
	_, readerCookie, reader := createAndLoginTestUser(t, users, owner, "home-unread-reader", "home-unread@example.test", "计数读者", "subscriber")
	message, err := s.messages.Send(t.Context(), messaging.Input{SenderID: owner.UserID, RecipientID: reader.UserID, Content: "private-body-must-stay-in-drawer", Nonce: "private-home-unread-0001"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	event := activity.New(activity.CommentPublic, 1, 1, owner.UserID, 1, "approved", now)
	if err := s.notifications.Store.Project(t.Context(), event.Key, []notification.Delivery{{UserID: reader.UserID, Kind: notification.Reply, Event: event}}, now); err != nil {
		t.Fatal(err)
	}
	path := "https://example.test/api/v1/social/notice-center/unread"
	assertAPIError(t, serveContentAPI(handler, nil, "GET", path, "", nil), http.StatusUnauthorized, "auth.authentication_required")
	for _, query := range []string{"?user_id=1", "?before=1", "?filter=all", "?user_id=1&user_id=2"} {
		if response := serveContentAPI(handler, readerCookie, "GET", path+query, "", nil); response.Code != http.StatusBadRequest {
			t.Fatal(response.Code, query)
		}
	}
	beforeMessages, _ := s.messages.Conversations(t.Context(), reader.UserID, 0)
	beforeNotices, _ := s.notifications.Store.Notices(t.Context(), reader.UserID, notification.Query{})
	read := func(account *http.Cookie, id int64, messages, notices int) {
		t.Helper()
		response := serveContentAPI(handler, account, "GET", path, "", nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Header().Get("Vary"), "Cookie") {
			t.Fatalf("private read: %d %v", response.Code, response.Header())
		}
		var value homeUnreadView
		decodeAPIResponse(t, response, &value)
		if value.UserID != strconv.FormatInt(id, 10) || value.Messages == nil || *value.Messages != messages || value.Notices == nil || *value.Notices != notices {
			t.Fatalf("unexpected counts: %s", response.Body.String())
		}
		for _, excluded := range []string{"private-body", "nonce", "items", "csrf", "name", "email", "event"} {
			if strings.Contains(response.Body.String(), excluded) {
				t.Fatal("unnecessary field", excluded)
			}
		}
	}
	read(readerCookie, reader.UserID, 1, 2)
	fullInbox := serveContentAPI(handler, readerCookie, "GET", "https://example.test/api/v1/social/inbox", "", nil)
	fullNotices := serveContentAPI(handler, readerCookie, "GET", "https://example.test/api/v1/social/notice-center", "", nil)
	summary := serveContentAPI(handler, readerCookie, "GET", path, "", nil)
	if fullInbox.Code != 200 || fullNotices.Code != 200 || summary.Body.Len() >= 200 {
		t.Fatal("invalid payload comparison")
	}
	t.Logf("same-account raw JSON: inbox=%d B notices=%d B combined=%d B unread-summary=%d B", fullInbox.Body.Len(), fullNotices.Body.Len(), fullInbox.Body.Len()+fullNotices.Body.Len(), summary.Body.Len())
	read(cookie, owner.UserID, 0, 0)
	afterMessages, _ := s.messages.Conversations(t.Context(), reader.UserID, 0)
	afterNotices, _ := s.notifications.Store.Notices(t.Context(), reader.UserID, notification.Query{})
	if !reflect.DeepEqual(beforeMessages, afterMessages) || !reflect.DeepEqual(beforeNotices, afterNotices) {
		t.Fatal("count GET changed receipts")
	}
	if err := s.messages.UpdateNotices(t.Context(), reader.UserID, message.ID, "clear"); err != nil {
		t.Fatal(err)
	}
	read(readerCookie, reader.UserID, 1, 1)
	headers := map[string]string{"Content-Type": "application/json", "Origin": "https://example.test", "X-CSRF-Token": owner.CSRFToken}
	body := fmt.Sprintf(`{"revision":%q,"modules":{"messaging":false}}`, s.siteSettings.Snapshot().Revision)
	if response := serveContentAPI(handler, cookie, "PATCH", "https://example.test/api/v1/admin/modules", body, headers); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	disabled := &homeUnreadMessages{Store: s.messages, err: errors.New("disabled messaging must not be read")}
	s.messages = disabled
	read(readerCookie, reader.UserID, 0, 1)
	if disabled.calls != 0 {
		t.Fatal("disabled message store was read")
	}
	if response := serveContentAPI(handler, readerCookie, "POST", path, `{}`, nil); response.Code != http.StatusMethodNotAllowed {
		t.Fatal(response.Code)
	}
}

type homeUnreadMessages struct {
	messaging.Store
	err     error
	calls   int
	started chan struct{}
	peer    <-chan struct{}
}

func (s *homeUnreadMessages) Unread(ctx context.Context, _ int64) (messaging.UnreadCounts, error) {
	s.calls++
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 8*time.Second {
		return messaging.UnreadCounts{}, errors.New("unbounded read")
	}
	if s.started != nil {
		close(s.started)
		select {
		case <-s.peer:
		case <-ctx.Done():
			return messaging.UnreadCounts{}, ctx.Err()
		}
	}
	return messaging.UnreadCounts{Messages: 3, Notices: 2}, s.err
}

type homeUnreadNotices struct {
	notification.Store
	err     error
	started chan struct{}
	peer    <-chan struct{}
}

func (s *homeUnreadNotices) UnreadCount(ctx context.Context, _ int64) (int, error) {
	if s.started != nil {
		close(s.started)
		select {
		case <-s.peer:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return 4, s.err
}

func TestHomeUnreadSourcesAreConcurrentAndFailIndependently(t *testing.T) {
	s, handler, _, _, cookie, _ := newPersistentAdminTestServer(t)
	originalMessages, originalNotices := s.messages, s.notifications.Store
	for _, scenario := range []struct {
		name                      string
		messages, notices         bool
		wantMessages, wantNotices *int
	}{
		{"both", false, false, new(3), new(6)},
		{"notices failed", false, true, new(3), nil},
		{"messages failed", true, false, nil, nil},
		{"both failed", true, true, nil, nil},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			first, second := make(chan struct{}), make(chan struct{})
			m := &homeUnreadMessages{Store: originalMessages, started: first, peer: second}
			n := &homeUnreadNotices{Store: originalNotices, started: second, peer: first}
			if scenario.messages {
				m.err = errors.New("message storage unavailable")
			}
			if scenario.notices {
				n.err = errors.New("notification storage unavailable")
			}
			s.messages, s.notifications.Store = m, n
			response := serveContentAPI(handler, cookie, "GET", "https://example.test/api/v1/social/notice-center/unread", "", nil)
			var value homeUnreadView
			decodeAPIResponse(t, response, &value)
			if response.Code != 200 || !reflect.DeepEqual(value.Messages, scenario.wantMessages) || !reflect.DeepEqual(value.Notices, scenario.wantNotices) {
				t.Fatalf("partial counts: %s", response.Body.String())
			}
		})
	}
}
