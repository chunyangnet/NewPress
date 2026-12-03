package messaging

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestUnreadCountsFollowIndependentMessageAndNoticeState(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "messages.json"))
	if err != nil {
		t.Fatal(err)
	}
	first := sendFixture(t, store, 1, 2, 1)
	second := sendFixture(t, store, 3, 2, 2)
	sendFixture(t, store, 2, 1, 3)
	sendFixture(t, store, 3, 4, 4)
	check := func(want UnreadCounts) {
		t.Helper()
		got, err := store.Unread(t.Context(), 2)
		inbox, _ := store.Conversations(t.Context(), 2, 0)
		notices, _ := store.Notices(t.Context(), 2, NoticeQuery{})
		if err != nil || got != want || got.Messages != inbox.Unread || got.Notices != notices.Unread {
			t.Fatalf("counts=%+v want=%+v err=%v", got, want, err)
		}
	}
	check(UnreadCounts{2, 2})
	if err := store.UpdateNotices(t.Context(), 2, first.ID, "clear"); err != nil {
		t.Fatal(err)
	}
	check(UnreadCounts{2, 1})
	if err := store.Read(t.Context(), 2, 3, second.ID); err != nil {
		t.Fatal(err)
	}
	check(UnreadCounts{1, 0})
	if err := store.Read(t.Context(), 2, 1, first.ID); err != nil {
		t.Fatal(err)
	}
	check(UnreadCounts{})
	if _, err := store.Unread(t.Context(), 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.Unread(ctx, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestUnreadCountsIncludeMessagesBeyondTheFirstPage(t *testing.T) {
	store, err := NewFileStore(filepath.Join(t.TempDir(), "messages.json"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 55; i++ {
		sendFixture(t, store, int64(i+2), 2, i)
	}
	counts, err := store.Unread(t.Context(), 2)
	page, _ := store.Conversations(t.Context(), 2, 0)
	if err != nil || counts != (UnreadCounts{55, 55}) || len(page.Items) != PageSize || !page.HasMore || counts.Messages != page.Unread {
		t.Fatal(counts, page.HasMore, err)
	}
}
