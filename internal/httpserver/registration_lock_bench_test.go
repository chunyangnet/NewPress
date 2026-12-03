package httpserver

import "testing"

// This measures only uncontended runtime admission, not HTTP or registration
// throughput. Keep the same source compilable with the original sync.Mutex.
func BenchmarkRegistrationRuntimeLock(b *testing.B) {
	var rt registrationRuntime
	rt.mu.Lock()
	rt.mu.Unlock()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rt.mu.Lock()
		rt.mu.Unlock()
	}
}
