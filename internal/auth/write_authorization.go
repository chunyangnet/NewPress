package auth

import (
	"context"
	"time"
)

type writeAuthorizationKey struct{}
type lockedUserReadKey struct{}

// WithWriteAuthorization binds a user mutation to its original caller. The
// callback may resolve a session and read GetUser, but must not mutate this user
// store or retain its context. File stores supply locked reads; SQL adapters
// supply their transaction so authorization does not acquire a second connection.
func WithWriteAuthorization(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeAuthorizationKey{}, check)
}

// WithAccessDeadline adds a final account-link expiry check after the existing
// authorization callback. Preserve the store-supplied locked-read/transaction
// context when invoking that callback: it may itself wait or read the user.
// Callers derive deadline from an entry-time observation plus the link's
// remaining lifetime, keeping elapsed lock and persistence waits on the clock.
func WithAccessDeadline(ctx context.Context, deadline time.Time) context.Context {
	previous, _ := ctx.Value(writeAuthorizationKey{}).(func(context.Context) error)
	return WithWriteAuthorization(ctx, func(bound context.Context) error {
		if previous != nil {
			if err := previous(bound); err != nil {
				return err
			}
		}
		if !time.Now().Before(deadline) {
			return ErrAccessInvalid
		}
		return nil
	})
}

func CheckWriteAuthorization(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(writeAuthorizationKey{}).(func(context.Context) error); check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Caller holds this store's write lock. The binding is visible only while the
// authorization callback runs, avoiding recursive GetUser lock acquisition.
func (store *FileUserStore) checkWriteAuthorizationLocked(ctx context.Context) error {
	if check, _ := ctx.Value(writeAuthorizationKey{}).(func(context.Context) error); check == nil {
		return ctx.Err()
	}
	return CheckWriteAuthorization(context.WithValue(ctx, lockedUserReadKey{}, store))
}
