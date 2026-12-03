package database

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"newpress.local/newpress/internal/activity"
	"newpress.local/newpress/internal/messaging"
	"newpress.local/newpress/internal/notification"
)

func TestPostgreSQLUnreadCounts(t *testing.T) {
	ctx, pool := openSetupIntegrationPool(t)
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var users [3]int64
	for i := range users {
		name := fmt.Sprintf("unread-reader-%d", i)
		if err := pool.QueryRow(ctx, `INSERT INTO np_users(username,email,password_hash) VALUES($1,$2,'unused-test-hash') RETURNING id`, name, name+"@example.test").Scan(&users[i]); err != nil {
			t.Fatal(err)
		}
	}
	messages, notices := NewMessagingRepository(pool), NewNotificationRepository(pool)
	now := time.Now().UTC()
	var firstMessage messaging.Message
	for i := 1; i <= 55; i++ {
		message, err := messages.Send(ctx, messaging.Input{SenderID: users[0], RecipientID: users[1], Content: "Count without fetching body", Nonce: fmt.Sprintf("unread-message-%016d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			firstMessage = message
		}
		event := activity.New(activity.CommentPublic, int64(i), 1, users[0], 1, "approved", now)
		if err := notices.Project(ctx, event.Key, []notification.Delivery{{UserID: users[1], Kind: notification.Reply, Event: event}}, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(messageCount, messageNotices, activities int) {
		t.Helper()
		counts, err := messages.Unread(ctx, users[1])
		count, noticeErr := notices.UnreadCount(ctx, users[1])
		inbox, _ := messages.Conversations(ctx, users[1], 0)
		page, _ := messages.Notices(ctx, users[1], messaging.NoticeQuery{})
		activityPage, _ := notices.Notices(ctx, users[1], notification.Query{})
		if err != nil || noticeErr != nil || counts.Messages != messageCount || counts.Notices != messageNotices || count != activities || inbox.Unread != counts.Messages || page.Unread != counts.Notices || activityPage.Unread != count {
			t.Fatalf("counts=%+v activity=%d errors=%v/%v", counts, count, err, noticeErr)
		}
	}
	check(55, 55, 55)
	if err := messages.UpdateNotices(ctx, users[1], firstMessage.ID, "clear"); err != nil {
		t.Fatal(err)
	}
	page, err := notices.Notices(ctx, users[1], notification.Query{})
	if err != nil {
		t.Fatal(err)
	}
	if err := notices.UpdateNotices(ctx, users[1], page.Items[0].ID, "read", now); err != nil {
		t.Fatal(err)
	}
	check(55, 54, 54)
	if err := messages.Read(ctx, users[1], users[0], firstMessage.ID); err != nil {
		t.Fatal(err)
	}
	if err := notices.UpdateNotices(ctx, users[1], page.Items[1].ID, "clear", now); err != nil {
		t.Fatal(err)
	}
	check(54, 54, 0)
	for _, id := range []int64{users[0], users[2]} {
		if counts, err := messages.Unread(ctx, id); err != nil || counts != (messaging.UnreadCounts{}) {
			t.Fatal(counts, err)
		}
		if count, err := notices.UnreadCount(ctx, id); err != nil || count != 0 {
			t.Fatal(count, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := messages.Unread(cancelled, users[1]); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := notices.UnreadCount(cancelled, users[1]); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
