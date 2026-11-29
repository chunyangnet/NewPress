package content

import (
	"strings"
	"testing"
)

func TestPublicSearchSuffixTransitions(t *testing.T) {
	// Exercise whitespace around copied runs, length-changing case folds, and
	// valid replacement runes adjacent to incomplete and invalid UTF-8 bytes.
	parts := []string{"", " ", "  ", "\t\r\n", "\u00a0", "\u3000", "plain", "UPPER", "MiXeD", "中文", "É", "\u0130", "\u023a", "\u212a", "\uFFFD", "\xff", "\xe4\xb8", "\x00"}
	for _, prefix := range []string{"", "prefix", "prefix ", "  prefix "} {
		for _, left := range parts {
			for _, middle := range parts {
				for _, right := range parts {
					value := prefix + left + middle + right
					got, want := NormalizePublicSearchText(value), referencePublicSearchNormalize(value)
					if got != want || NormalizePublicSearchText(got) != got {
						t.Fatalf("input %q: got %q, want %q", value, got, want)
					}
				}
			}
		}
	}
}

func BenchmarkPublicSearchConversionNormalization(b *testing.B) {
	for _, fixture := range []struct{ name, text string }{
		{"upper-ascii", "ARTICLE TITLE EDITOR"},
		{"upper-unicode", "ÉCLAIR İSTANBUL KELVIN ȺȾ"},
		{"changed-long", "TITLE " + strings.Repeat("plain 中文 words ", 512) + " END"},
		{"mixed-spaces", "  中文\t\tA\u3000 B \r\n C\u00a0 "},
		{"invalid", "prefix \xff\xfe a\xe4\xb8 end \uFFFD"},
		{"all-spaces", strings.Repeat(" \t\u3000", 64)},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			want := referencePublicSearchNormalize(fixture.text)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if NormalizePublicSearchText(fixture.text) != want {
					b.Fatal("normalization changed")
				}
			}
		})
	}
}
