package content

import "context"

type seriesRedirectWriteCheckKey struct{}

// WithSeriesRedirectWriteCheck binds a user initiated series or redirect
// mutation to the request authority that was checked at the HTTP boundary.
// Storage implementations invoke it again after waiting for their lock or
// transaction so revocation and capability changes cannot be bypassed.
func WithSeriesRedirectWriteCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, seriesRedirectWriteCheckKey{}, check)
}

func CheckSeriesRedirectWrite(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(seriesRedirectWriteCheckKey{}).(func(context.Context) error); check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func seriesRedirectCommitContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, contentCommitCheckKey{}, func(current context.Context) error {
		if err := CheckSeriesRedirectWrite(current); err != nil {
			return err
		}
		return checkContentCommit(ctx)
	})
}
