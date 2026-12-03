// Package checkin defines the shared, server-authoritative check-in schedule.
package checkin

import (
	"errors"
	"time"
	_ "time/tzdata"
)

const (
	Interval        = "interval"
	CalendarDay     = "calendar_day"
	DefaultTimezone = "Asia/Shanghai"
)

type Rule struct {
	Mode     string
	Timezone string
	Hours    int
}

func (r Rule) Defaults() Rule {
	if r.Mode == "" {
		r.Mode = Interval
	}
	if r.Timezone == "" {
		r.Timezone = DefaultTimezone
	}
	return r
}

func (r Rule) Validate() error {
	r = r.Defaults()
	if (r.Mode != Interval && r.Mode != CalendarDay) || r.Hours < 1 || r.Hours > 720 || r.Timezone == "Local" {
		return errors.New("invalid check-in rule")
	}
	_, err := time.LoadLocation(r.Timezone)
	return err
}

// Next returns the first eligible instant after last. Callers validate settings
// before using them; an invalid zone fails closed rather than using host time.
func (r Rule) Next(last time.Time) time.Time {
	if last.IsZero() {
		return time.Time{}
	}
	r = r.Defaults()
	if r.Mode == Interval {
		return last.Add(time.Duration(r.Hours) * time.Hour)
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil || r.Mode != CalendarDay {
		return time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	local := last.In(loc)
	return startOfDate(local.Year(), local.Month(), local.Day()+1, loc)
}

// Since is an exclusive query lower bound, covering both the reward budget and
// the current check-in period, including a check-in exactly at local midnight.
func (r Rule) Since(now time.Time) time.Time {
	r = r.Defaults()
	since := now.Add(-24 * time.Hour)
	if r.Mode == Interval {
		return now.Add(-time.Duration(max(24, r.Hours)) * time.Hour)
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return time.Time{}
	}
	local := now.In(loc)
	start := startOfDate(local.Year(), local.Month(), local.Day(), loc).Add(-time.Microsecond)
	if start.Before(since) {
		return start
	}
	return since
}

// startOfDate finds the first instant on or after the requested civil date.
// Walk intervals of constant UTC offset in order: midnight can occur twice,
// be skipped by a daylight change, or lie within an entirely skipped date.
func startOfDate(year int, month time.Month, day int, location *time.Location) time.Time {
	midnight := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	// IANA offsets (including historical local mean time) are within 24 hours.
	cursor := midnight.Add(-24 * time.Hour)
	for {
		local := cursor.In(location)
		_, offset := local.Zone()
		_, end := local.ZoneBounds()
		candidate := midnight.Add(-time.Duration(offset) * time.Second)
		if !candidate.After(cursor) {
			return cursor.UTC()
		}
		if end.IsZero() || !end.After(cursor) || candidate.Before(end) {
			return candidate
		}
		cursor = end
	}
}
