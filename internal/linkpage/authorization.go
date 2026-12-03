package linkpage

import "context"

type writeActorKey struct{}

// WithWriteActor binds an interactive write to its original session. Stores
// resolve it after acquiring their lock and before publishing a result.
// A resolver must not call this store or write an HTTP response. Database
// stores may supply a transaction-bound context to reuse the held connection.
func WithWriteActor(ctx context.Context, resolve func(context.Context) (Actor, error)) context.Context {
	return context.WithValue(ctx, writeActorKey{}, resolve)
}

func ResolveWriteActor(ctx context.Context, original Actor) (Actor, error) {
	if err := ctx.Err(); err != nil {
		return Actor{}, err
	}
	current := original
	if resolve, _ := ctx.Value(writeActorKey{}).(func(context.Context) (Actor, error)); resolve != nil {
		var err error
		current, err = resolve(ctx)
		if err != nil {
			return Actor{}, err
		}
		if current.ID != original.ID {
			return Actor{}, ErrForbidden
		}
	}
	// Every link-page command, including replay, requires an administrator.
	if current.ID <= 0 || !current.Admin {
		return Actor{}, ErrForbidden
	}
	return current, ctx.Err()
}
