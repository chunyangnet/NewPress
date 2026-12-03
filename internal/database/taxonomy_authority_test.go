package database

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/content"
)

func taxonomyIntegrationPool(t *testing.T, size int32) (context.Context, *pgxpool.Pool, *pgxpool.Pool, string) {
	return taxonomyIntegrationPoolIsolation(t, size, "")
}

func taxonomyIntegrationPoolIsolation(t *testing.T, size int32, isolation string) (context.Context, *pgxpool.Pool, *pgxpool.Pool, string) {
	t.Helper()
	ctx, base := openSetupIntegrationPool(t)
	if err := Migrate(ctx, base); err != nil {
		t.Fatal(err)
	}
	config := base.Config().Copy()
	config.MaxConns, config.MinConns = size, 0
	application := fmt.Sprintf("taxonomy_authority_%d", time.Now().UnixNano())
	config.ConnConfig.RuntimeParams["application_name"] = application
	if isolation != "" {
		config.ConnConfig.RuntimeParams["default_transaction_isolation"] = isolation
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return ctx, base, pool, application
}

func waitTaxonomyPostgresLocks(t *testing.T, ctx context.Context, base *pgxpool.Pool, application string, count int) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var n int
		if err := base.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0`, application).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= count {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("did not observe actual database lock wait", n, count)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}

func taxonomyPGTerm(t *testing.T, r *PostRepository, name string, parent int64) content.Term {
	t.Helper()
	term, err := r.CreateTerm(t.Context(), content.TermInput{Taxonomy: content.TaxonomyCategory, Name: name, Slug: name, ParentID: parent})
	if err != nil {
		t.Fatal(err)
	}
	return term
}

func taxonomyPGMutation(ctx context.Context, r *PostRepository, op string, term content.Term) error {
	in := content.TermInput{Taxonomy: content.TaxonomyCategory, Name: "changed-" + op, Slug: "changed-" + op}
	switch op {
	case "create":
		_, err := r.CreateTerm(ctx, in)
		return err
	case "update":
		_, err := r.UpdateTerm(ctx, term.ID, content.TermMutation{ExpectedVersion: term.Version}, in)
		return err
	default:
		return r.DeleteTerm(ctx, term.ID, content.TermMutation{ExpectedVersion: term.Version})
	}
}

func TestPostgreSQLTaxonomySessionAuthority(t *testing.T) {
	ctx, base, pool, application := taxonomyIntegrationPool(t, 1)
	users := NewUserRepository(pool)
	if err := users.EnsureRoles(ctx, auth.BuiltInRoles()); err != nil {
		t.Fatal(err)
	}
	const password = "Taxonomy authority integration password"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(ctx, auth.UserMutation{Actor: "test"}, auth.UserInput{Username: "taxonomy-editor", DisplayName: "Editor", RoleSlugs: []string{"editor"}, Status: auth.UserStatusActive}, hash)
	if err != nil {
		t.Fatal(err)
	}
	manager, revoker := currencyAuthorityManager(t, pool), currencyAuthorityManager(t, base)
	r := NewPostRepository(pool)
	for _, op := range []string{"create", "update", "delete"} {
		t.Run(op, func(t *testing.T) {
			term := taxonomyPGTerm(t, r, "original-"+op, 0)
			token, _, err := manager.AuthenticateContext(ctx, "taxonomy-"+op, user.Username, password)
			if err != nil {
				t.Fatal(err)
			}
			guard := content.WithTaxonomyWriteCheck(ctx, func(bound context.Context) error {
				p, err := manager.ResolveSession(bound, token)
				if err != nil {
					return err
				}
				if p.UserID != user.ID || !p.Can(auth.CapabilityTaxonomyManage) {
					return auth.ErrSessionForbidden
				}
				return nil
			})
			holder, err := base.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(context.Background())
			if _, err = holder.Exec(ctx, `LOCK TABLE np_terms IN SHARE MODE`); err != nil {
				t.Fatal(err)
			}
			waiting, cancel := context.WithTimeout(guard, 12*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- taxonomyPGMutation(waiting, r, op, term) }()
			waitTaxonomyPostgresLocks(t, ctx, base, application, 1)
			logoutCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			err = revoker.RevokeSessionContext(logoutCtx, token)
			stop()
			if err != nil {
				t.Fatal("logout blocked by pending content transaction", err)
			}
			if err = holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if !errors.Is(err, auth.ErrSessionNotFound) {
				t.Error("revoked transaction was not rejected", err)
			}
			got, err := r.GetTermByID(ctx, term.ID)
			if err != nil || got.Version != term.Version || got.Name != term.Name {
				t.Error("partial term mutation", got, err)
			}
			var n int
			if err = base.QueryRow(ctx, `SELECT count(*) FROM np_terms WHERE slug=$1`, "changed-"+op).Scan(&n); err != nil || n != 0 {
				t.Error("partial created/updated term", n, err)
			}
			// The same one-slot pool must also permit normal final session Touch.
			token, _, err = manager.AuthenticateContext(ctx, "taxonomy-retry-"+op, user.Username, password)
			if err != nil {
				t.Fatal(err)
			}
			retry, stop := context.WithTimeout(guard, 5*time.Second)
			err = taxonomyPGMutation(retry, r, op, term)
			stop()
			if err != nil {
				t.Fatal("one-connection retry failed", err)
			}
		})
	}
}

func TestPostgreSQLTaxonomyLateRollback(t *testing.T) {
	ctx, _, pool, _ := taxonomyIntegrationPool(t, 1)
	r := NewPostRepository(pool)
	for _, op := range []string{"create", "update", "delete"} {
		t.Run(op, func(t *testing.T) {
			term := taxonomyPGTerm(t, r, "late-"+op, 0)
			child := taxonomyPGTerm(t, r, "late-child-"+op, term.ID)
			post, err := r.Create(ctx, content.PostInput{Title: "late post " + op, CategoryIDs: []int64{term.ID, child.ID}})
			if err != nil {
				t.Fatal(err)
			}
			denied := errors.New("late taxonomy rejection")
			reached := false
			guard := content.WithTaxonomyWriteCheck(ctx, func(bound context.Context) error {
				if _, ok := bound.Value(authorizationTransactionKey{}).(authorizationTransaction); !ok {
					return nil
				}
				var changed bool
				if op == "delete" {
					err = authorizationQueries(bound, pool).QueryRow(bound, `SELECT NOT EXISTS(SELECT 1 FROM np_terms WHERE id=$1)`, term.ID).Scan(&changed)
				} else {
					err = authorizationQueries(bound, pool).QueryRow(bound, `SELECT EXISTS(SELECT 1 FROM np_terms WHERE slug=$1)`, "changed-"+op).Scan(&changed)
				}
				if err != nil {
					return err
				}
				if changed {
					reached = true
					return denied
				}
				return nil
			})
			short, stop := context.WithTimeout(guard, 5*time.Second)
			err = taxonomyPGMutation(short, r, op, term)
			stop()
			if !reached || !errors.Is(err, denied) {
				t.Error("missing final transaction-bound check", reached, err)
			}
			got, err := r.GetTermByID(ctx, term.ID)
			if err != nil || got.Version != term.Version || got.Name != term.Name {
				t.Error("term was committed", got, err)
			}
			gotChild, err := r.GetTermByID(ctx, child.ID)
			if err != nil || gotChild.ParentID != term.ID || gotChild.Version != child.Version {
				t.Error("child was reparented", gotChild, err)
			}
			gotPost, err := r.GetByID(ctx, post.ID)
			if err != nil || gotPost.Category != term.Name || len(gotPost.Categories) != 2 {
				t.Error("post relations were committed", gotPost.Categories, err)
			}
			var n int
			if err = pool.QueryRow(ctx, `SELECT count(*) FROM np_terms WHERE slug=$1`, "changed-"+op).Scan(&n); err != nil || n != 0 {
				t.Error("pending term survived", n, err)
			}
		})
	}
}

func TestPostgreSQLTaxonomyConcurrentHierarchy(t *testing.T) {
	testTaxonomyConcurrentHierarchy(t, "")
}

func TestPostgreSQLTaxonomyAlternateIsolation(t *testing.T) {
	for _, isolation := range []string{"repeatable read", "serializable"} {
		t.Run(isolation, func(t *testing.T) { testTaxonomyConcurrentHierarchy(t, isolation) })
	}
}

func testTaxonomyConcurrentHierarchy(t *testing.T, isolation string) {
	t.Helper()
	ctx, base, pool, application := taxonomyIntegrationPoolIsolation(t, 2, isolation)
	r := NewPostRepository(pool)
	a, b := taxonomyPGTerm(t, r, "root-a", 0), taxonomyPGTerm(t, r, "root-b", 0)
	ac, bc := taxonomyPGTerm(t, r, "child-a", a.ID), taxonomyPGTerm(t, r, "child-b", b.ID)
	key := time.Now().UnixNano()
	if _, err := base.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION taxonomy_test_barrier() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.parent_id IS DISTINCT FROM OLD.parent_id THEN PERFORM pg_advisory_xact_lock(%d); END IF; RETURN NEW; END $$; CREATE TRIGGER taxonomy_test_wait BEFORE UPDATE ON np_terms FOR EACH ROW EXECUTE FUNCTION taxonomy_test_barrier()`, key)); err != nil {
		t.Fatal(err)
	}
	holder, err := base.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if _, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for _, move := range []struct {
		term   content.Term
		parent int64
	}{{a, bc.ID}, {b, ac.ID}} {
		go func() {
			_, err := r.UpdateTerm(waiting, move.term.ID, content.TermMutation{ExpectedVersion: move.term.Version}, content.TermInput{Taxonomy: content.TaxonomyCategory, Name: move.term.Name, Slug: move.term.Slug, ParentID: move.parent})
			done <- err
		}()
	}
	waitTaxonomyPostgresLocks(t, ctx, base, application, 2)
	if err = holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	first, second := <-done, <-done
	if !(first == nil && errors.Is(second, content.ErrTermHierarchyConflict) || second == nil && errors.Is(first, content.ErrTermHierarchyConflict)) {
		t.Error("concurrent cross-subtree moves must allow one and reject a cycle", first, second)
	}
	var cycle bool
	if err = base.QueryRow(ctx, `WITH RECURSIVE walk AS (SELECT id,parent_id,ARRAY[id] path,false cycle FROM np_terms UNION ALL SELECT parent.id,parent.parent_id,walk.path||parent.id,parent.id=ANY(walk.path) FROM walk JOIN np_terms parent ON parent.id=walk.parent_id WHERE NOT walk.cycle) SELECT coalesce(bool_or(cycle),false) FROM walk`).Scan(&cycle); err != nil || cycle {
		t.Error("stored hierarchy contains a cycle", cycle, err)
	}
}

