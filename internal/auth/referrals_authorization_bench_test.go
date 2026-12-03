package auth

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

// Identical guarded workload for the before/after overlay comparison. The old
// store ignores the callback; this measures the cost of closing that gap, with
// real file-backed sessions and audited user writes. Setup is outside timing.
func BenchmarkFileReferralSessionAuthority(b *testing.B) {
	const password = "Referral authority benchmark password 2026"
	hash, err := HashPassword(password)
	if err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{1, 1000, 10000} {
		b.Run(fmt.Sprintf("users=%d", size), func(b *testing.B) {
			f := newReferralAuditFixture(b, hash, "disable")
			f.store.audit = nil
			for id := int64(2); id <= int64(size); id++ {
				u := f.store.users[f.user.ID]
				u.ID, u.Username, u.Email = id, fmt.Sprintf("authority-bench-%d", id), ""
				u.Referral = ReferralData{}
				f.store.users[id] = u
			}
			f.store.nextUserID = int64(size) + 1
			if err := f.store.persistCandidate(b.Context(), f.store.users, f.store.roles, f.store.nextUserID, f.store.nextRoleID, time.Now().UTC(), nil); err != nil {
				b.Fatal(err)
			}
			ledger, err := audit.Open(filepath.Join(filepath.Dir(f.auditPath), "authority-benchmark.jsonl"))
			if err != nil {
				b.Fatal(err)
			}
			if err := ledger.EnsureBaselinePath(audit.FactUsers, f.userPath); err != nil {
				b.Fatal(err)
			}
			f.store.audit = ledger
			sessions, err := NewFileSessionStore(filepath.Join(filepath.Dir(f.userPath), "sessions.json"))
			if err != nil {
				b.Fatal(err)
			}
			manager, err := NewWithContext(b.Context(), Config{Users: f.store, Sessions: sessions})
			if err != nil {
				b.Fatal(err)
			}
			token, _, err := manager.AuthenticateContext(b.Context(), "benchmark", f.user.Username, password)
			if err != nil {
				b.Fatal(err)
			}
			ctx := WithWriteAuthorization(b.Context(), func(ctx context.Context) error {
				_, err := manager.ResolveSession(ctx, token)
				return err
			})
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := f.store.SetReferralCode(ctx, f.user.ID, f.user.Referral.Codes[0].ID, i%2 == 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
