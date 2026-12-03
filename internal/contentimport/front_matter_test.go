package contentimport

import (
	"strings"
	"testing"
)

func TestFrontMatterPreservesBoundariesAndLineEndings(t *testing.T) {
	const limit = 64 << 10
	boundary := strings.Repeat("x", limit)
	for _, tc := range []struct {
		source, meta, body string
		ok                 bool
	}{
		{"---\ntitle: A\n---\nbody\n\n", "title: A", "body\n\n", true},
		{"---\r\ntitle: A\r\n---\r\nline\r\n", "title: A\r", "line\r\n", true},
		{"---\n---", "", "", true}, {"---\n" + boundary + "\n---", boundary, "", true},
		{"---\n" + boundary + "x\n---", "", "", false}, {"---\nkey: missing close", "", "", false},
	} {
		meta, body, err := splitFrontMatter(tc.source)
		if tc.ok != (err == nil) || meta != tc.meta || body != tc.body {
			t.Fatalf("length %d: meta=%d body=%d err=%v", len(tc.source), len(meta), len(body), err)
		}
	}
}