func TestPostgreSQLTaxonomyRenameAfterPrimaryDeletion(t *testing.T) {
	ctx, _, pool, _ := taxonomyIntegrationPool(t, 1)
	r := NewPostRepository(pool)
	a, b := taxonomyPGTerm(t, r, "first", 0), taxonomyPGTerm(t, r, "second", 0)
	post, err := r.Create(ctx, content.PostInput{Title: "ordered categories", CategoryIDs: []int64{a.ID, b.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.DeleteTerm(ctx, a.ID, content.TermMutation{ExpectedVersion: a.Version}); err != nil {
		t.Fatal(err)
	}
	b, err = r.UpdateTerm(ctx, b.ID, content.TermMutation{ExpectedVersion: b.Version}, content.TermInput{Taxonomy: content.TaxonomyCategory, Name: "renamed", Slug: b.Slug})
	if err != nil {
		t.Fatal(err)
	}
	var category string
	if err = pool.QueryRow(ctx, `SELECT metadata->>'category' FROM np_posts WHERE id=$1`, post.ID).Scan(&category); err != nil || category != b.Name {
		t.Errorf("stored primary metadata=%q want=%q error=%v", category, b.Name, err)
	}
	got, err := r.GetByID(ctx, post.ID)
	if err != nil || got.Category != b.Name || got.Version != post.Version {
		t.Error("post classification contract", got.Category, got.Version, err)
	}
}

func TestPostgreSQLTaxonomyGateAllowsImplicitTerms(t *testing.T) {
	ctx, base, pool, _ := taxonomyIntegrationPool(t, 1)
	holder, err := base.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(context.Background())
	if err = lockTermTaxonomy(ctx, holder, content.TaxonomyCategory, 0); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	p, err := NewPostRepository(pool).Create(short, content.PostInput{Title: "concurrent import", Category: "implicit while hierarchy locked", TagNames: []string{"implicit-tag"}})
	if err != nil || len(p.Categories) != 1 || len(p.Tags) != 1 {
		t.Fatal("hierarchy gate blocked foreign key key-share locks", err)
	}
}

func TestPostgreSQLTaxonomyDeleteCategoryFallback(t *testing.T) {
	ctx, _, pool, _ := taxonomyIntegrationPool(t, 1)
	r := NewPostRepository(pool)
	a, b := taxonomyPGTerm(t, r, "remove-me", 0), taxonomyPGTerm(t, r, "keep-me", 0)
	var posts []content.Post
	for i, ids := range [][]int64{{a.ID}, {a.ID, b.ID}, {b.ID}} {
		p, err := r.Create(ctx, content.PostInput{Title: fmt.Sprintf("fallback-%d", i), CategoryIDs: ids, TagNames: []string{"kept-tag"}})
		if err != nil {
			t.Fatal(err)
		}
		posts = append(posts, p)
	}
	if err := r.DeleteTerm(ctx, a.ID, content.TermMutation{ExpectedVersion: a.Version}); err != nil {
		t.Fatal(err)
	}
	for i, p := range posts {
		got, err := r.GetByID(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Categories) != 1 || len(got.Tags) != 1 || got.Version != p.Version {
			t.Fatal("deleted unrelated content", got)
		}
		if i == 0 && !got.Categories[0].System || i > 0 && got.Categories[0].ID != b.ID {
			t.Fatal("wrong category fallback", i, got.Categories)
		}
		var stored string
		if err = pool.QueryRow(ctx, `SELECT metadata->>'category' FROM np_posts WHERE id=$1`, p.ID).Scan(&stored); err != nil || stored != got.Category {
			t.Fatal("stored category mismatch", i, stored, err)
		}
	}
}
