package checkin

import (
	"testing"
	"time"
)

func TestSchedule(t *testing.T) {
	parse := func(s string) time.Time {
		v, e := time.Parse(time.RFC3339, s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	for _, tc := range []struct {
		name, mode, zone, last, next string
		hours                        int
	}{
		{"beijing", "calendar_day", "Asia/Shanghai", "2026-11-21T15:59:59Z", "2026-11-21T16:00:00Z", 24},
		{"midnight", "calendar_day", "Asia/Shanghai", "2026-11-21T16:00:00Z", "2026-11-22T16:00:00Z", 24},
		{"utc", "calendar_day", "UTC", "2026-11-21T15:59:59Z", "2026-11-22T00:00:00Z", 24},
		{"legacy", "", "", "2026-11-21T15:59:59Z", "2026-11-22T15:59:59Z", 24},
		{"hour", "interval", "UTC", "2026-11-21T15:59:59Z", "2026-11-21T16:59:59Z", 1},
		{"midnight-gap", "calendar_day", "America/Sao_Paulo", "2018-11-03T18:00:00Z", "2018-11-04T03:00:00Z", 24},
		{"midnight-overlap", "calendar_day", "America/Havana", "2020-10-31T18:00:00Z", "2020-11-01T04:00:00Z", 24},
		{"skipped-local-date", "calendar_day", "Pacific/Apia", "2011-12-30T09:30:00Z", "2011-12-30T10:00:00Z", 24},
		{"future-new-year", "calendar_day", "America/New_York", "2099-12-31T23:00:00Z", "2100-01-01T05:00:00Z", 24},
		{"spring", "calendar_day", "America/New_York", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z", 24},
		{"fall", "calendar_day", "America/New_York", "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z", 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Rule{tc.mode, tc.zone, tc.hours}
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
			next := r.Next(parse(tc.last))
			if !next.Equal(parse(tc.next)) {
				t.Fatal(next)
			}
			if !r.Next(time.Time{}).IsZero() {
				t.Fatal("first check-in blocked")
			}
			if !parse(tc.last).After(r.Since(next.Add(-time.Nanosecond))) {
				t.Fatal("active entry omitted")
			}
		})
	}
	for _, r := range []Rule{{"bad", "UTC", 24}, {Interval, "Local", 24}, {CalendarDay, "Missing/Zone", 24}, {Interval, "UTC", 0}, {Interval, "UTC", 721}} {
		if r.Validate() == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
	r := Rule{Hours: 720}
	at := parse("2026-11-21T00:00:00Z")
	if r.Next(at).Sub(at) != 720*time.Hour {
		t.Fatal("max interval")
	}
}

func TestCalendarScanIncludesFirstMidnightOfLongDay(t *testing.T) {
	rule := Rule{CalendarDay, "America/Havana", 24}
	now := time.Date(2020, 11, 2, 4, 59, 59, 0, time.UTC)
	first := time.Date(2020, 11, 1, 4, 0, 0, 0, time.UTC)
	if since := rule.Since(now); !since.Equal(first.Add(-time.Microsecond)) {
		t.Fatalf("late check-in lookup starts at %v", since)
	}
}
