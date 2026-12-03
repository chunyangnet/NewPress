package virtualcurrency

import "context"

type writeAuthorizationKey struct{}

// WithWriteAuthorization binds an interactive currency mutation to its original
// caller. Stores recheck after waiting and preparing a write, immediately before
// publishing it. The callback must not call this currency store or write an HTTP
// response. Trusted issuance and recovery contexts need no interactive guard.
func WithWriteAuthorization(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeAuthorizationKey{}, check)
}

// CheckWriteAuthorization is exported for storage adapters. The supplied context
// may carry the adapter's transaction so authorization can reuse its connection.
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
