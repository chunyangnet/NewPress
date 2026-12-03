package notification

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/activity"
)

func TestUnreadCountExcludesReadClearedAndOtherAccounts(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "notices.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for id := int64(1); id <= 3; id++ {
		event := activity.New(activity.CommentPublic, id, 1, 1, 1, "approved", now)
		if err := store.Project(t.Context(), event.Key, []Delivery{{UserID: 2, Kind: Reply, Event: event}, {UserID: 3, Kind: Reply, Event: event}}, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		got, err := store.UnreadCount(t.Context(), 2)
		page, _ := store.Notices(t.Context(), 2, Query{})
		if err != nil || got != want || got != page.Unread {
			t.Fatalf("count=%d want=%d err=%v", got, want, err)
		}
	}
	check(3)
	page, _ := store.Notices(t.Context(), 2, Query{})
	if err := store.UpdateNotices(t.Context(), 2, page.Items[0].ID, "read", now); err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := store.UpdateNotices(t.Context(), 2, page.Items[1].ID, "clear", now); err != nil {
		t.Fatal(err)
	}
	check(0)
	if got, err := store.UnreadCount(t.Context(), 3); err != nil || got != 3 {
		t.Fatal(got, err)
	}
	if _, err := store.UnreadCount(t.Context(), 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.UnreadCount(ctx, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestUnreadCountIncludesNotificationsBeyondTheFirstPage(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "notices.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for id := int64(1); id <= 55; id++ {
		event := activity.New(activity.CommentPublic, id, 1, 1, 1, "approved", now)
		if err := store.Project(t.Context(), event.Key, []Delivery{{UserID: 2, Kind: Reply, Event: event}}, now); err != nil {
			t.Fatal(err)
		}
	}
	count, err := store.UnreadCount(t.Context(), 2)
	page, _ := store.Notices(t.Context(), 2, Query{})
	if err != nil || count != 55 || len(page.Items) != PageSize || !page.HasMore || count != page.Unread {
		t.Fatal(count, page.HasMore, err)
	}
}
