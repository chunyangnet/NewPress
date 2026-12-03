package content

import "context"

type taxonomyWriteCheckKey struct{}

// WithTaxonomyWriteCheck binds an interactive taxonomy mutation to its original
// authority. The check may run with a content lock or database transaction held;
// it must use the supplied context and must not enter the content store again.
// Trusted imports and setup calls may omit it.
func WithTaxonomyWriteCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, taxonomyWriteCheckKey{}, check)
}

func CheckTaxonomyWrite(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, _ := ctx.Value(taxonomyWriteCheckKey{}).(func(context.Context) error); check != nil {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func taxonomyCommitContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, contentCommitCheckKey{}, func(current context.Context) error {
		if err := CheckTaxonomyWrite(current); err != nil {
			return err
		}
		return checkContentCommit(ctx)
	})
}
