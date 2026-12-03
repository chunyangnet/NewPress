package auth

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

// Measure the real local-file operation, including atomic replacement and
// audit syncs. Fixed iteration counts keep both ledger size and work comparable.
func BenchmarkFileReferralToggleAudit(b *testing.B) {
	hash, err := HashPassword("Referral audit benchmark password 2026")
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{1, 1000, 10000} {
		b.Run(fmt.Sprintf("users=%d", size), func(b *testing.B) {
			f := newReferralAuditFixture(b, hash, "disable")
			// Populate synthetic users before installing a fresh audit baseline.
			f.store.audit = nil
			for id := int64(2); id <= int64(size); id++ {
				u := f.store.users[f.user.ID]
				u.ID, u.Username, u.Email = id, fmt.Sprintf("referral-bench-%d", id), ""
				u.Referral = ReferralData{}
				f.store.users[id] = u
			}
			f.store.nextUserID = int64(size) + 1
			if err := f.store.persistCandidate(context.Background(), f.store.users, f.store.roles, f.store.nextUserID, f.store.nextRoleID, time.Now().UTC(), nil); err != nil {
				b.Fatal(err)
			}
			ledger, err := audit.Open(filepath.Join(filepath.Dir(f.auditPath), "benchmark-audit.jsonl"))
			if err != nil {
				b.Fatal(err)
			}
			if err := ledger.EnsureBaselinePath(audit.FactUsers, f.userPath); err != nil {
				b.Fatal(err)
			}
			f.store.audit = ledger
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := f.store.SetReferralCode(context.Background(), f.user.ID, f.user.Referral.Codes[0].ID, i%2 == 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
