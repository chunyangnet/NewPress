package waf

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type EventFilter struct {
	Country, Severity, Rule, Method, Path string
	Hour, Since, Until                    time.Time
}

func ParseEventFilter(query url.Values) (EventFilter, error) {
	f := EventFilter{Country: query.Get("country"), Severity: query.Get("severity"), Rule: query.Get("rule"), Method: query.Get("method"), Path: query.Get("path")}
	invalid := errors.New("invalid WAF event filter")
	if f.Country != "" && f.Country != "unknown" && (len(f.Country) != 2 || !strings.Contains(geoCountryCodes, " "+f.Country+" ")) {
		return f, invalid
	}
	if f.Severity != "" && f.Severity != "critical" && f.Severity != "high" && f.Severity != "medium" && f.Severity != "low" || len(f.Rule) > 64 || len(f.Path) > 512 || len(f.Method) > 32 {
		return f, invalid
	}
	if value := query.Get("hour"); value != "" {
		hour, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return f, invalid
		}
		f.Hour = hour.Truncate(time.Hour)
	}
	for _, target := range []struct {
		key   string
		value *time.Time
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if value := query.Get(target.key); value != "" {
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 || n > 253402300799000 {
				return f, invalid
			}
			*target.value = time.UnixMilli(n)
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return f, invalid
	}
	return f, nil
}

func (f EventFilter) Matches(e Event) bool {
	country := e.CountryCode
	if country == "" {
		country = "unknown"
	}
	return (f.Country == "" || f.Country == country) && (f.Severity == "" || f.Severity == e.Severity) &&
		(f.Rule == "" || f.Rule == e.RuleID) && (f.Method == "" || f.Method == e.Method) && (f.Path == "" || f.Path == e.Path) &&
		(f.Hour.IsZero() || e.Time.Truncate(time.Hour).Equal(f.Hour)) && (f.Since.IsZero() || !e.Time.Before(f.Since)) && (f.Until.IsZero() || e.Time.Before(f.Until))
}
