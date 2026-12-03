package articlewidgets

import "context"

type writeAuthorizationKey struct{}

// WithWriteAuthorization binds a mutation to its original caller and content.
// Checks run after the component lock/read, before a vote or activation is
// persisted, and before a claim invokes the ledger. The callback must not write
// an HTTP response or call this Store. Receipt recording after a successful
// transfer remains recovery work, even if access subsequently changes.
func WithWriteAuthorization(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeAuthorizationKey{}, check)
}

func checkWriteAuthorization(ctx context.Context) error {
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
