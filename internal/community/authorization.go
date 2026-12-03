package community

import (
	"context"
	"errors"
	"time"
)

type writeActorKey struct{}

// WithWriteActor binds an interactive command to its original session. The
// resolver may use a transaction-bound context provided by a storage adapter.
// It must not call this community store or write an HTTP response.
func WithWriteActor(ctx context.Context, resolve func(context.Context) (Actor, error)) context.Context {
	return context.WithValue(ctx, writeActorKey{}, resolve)
}

// WriteRejectedError identifies an authorization rejection before any metadata
// commit. Upload may safely reconcile its staged object after this error.
type WriteRejectedError struct{ Err error }

func (e *WriteRejectedError) Error() string { return e.Err.Error() }
func (e *WriteRejectedError) Unwrap() error { return e.Err }

func rejectWrite(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &WriteRejectedError{Err: err}
}

func ResolveWriteActor(ctx context.Context, original Actor) (Actor, error) {
	if err := ctx.Err(); err != nil {
		return Actor{}, err
	}
	resolve, _ := ctx.Value(writeActorKey{}).(func(context.Context) (Actor, error))
	if resolve == nil {
		return original, nil
	}
	current, err := resolve(ctx)
	if err != nil {
		return Actor{}, rejectWrite(err)
	}
	if err := ctx.Err(); err != nil {
		return Actor{}, err
	}
	if current.ID <= 0 || current.ID != original.ID {
		return Actor{}, rejectWrite(ErrForbidden)
	}
	return current, nil
}

// RecheckWriteActor runs at the commit boundary while the current circle is
// still locked. A changed site role is evaluated against the same command and
// circle roles, so a demoted administrator can still act as a circle member.
func RecheckWriteActor(ctx context.Context, current *Circle, slug string, actor Actor, cmd Command, now time.Time, prepared Result) error {
	fresh, err := ResolveWriteActor(ctx, actor)
	if err != nil {
		return err
	}
	if fresh != actor {
		_, result, err := Mutate(current, slug, fresh, cmd, now)
		if err != nil {
			return rejectWrite(err)
		}
		// ReplyPage depends on visibility, and is also saved in the receipt.
		// Require a fresh retry if changing authority changes the result.
		if result != prepared {
			return rejectWrite(ErrConflict)
		}
	}
	return ctx.Err()
}
