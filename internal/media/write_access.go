package media

import "context"

type writeAccessKey struct{}

// WithWriteAccess binds a request's authorization check to mutation boundaries.
// The callback must not call back into this Manager: it may run with its lock held.
func WithWriteAccess(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, writeAccessKey{}, check)
}

// CheckWriteAccess lets the reference coordinator reject a request after its
// own lock wait, before scanning references. The Manager checks again at commit.
func CheckWriteAccess(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, ok := ctx.Value(writeAccessKey{}).(func(context.Context) error); ok && check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
