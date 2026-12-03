// Package settingswrite carries request authority through settings persistence.
package settingswrite

import "context"

type accessKey struct{}

// WithAccess binds the original caller to a settings mutation. The callback may
// run with the settings lock held and must not reenter either settings manager.
// Database adapters pass their transaction context for session/account reads.
func WithAccess(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, accessKey{}, check)
}

func Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(accessKey{}).(func(context.Context) error); check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}
