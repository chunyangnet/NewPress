package database

import (
	"context"
	"errors"
	"fmt"
	"math"
	"newpress.local/newpress/internal/content"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestPostgreSQLSeries(t *testing.T) {
	dsn := os.Getenv("NEWPRESS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEWPRESS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	r := NewPostRepository(pool)
	stamp := fmt.Sprintf("series-%d", time.Now().UnixNano())
	ids := []int64{}
	var seriesID int64
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		pool.Exec(cleanup, `DELETE FROM np_series WHERE id=$1`, seriesID)
		pool.Exec(cleanup, `DELETE FROM np_outbox WHERE topic='notification.post' AND (payload->>'post_id')::bigint=ANY($1::bigint[])`, ids)
		pool.Exec(cleanup, `DELETE FROM np_posts WHERE id=ANY($1::bigint[])`, ids)
	}()
	posts := []content.Post{}
	for i, status := range []string{content.StatusPublish, content.StatusPrivate, content.StatusPublish, content.StatusFuture} {
		p, err := r.Create(ctx, content.PostInput{Title: status, Slug: fmt.Sprintf("%s-%d", stamp, i), Status: status, PublishedAt: time.Now().Add(time.Duration(i-2) * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		posts = append(posts, p)
		ids = append(ids, p.ID)
	}
	batchIDs := []int64{ids[2], ids[0], ids[2]}
	batch, err := r.GetByIDs(ctx, batchIDs)
	if err != nil || len(batch) != len(batchIDs) {
		t.Fatal("load ordered post batch", batch, err)
	}
	for i, id := range batchIDs {
		want, readErr := r.GetByID(ctx, id)
		if readErr != nil || batch[i].ID != id || !reflect.DeepEqual(batch[i].Categories, want.Categories) || !reflect.DeepEqual(batch[i].Tags, want.Tags) {
			t.Fatalf("batch row %d differs from single read: got=%+v want=%+v err=%v", i, batch[i], want, readErr)
		}
	}
	if missing, readErr := r.GetByIDs(ctx, []int64{ids[0], ids[0] + 999999999}); !errors.Is(readErr, content.ErrNotFound) || missing != nil {
		t.Fatal("missing post batch returned", missing, readErr)
	}
	input := content.SeriesInput{Kind: content.SeriesKindSequence, Status: content.StatusPublish, Title: "系列集成测试", Slug: stamp, CoverURL: "/theme-assets/images/cover-core.svg", PostIDs: []int64{ids[2], ids[1], ids[0], ids[3]}}
	item, err := r.SaveSeries(ctx, 0, content.Mutation{}, input)
	if err != nil {
		t.Fatal(err)
	}
	seriesID = item.ID
	r = NewPostRepository(pool)
	pub, chapters, err := r.PublishedSeries(ctx, stamp)
	if err != nil || len(chapters) != 2 || !slices.Equal(pub.PostIDs, []int64{ids[2], ids[0]}) {
		t.Fatal(pub, chapters, err)
	}
	list, err := r.ListSeries(ctx, content.SeriesQuery{PublicOnly: true, Search: "系列集成测试"})
	if err != nil || list.Total != 1 || list.Items[0].Count() != 2 {
		t.Fatal(list, err)
	}
	list, err = r.ListSeries(ctx, content.SeriesQuery{PublicOnly: true, PostID: ids[1]})
	if err != nil || list.Total != 0 {
		t.Fatal("private membership exposed", list, err)
	}
	input.PostIDs = []int64{ids[0], ids[2]}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.SaveSeries(ctx, item.ID, content.Mutation{ExpectedVersion: item.Version}, input)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	success, conflicts := 0, 0
	for err := range errs {
		if err == nil {
			success++
		} else if errors.Is(err, content.ErrVersionConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatal(success, conflicts)
	}
	current, err := r.GetSeries(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	input.PostIDs = []int64{ids[0], 99999999}
	if _, err = r.SaveSeries(ctx, item.ID, content.Mutation{ExpectedVersion: current.Version}, input); len(content.FieldErrors(err)) == 0 {
		t.Fatal("invalid reference accepted", err)
	}
	after, _ := r.GetSeries(ctx, item.ID)
	if after.Version != current.Version || !slices.Equal(after.PostIDs, current.PostIDs) {
		t.Fatal("transaction partially committed")
	}
	var found bool
	if err = r.WalkMediaSnapshots(ctx, func(s content.MediaSnapshot) error {
		if s.Source == content.MediaSourceSeries && s.PostID == item.ID && s.CoverURL == input.CoverURL {
			found = true
		}
		return nil
	}); err != nil || !found {
		t.Fatal("series cover absent from scan", err)
	}
	if _, err = r.ChangeStatus(ctx, ids[0], content.Mutation{ExpectedVersion: posts[0].Version}, content.StatusPrivate); err != nil {
		t.Fatal(err)
	}
	_, chapters, err = r.PublishedSeries(ctx, stamp)
	if err != nil || len(chapters) != 1 || chapters[0].ID != ids[2] {
		t.Fatal("withdrawal not filtered", err)
	}
	if err = r.DeleteSeries(ctx, item.ID, content.Mutation{ExpectedVersion: current.Version}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.GetByID(ctx, ids[2]); err != nil {
		t.Fatal("article deleted with series", err)
	}
	exhaustion, err := r.SaveSeries(ctx, 0, content.Mutation{}, content.SeriesInput{
		Kind: content.SeriesKindTopic, Status: content.StatusDraft, Title: "version boundary", Slug: stamp + "-version-boundary",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE np_series SET version=$2 WHERE id=$1`, exhaustion.ID, int64(math.MaxInt64-1)); err != nil {
		t.Fatal(err)
	}
	exhaustion, err = r.GetSeries(ctx, exhaustion.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed := exhaustion.SeriesInput
	changed.Title = "must not overflow"
	if _, err = r.SaveSeries(ctx, exhaustion.ID, content.Mutation{ExpectedVersion: exhaustion.Version}, changed); !errors.Is(err, content.ErrVersionConflict) {
		t.Fatalf("series version exhaustion returned %v", err)
	}
	unchanged, err := r.GetSeries(ctx, exhaustion.ID)
	if err != nil || unchanged.Version != exhaustion.Version || unchanged.Title != exhaustion.Title {
		t.Fatalf("version exhaustion changed persisted series: %+v %v", unchanged, err)
	}
	if err = r.DeleteSeries(ctx, exhaustion.ID, content.Mutation{ExpectedVersion: exhaustion.Version}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgreSQLBulkDeleteLocksSeriesBeforePosts(t *testing.T) {
	dsn := os.Getenv("NEWPRESS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEWPRESS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	r := NewPostRepository(pool)
	prefix := fmt.Sprintf("series-delete-lock-%d", time.Now().UnixNano())
	post, err := r.Create(ctx, content.PostInput{Title: prefix, Slug: prefix, Status: content.StatusTrash})
	if err != nil {
		t.Fatal(err)
	}
	series, err := r.SaveSeries(ctx, 0, content.Mutation{}, content.SeriesInput{
		Kind: content.SeriesKindTopic, Status: content.StatusDraft, Title: prefix, Slug: prefix, PostIDs: []int64{post.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = pool.Exec(cleanup, `DELETE FROM np_series WHERE id=$1`, series.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM np_outbox WHERE topic='notification.post' AND (payload->>'post_id')::bigint=$1`, post.ID)
		_, _ = pool.Exec(cleanup, `DELETE FROM np_posts WHERE id=$1`, post.ID)
	}()

	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	var lockedSeriesID int64
	if err = blocker.QueryRow(ctx, `SELECT id FROM np_series WHERE id=$1 FOR UPDATE`, series.ID).Scan(&lockedSeriesID); err != nil || lockedSeriesID != series.ID {
		t.Fatalf("lock series row: id=%d err=%v", lockedSeriesID, err)
	}
	done := make(chan error, 1)
	go func() {
		_, deleteErr := r.BulkChangeStatus(ctx, content.BulkStatusChange{
			Status: content.StatusTrash, Delete: true, Actor: "series-lock-test",
			Items: []content.BulkMutation{{ID: post.ID, ExpectedVersion: post.Version}},
		})
		done <- deleteErr
	}()

	waiting := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if err = pool.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock'
			  AND query LIKE '%FROM np_series s%' AND query LIKE '%FOR UPDATE OF s%'
		)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		t.Fatal("bulk delete did not wait on the affected series row before taking post locks")
	}
	probe, stopProbe := context.WithTimeout(ctx, time.Second)
	var sharedPostID int64
	err = blocker.QueryRow(probe, `SELECT id FROM np_posts WHERE id=$1 FOR SHARE`, post.ID).Scan(&sharedPostID)
	stopProbe()
	if err != nil || sharedPostID != post.ID {
		t.Fatalf("bulk delete locked the post before the series row: id=%d err=%v", sharedPostID, err)
	}
	if err = blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("bulk delete failed to resume after releasing series lock:", ctx.Err())
	}
	if _, err = r.GetByID(ctx, post.ID); !errors.Is(err, content.ErrNotFound) {
		t.Fatalf("bulk delete left post present: %v", err)
	}
}

func TestPostgreSQLSeriesRedirectWritesRollbackOnFinalAuthorityCheck(t *testing.T) {
	dsn := os.Getenv("NEWPRESS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("NEWPRESS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	r := NewPostRepository(pool)
	prefix := fmt.Sprintf("series-authority-%d", time.Now().UnixNano())
	var postID, seriesID, redirectID int64
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if seriesID > 0 {
			_, _ = pool.Exec(cleanup, `DELETE FROM np_series WHERE id=$1`, seriesID)
		}
		if redirectID > 0 {
			_, _ = pool.Exec(cleanup, `DELETE FROM np_content_redirects WHERE id=$1`, redirectID)
		}
		if postID > 0 {
			_, _ = pool.Exec(cleanup, `DELETE FROM np_outbox WHERE topic='notification.post' AND (payload->>'post_id')::bigint=$1`, postID)
			_, _ = pool.Exec(cleanup, `DELETE FROM np_posts WHERE id=$1`, postID)
		}
	}()
	post, err := r.Create(ctx, content.PostInput{Title: prefix, Slug: prefix, Status: content.StatusPublish})
	if err != nil {
		t.Fatal(err)
	}
	postID = post.ID
	seriesInput := content.SeriesInput{Kind: content.SeriesKindTopic, Status: content.StatusDraft, Title: prefix, Slug: prefix, PostIDs: []int64{post.ID}}
	redirectInput := content.RedirectInput{Path: "/authority-" + prefix + "/", PostID: post.ID}
	revoked := errors.New("authority revoked before commit")
	deniedContext := func() (context.Context, *int) {
		checks := new(int)
		return content.WithSeriesRedirectWriteCheck(ctx, func(context.Context) error {
			*checks++
			if *checks == 3 {
				return revoked
			}
			return nil
		}), checks
	}
	seriesCtx, seriesChecks := deniedContext()
	if _, err = r.SaveSeries(seriesCtx, 0, content.Mutation{}, seriesInput); !errors.Is(err, revoked) || *seriesChecks != 3 {
		t.Fatalf("series create did not roll back at final authority check: checks=%d err=%v", *seriesChecks, err)
	}
	seriesList, err := r.ListSeries(ctx, content.SeriesQuery{Search: prefix})
	if err != nil || seriesList.Total != 0 {
		t.Fatalf("revoked series create persisted: total=%d err=%v", seriesList.Total, err)
	}
	redirectCtx, redirectChecks := deniedContext()
	if _, err = r.SaveRedirect(redirectCtx, 0, content.Mutation{}, redirectInput); !errors.Is(err, revoked) || *redirectChecks != 3 {
		t.Fatalf("redirect create did not roll back at final authority check: checks=%d err=%v", *redirectChecks, err)
	}
	redirectList, err := r.ListRedirects(ctx, content.RedirectQuery{Search: redirectInput.Path})
	if err != nil || redirectList.Total != 0 {
		t.Fatalf("revoked redirect create persisted: total=%d err=%v", redirectList.Total, err)
	}
	series, err := r.SaveSeries(ctx, 0, content.Mutation{}, seriesInput)
	if err != nil {
		t.Fatal(err)
	}
	seriesID = series.ID
	redirect, err := r.SaveRedirect(ctx, 0, content.Mutation{}, redirectInput)
	if err != nil {
		t.Fatal(err)
	}
	redirectID = redirect.ID
	changedSeries := seriesInput
	changedSeries.Description = "changed"
	seriesCtx, seriesChecks = deniedContext()
	if _, err = r.SaveSeries(seriesCtx, series.ID, content.Mutation{ExpectedVersion: series.Version}, changedSeries); !errors.Is(err, revoked) || *seriesChecks != 3 {
		t.Fatalf("series update did not roll back at final authority check: checks=%d err=%v", *seriesChecks, err)
	}
	unchangedSeries, err := r.GetSeries(ctx, series.ID)
	if err != nil || unchangedSeries.Version != series.Version || unchangedSeries.Description != series.Description {
		t.Fatalf("revoked series update persisted: item=%+v err=%v", unchangedSeries, err)
	}
	changedRedirect := redirectInput
	changedRedirect.Path += "updated/"
	redirectCtx, redirectChecks = deniedContext()
	if _, err = r.SaveRedirect(redirectCtx, redirect.ID, content.Mutation{ExpectedVersion: redirect.Version}, changedRedirect); !errors.Is(err, revoked) || *redirectChecks != 3 {
		t.Fatalf("redirect update did not roll back at final authority check: checks=%d err=%v", *redirectChecks, err)
	}
	unchangedRedirect, err := r.GetRedirect(ctx, redirect.ID)
	if err != nil || unchangedRedirect.Version != redirect.Version || unchangedRedirect.Path != redirect.Path {
		t.Fatalf("revoked redirect update persisted: item=%+v err=%v", unchangedRedirect, err)
	}
	seriesCtx, seriesChecks = deniedContext()
	if err = r.DeleteSeries(seriesCtx, series.ID, content.Mutation{ExpectedVersion: series.Version}); !errors.Is(err, revoked) || *seriesChecks != 3 {
		t.Fatalf("series delete did not roll back at final authority check: checks=%d err=%v", *seriesChecks, err)
	}
	redirectCtx, redirectChecks = deniedContext()
	if err = r.DeleteRedirect(redirectCtx, redirect.ID, content.Mutation{ExpectedVersion: redirect.Version}); !errors.Is(err, revoked) || *redirectChecks != 3 {
		t.Fatalf("redirect delete did not roll back at final authority check: checks=%d err=%v", *redirectChecks, err)
	}
	if _, err = r.GetSeries(ctx, series.ID); err != nil {
		t.Fatalf("revoked series delete persisted: %v", err)
	}
	if _, err = r.GetRedirect(ctx, redirect.ID); err != nil {
		t.Fatalf("revoked redirect delete persisted: %v", err)
	}
}
