package auth

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func BenchmarkAuthStoreReadLock(b *testing.B) {
	hash, err := HashPassword("Auth lock benchmark fixture")
	if err != nil {
		b.Fatal(err)
	}
	f := newAuthLockFixture(b, false, hash)
	for _, request := range []bool{false, true} {
		for _, operation := range []string{"get-user", "list-users", "get-session"} {
			b.Run(fmt.Sprintf("%s/request=%v", operation, request), func(b *testing.B) {
				sessions := NewMemorySessionStore()
				r := sessionFixture("bench", "reader", f.now)
				p := SessionPolicy{Now: f.now, IdleTTL: 30 * time.Minute, MaxActive: maxActiveSessions, MaxPerIdentity: maxSessionsPerIdentity}
				if err := sessions.Create(b.Context(), r, p); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					ctx := context.Background()
					var cancel context.CancelFunc
					if request {
						ctx, cancel = context.WithCancel(ctx)
					}
					var err error
					switch operation {
					case "get-user":
						_, err = f.store.GetUser(ctx, f.user.ID)
					case "list-users":
						_, err = f.store.ListUsers(ctx, UserQuery{})
					case "get-session":
						_, err = sessions.Get(ctx, r.ID)
					}
					if cancel != nil {
						cancel()
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
