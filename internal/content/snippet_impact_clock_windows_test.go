package content

import (
	"fmt"
	"syscall"
	"testing"
	"unsafe"
)

// QueryPerformanceCounter measures intervals in ticks at the frequency returned
// by QueryPerformanceFrequency. Resolve both calls before timed operations.
func newSnippetImpactTimer(t *testing.T) (func() int64, float64, string) {
	t.Helper()
	dll := syscall.NewLazyDLL("kernel32.dll")
	counter := dll.NewProc("QueryPerformanceCounter")
	frequency := dll.NewProc("QueryPerformanceFrequency")
	if err := counter.Find(); err != nil {
		t.Fatal(err)
	}
	if err := frequency.Find(); err != nil {
		t.Fatal(err)
	}
	var ticks int64
	if ok, _, err := frequency.Call(uintptr(unsafe.Pointer(&ticks))); ok == 0 || ticks <= 0 {
		t.Fatal("performance counter frequency", err)
	}
	now := func() int64 {
		var value int64
		if ok, _, err := counter.Call(uintptr(unsafe.Pointer(&value))); ok == 0 {
			panic(fmt.Sprintf("performance counter failed: %v", err))
		}
		return value
	}
	return now, float64(ticks), "QueryPerformanceCounter"
}
