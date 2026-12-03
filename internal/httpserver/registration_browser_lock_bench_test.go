package httpserver

import "testing"

// Measure complete per-browser admission and retirement, including each new
// entry and returned release function. This is not a password or HTTP benchmark.
func BenchmarkRegistrationBrowserAdmission(b *testing.B) {
	var browsers registrationBrowsers
	ctx := b.Context()
	release, err := browsers.acquire(ctx, "synthetic-browser-digest")
	if err != nil {
		b.Fatal(err)
	}
	release()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		release, err := browsers.acquire(ctx, "synthetic-browser-digest")
		if err != nil {
			b.Fatal(err)
		}
		release()
	}
	b.StopTimer()
	if browsers.total != 0 || len(browsers.entries) != 0 {
		b.Fatal("benchmark retained browser admissions")
	}
}
