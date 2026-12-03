package auth

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"newpress.local/newpress/internal/audit"
)

func TestFileIdentityMutationsWithAudit(t *testing.T) {
	hash, err := HashPassword("Identity audit fixture password")
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"oauth-bind", "oauth-unbind", "admin-unbind", "complete-registration"} {
		t.Run(operation, func(t *testing.T) {
			f := newAuthLockFixture(t, true, hash)
			u := f.user
			journalBefore := authReadBytes(t, f.auditPath)
			var changed User
			var err error
			action, actor := "user.oauth_bound", u.Username
			switch operation {
			case "oauth-bind":
				changed, err = f.store.UpdateOAuthBinding(t.Context(), u.ID, u.Version, "google", strings.Repeat("f", 64))
			case "oauth-unbind":
				action = "user.oauth_unbound"
				changed, err = f.store.UpdateOAuthBinding(t.Context(), u.ID, u.Version, "github", "")
			case "admin-unbind":
				action, actor = "user.oauth_unbound", "admin-auditor"
				changed, err = f.store.UpdateOAuthBinding(t.Context(), u.ID, u.Version, "github", "", actor)
			case "complete-registration":
				action, actor = "user.identity_bound", "self-service"
				changed, err = f.store.BindRegistration(t.Context(), u.ID, u.Version, UserInput{
					Username: u.Username, DisplayName: "Identity completed", Email: "completed@example.test", EmailVerified: true,
					ExternalKey: strings.Repeat("a", 64), OAuthProvider: "github",
					RegistrationKey: strings.Repeat("d", 64), RegistrationDigest: strings.Repeat("e", 64),
				}, "")
			}
			if err != nil {
				t.Fatal("valid identity operation failed with audit enabled", err)
			}
			if changed.Version != u.Version+1 {
				t.Fatal("identity version was not advanced exactly once")
			}
			if err := f.store.Ready(t.Context()); err != nil {
				t.Fatal("mutation left the store unavailable", err)
			}
			ledger, err := audit.Open(f.auditPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := ledger.Ready(); err != nil {
				t.Fatal("reopened audit is not ready", err)
			}
			reopened, err := NewFileUserStore(f.userPath, ledger)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(authUserState(t, f.store), authUserState(t, reopened)) {
				t.Fatal("identity change did not survive reopening")
			}
			var count int
			for _, record := range ledger.Records() {
				if record.Action == action && record.Phase == "commit" {
					count++
					if record.ObjectType != "user" || record.ObjectID != fmt.Sprint(u.ID) || record.Actor != actor {
						t.Fatal("audit has wrong subject or actor", record)
					}
				}
			}
			if count != 1 {
				t.Fatalf("committed identity audit records = %d; want one", count)
			}
			journal := authReadBytes(t, f.auditPath)
			if bytes.Equal(journalBefore, journal) {
				t.Fatal("identity mutation has no durable audit record")
			}
			for _, secret := range []string{f.hash, strings.Repeat("a", 64), strings.Repeat("f", 64), strings.Repeat("d", 64), strings.Repeat("e", 64), "completed@example.test"} {
				if bytes.Contains(journal, []byte(secret)) {
					t.Fatal("identity secret leaked to audit")
				}
			}
			// Stale callers cannot overwrite the successful change or add another event.
			if _, err := reopened.UpdateOAuthBinding(t.Context(), u.ID, u.Version, "microsoft", strings.Repeat("9", 64)); !errors.Is(err, ErrUserVersionConflict) {
				t.Fatal("stale identity version accepted", err)
			}
			if !bytes.Equal(journal, authReadBytes(t, f.auditPath)) {
				t.Fatal("rejected stale mutation appended an audit event")
			}
		})
	}
}
