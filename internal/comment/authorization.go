package comment

import "context"

type writeAuthorizationKey struct{}

// WithWriteAuthorization binds an interactive mutation to its original caller.
// Stores check after lock waits and immediately before committing. The callback
// must not call this comment store or write an HTTP response. Background work
// without an interactive guard retains its existing context checks.
func WithWriteAuthorization(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeAuthorizationKey{}, check)
}

// CheckWriteAuthorization is also used by transactional storage adapters. They
// may pass a derived context that lets the callback reuse their connection.
func CheckWriteAuthorization(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(writeAuthorizationKey{}).(func(context.Context) error); check != nil {
		if err := check(ctx); err != nil {
			return err
		}
		return ctx.Err()
	}
	return nil
}
