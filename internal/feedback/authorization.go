package feedback

import (
	"context"
	"reflect"
	"slices"
	"time"
)

type writeActorKey struct{}

// WithWriteActor binds an interactive command to its original session. A store
// may pass a transaction-bound context to the resolver. The resolver must not
// call this feedback store or write an HTTP response.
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
		if current.ID <= 0 || current.ID != original.ID {
			return Actor{}, ErrForbidden
		}
	}
	if err := ctx.Err(); err != nil {
		return Actor{}, err
	}
	// The next resolution may reuse a role slice. Preserve the authority under
	// which the candidate was prepared so that a later role change is visible.
	current.Roles = slices.Clone(current.Roles)
	return current, nil
}

// RecheckWriteActor validates the prepared board immediately before publishing
// it or returning an idempotent receipt. A role change can alter moderation
// without altering Result, so compare the entire candidate as well. If it
// differs, require a fresh retry instead of publishing already-staged bytes.
func RecheckWriteActor(ctx context.Context, current *Board, slug string, actor Actor, cmd Command, now time.Time, prepared Board, result Result) error {
	fresh, err := ResolveWriteActor(ctx, actor)
	if err != nil {
		return err
	}
	if fresh.Admin != actor.Admin || !slices.Equal(fresh.Roles, actor.Roles) {
		next, checked, err := Mutate(current, slug, fresh, cmd, now)
		if err != nil {
			return err
		}
		if checked != result || !reflect.DeepEqual(next, prepared) {
			return ErrConflict
		}
	}
	return ctx.Err()
}
