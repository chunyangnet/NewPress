package waf

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignaturesAndBenignRequests(t *testing.T) {
	for _, tc := range []struct{ name, path, query, body, agent, rule string }{
		{"union", "/search", "q=1+UNION+SELECT+password+FROM+users", "", "", "sqli"},
		{"comment obfuscation", "/search", "q=union/**/select+password", "", "", "sqli"},
		{"encoded xss", "/", "q=%253Cscript%253Ealert(1)%253C/script%253E", "", "", "xss"},
		{"json escapes", "/", "", `{"x":"\u003cscript\u003ealert(1)"}`, "", "xss"},
		{"encoded traversal", "/download", "file=%252e%252e%252fetc/passwd", "", "", "traversal"},
		{"shell", "/", "q=%3Bcurl+example.invalid", "", "", "command"},
		{"git", "/.git/config", "", "", "", "sensitive"},
		{"env", "/.env.local", "", "", "", "sensitive"},
		{"scanner", "/", "", "", "sqlmap/1", "scanner"},
		{"normal query", "/search", "q=hello+world", "", "Mozilla/5.0", ""},
		{"normal quote", "/comments", "", `{"text":"It's a beautiful day. Select a favorite photo."}`, "", ""},
		{"normal html", "/comments", "", `{"text":"<p>你好</p>"}`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Evaluate(Defaults(), Input{IP: "203.0.113.1", Method: "GET", Path: tc.path, Query: tc.query, Body: tc.body, UserAgent: tc.agent}, time.Now())
			if d.RuleID != tc.rule {
				t.Fatalf("got %+v, expected %s", d, tc.rule)
			}
		})
	}
}

func TestModesAccessPriorityExpiryAndCustom(t *testing.T) {
	s := Defaults()
	now := time.Now()
	input := Input{IP: "203.0.113.1", Method: "GET", Path: "/.env"}
	s.Access = []AccessEntry{{Network: "203.0.113.0/24", Action: "allow"}}
	if got := Evaluate(s, input, now); got.Action != "allow" {
		t.Fatal(got)
	}
	s.Access = append(s.Access, AccessEntry{Network: "203.0.113.1", Action: "deny", Expires: now.Add(time.Hour)})
	if got := Evaluate(s, input, now); got.RuleID != "ip-deny" || got.Action != "block" {
		t.Fatal(got)
	}
	s.Mode = "observe"
	if got := Evaluate(s, input, now); got.Action != "log" {
		t.Fatal(got)
	}
	s.Access = s.Access[1:]
	if got := Evaluate(s, Input{IP: input.IP, Path: "/"}, now.Add(2*time.Hour)); got.Action != "allow" {
		t.Fatal(got)
	}
	s.Access = nil
	s.Mode = "block"
	s.Custom = []CustomRule{{ID: "test", Name: "test", Target: "path", Operator: "prefix", Value: "/", Action: "log", Enabled: true}}
	if got := Evaluate(s, input, now); got.Action != "block" || got.RuleID != "sensitive" {
		t.Fatal("log rule skipped builtins", got)
	}
	s.Rules["sensitive"] = false
	if got := Evaluate(s, input, now); got.Action != "log" || got.RuleID != "custom:test" {
		t.Fatal(got)
	}
}

func TestBodyInspectionRestoresBytesAndBounds(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=test"} {
		body := strings.Repeat("a", 200) + "<script>"
		r := httptest.NewRequest("POST", "https://example.test/", strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		in := readInput(r, "203.0.113.1", 64)
		received, err := io.ReadAll(r.Body)
		if err != nil || string(received) != body {
			t.Fatal("body was changed", err)
		}
		if strings.HasPrefix(contentType, "multipart/") {
			if in.Body != "" || in.Boundary != "" {
				t.Fatal(in)
			}
		} else if len(in.Body) != 64 || in.Boundary == "" {
			t.Fatal(in)
		}
	}
}

func TestSettingsRejectInvalidNetworksDuplicatesAndFields(t *testing.T) {
	s := Defaults()
	s.Access = []AccessEntry{{Network: "203.0.113.1", Action: "deny"}, {Network: "203.0.113.1/32", Action: "allow"}}
	if Validate(s) == nil {
		t.Fatal("duplicate canonical network allowed")
	}
	s = Defaults()
	s.Access = []AccessEntry{{Network: "invalid", Action: "deny"}}
	if Validate(s) == nil {
		t.Fatal("invalid address allowed")
	}
	s = Defaults()
	s.RatePerMinute = 0
	if Validate(s) == nil {
		t.Fatal("unbounded rate allowed")
	}
	s = Defaults()
	s.Custom = []CustomRule{{ID: "one", Name: "x", Target: "path", Operator: "regex", Value: ".*", Action: "allow"}}
	if Validate(s) == nil {
		t.Fatal("unsupported rule allowed")
	}
	if Validate(Defaults()) != nil {
		t.Fatal("defaults invalid")
	}
}
