package content

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"
)

func checkPublicSearchStreamChunks(t *testing.T, value string, width int) {
	t.Helper()
	var text publicSearchNormalizer
	data := []byte(value)
	for len(data) > 0 {
		n := min(width, len(data))
		text.write(data[:n])
		// Empty tokens must not discard pending bytes or pending whitespace.
		text.write(nil)
		data = data[n:]
	}
	if got, want := text.finish(), referencePublicSearchNormalize(value); got != want {
		t.Fatalf("chunk width %d, input %q: got %q, want %q", width, value, got, want)
	}
}

func TestPublicSearchStreamChunkBoundaries(t *testing.T) {
	parts := []string{"", " ", " \t\r\n", "plain", "UPPER", "MiXeD", "中文", "É", "\u0130", "\u023a", "\u3000", "\u00a0", "\uFFFD", "\xff", "\xe4", "\xb8\xad", "\xf0\x9f", "\x8c\x90", "\x00"}
	for _, left := range parts {
		for _, middle := range parts {
			for _, right := range parts {
				for _, width := range []int{1, 2, 3, 5, 17} {
					checkPublicSearchStreamChunks(t, left+middle+right, width)
				}
			}
		}
	}
	random := rand.New(rand.NewPCG(20261129, 3154))
	for range 3000 {
		data := make([]byte, random.IntN(257))
		for i := range data {
			data[i] = byte(random.Uint32())
		}
		checkPublicSearchStreamChunks(t, string(data), 1+random.IntN(17))
	}
}

func TestPublicSearchStreamCodePoints(t *testing.T) {
	var chunk strings.Builder
	for c := rune(0); c <= utf8.MaxRune; c++ {
		if c >= 0xD800 && c <= 0xDFFF {
			continue
		}
		chunk.WriteString(" A\t")
		chunk.WriteRune(c)
		chunk.WriteString("B ")
		if c%256 == 255 || c == utf8.MaxRune {
			for _, width := range []int{1, 2, 3, 5, 17} {
				checkPublicSearchStreamChunks(t, chunk.String(), width)
			}
			chunk.Reset()
		}
	}
}

func FuzzPublicSearchStreamChunks(f *testing.F) {
	for _, value := range []string{"", "ASCII BODY", "中\t文 É", "\xe4\xb8\xad", "\xff\xfe\xf0\x9f", "\u023a\u0130\u3000 A"} {
		f.Add(value, uint8(1))
	}
	f.Fuzz(func(t *testing.T, value string, width uint8) {
		if len(value) > 16384 {
			t.Skip()
		}
		checkPublicSearchStreamChunks(t, value, int(width)+1)
	})
}
