package activity

import (
	"sort"
	"time"
)

// PendingAfter selects a bounded page in bytewise key order. It does not mutate
// the source slice or use offsets, which would skip rows deleted by ACKs.
func PendingAfter(events []Event, now time.Time, limit int, after string) []Event {
	const maxPageSize = 100
	if limit <= 0 || limit > maxPageSize {
		limit = 50
	}
	// Move source indices while selecting. An empty scan needs no result
	// storage, and only events that make the final page need copying.
	var positions [maxPageSize]int
	selected := positions[:0:limit]
	for i := range events {
		event := &events[i]
		if event.Key <= after || event.Due.After(now) {
			continue
		}
		if len(selected) == limit && event.Key > events[selected[limit-1]].Key {
			continue
		}
		pos := sort.Search(len(selected), func(j int) bool { return events[selected[j]].Key >= event.Key })
		if len(selected) < limit {
			selected = append(selected, 0)
		}
		copy(selected[pos+1:], selected[pos:len(selected)-1])
		selected[pos] = i
	}
	items := make([]Event, len(selected))
	for i, pos := range selected {
		items[i] = events[pos]
		items[i].Mentions = append([]string(nil), items[i].Mentions...)
		items[i].Recipients = append([]int64(nil), items[i].Recipients...)
	}
	return items
}
