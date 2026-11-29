//go:build !windows

package content

import (
	"testing"
	"time"
)

func newSnippetImpactTimer(t *testing.T) (func() int64, float64, string) {
	t.Helper()
	start := time.Now()
	return func() int64 { return time.Since(start).Nanoseconds() }, 1e9, "Go monotonic elapsed"
}
