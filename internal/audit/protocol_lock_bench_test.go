package audit

import (
	"path/filepath"
	"testing"
)

// The stable Ready API allows comparing the old and new protocol lock without
// disk writes, queueing, or request-context allocation in the timed section.
func BenchmarkAuditReady(b *testing.B) {
	ledger, err := Open(filepath.Join(b.TempDir(), "audit.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	if err := ledger.Ready(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := ledger.Ready(); err != nil {
			b.Fatal(err)
		}
	}
}
