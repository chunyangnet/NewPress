package activity

import (
	"fmt"
	"testing"
	"time"
)

func TestPendingAfterBoundedStableAndDetached(t *testing.T) {
	now := time.Now().UTC()
	var events []Event
	for i := 120; i > 0; i-- {
		events = append(events, Event{Key: fmt.Sprintf("key:%03d", i), Due: now, Mentions: []string{"original"}})
	}
	events = append(events, Event{Key: "key:000", Due: now.Add(time.Hour)})
	page := PendingAfter(events, now, 50, "")
	if len(page) != 50 || page[0].Key != "key:001" || page[49].Key != "key:050" {
		t.Fatal("bad first page", page)
	}
	page[0].Mentions[0] = "changed"
	if events[119].Mentions[0] != "original" || events[0].Key != "key:120" {
		t.Fatal("source mutated")
	}
	for _, event := range page {
		events = Without(events, event.Key)
	}
	next := PendingAfter(events, now, 50, page[49].Key)
	if len(next) != 50 || next[0].Key != "key:051" || next[49].Key != "key:100" {
		t.Fatal("ACK skipped rows", next)
	}
	last := PendingAfter(events, now, 50, next[49].Key)
	if len(last) != 20 || last[19].Key != "key:120" {
		t.Fatal("bad last page", last)
	}
}

func TestPendingAfterMixedCursorAndDetachedRecipients(t *testing.T) {
	now := time.Unix(100, 0)
	events := []Event{
		{Key: "09", Recipients: []int64{9}, Due: now}, {Key: "03", Recipients: []int64{3}, Due: now},
		{Key: "06", Recipients: []int64{6}, Due: now}, {Key: "04", Due: now.Add(time.Hour)},
		{Key: "02", Recipients: []int64{2}, Due: now}, {Key: "08", Recipients: []int64{8}, Due: now},
		{Key: "05", Recipients: []int64{5}, Due: now},
	}
	got := PendingAfter(events, now, 2, "03")
	if len(got) != 2 || got[0].Key != "05" || got[1].Key != "06" {
		t.Fatal(got)
	}
	got[0].Recipients[0] = 100
	if events[6].Recipients[0] != 5 || events[0].Key != "09" {
		t.Fatal("source or nested recipients changed")
	}
	if empty := PendingAfter(events, now, 0, "09"); empty == nil || len(empty) != 0 {
		t.Fatal(empty)
	}
}
