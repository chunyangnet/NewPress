package engagement

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
)

func targetReadFixture(t testing.TB, count int) *FileStore {
	t.Helper()
	s, err := NewFileStore("")
	if err != nil {
		t.Fatal(err)
	}
	d := document{Version: 1, Entries: make([]Entry, 0, count*3)}
	at := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for i := range count {
		user := int64(i + 2)
		d.Entries = append(d.Entries,
			Entry{UserID: user, TargetID: 1, Kind: Follow, CreatedAt: at.Add(time.Duration(i) * time.Second)},
			Entry{UserID: user, TargetID: 1, Kind: Like, CreatedAt: at},
			Entry{UserID: user, TargetID: 2, Kind: Bookmark, Collection: "稍后阅读", CreatedAt: at},
		)
	}
	rng := rand.New(rand.NewPCG(11, 30))
	rng.Shuffle(len(d.Entries), func(i, j int) { d.Entries[i], d.Entries[j] = d.Entries[j], d.Entries[i] })
	if err := s.persist(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return s
}

func referenceFollowers(s *FileStore, after int64, limit int) []Entry {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	items := []Entry{}
	for _, e := range s.data.Entries {
		if e.Kind == Follow && e.TargetID == 1 && e.UserID > after {
			items = append(items, e)
		}
	}
	slices.SortFunc(items, func(a, b Entry) int {
		if a.UserID < b.UserID {
			return -1
		}
		if a.UserID > b.UserID {
			return 1
		}
		return 0
	})
	return items[:min(len(items), limit)]
}

func TestEngagementTargetReadsMatchStoredRelationships(t *testing.T) {
	s := targetReadFixture(t, 501)
	for _, after := range []int64{0, 2, 301, 502, math.MaxInt64} {
		for _, limit := range []int{-1, 0, 1, 17, 100, 200, 201, math.MaxInt} {
			got, err := s.Followers(t.Context(), 1, after, limit)
			if want := referenceFollowers(s, after, limit); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("cursor=%d limit=%d: got=%v want=%v error=%v", after, limit, got, want, err)
			}
		}
	}
	for _, kind := range []string{Bookmark, Like, Follow} {
		for _, user := range []int64{0, 1, 2, 301, 503} {
			ids := []int64{2, 1, 9999}
			want := make([]State, len(ids))
			for i, id := range ids {
				want[i].TargetID = id
				for _, e := range s.data.Entries {
					if e.Kind == kind && e.TargetID == id {
						want[i].Count++
						if e.UserID == user {
							want[i].Active, want[i].Collection = true, e.Collection
						}
					}
				}
			}
			got, err := s.States(t.Context(), user, kind, ids)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("user=%d kind=%s: got=%v want=%v error=%v", user, kind, got, want, err)
			}
		}
	}
	page, _ := s.Followers(t.Context(), 1, 0, 1)
	page[0].UserID = 9999
	page[0].CreatedAt = time.Time{}
	fresh, _ := s.Followers(t.Context(), 1, 0, 1)
	if !reflect.DeepEqual(fresh, referenceFollowers(s, 0, 1)) {
		t.Fatal("caller mutated a stored relationship")
	}
}

func readAllFollowers(t testing.TB, s *FileStore, count int) {
	t.Helper()
	ctx := context.Background()
	var after int64
	seen := 0
	for {
		page, err := s.Followers(ctx, 1, after, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page {
			states, err := s.States(ctx, entry.UserID, Follow, []int64{1})
			if err != nil || len(states) != 1 || !states[0].Active || states[0].Count != count || entry.UserID <= after {
				t.Fatal("lost or repeated an eligible follower", entry, states, err)
			}
			after = entry.UserID
			seen++
		}
		if len(page) < 100 {
			break
		}
	}
	if seen != count {
		t.Fatalf("read %d of %d followers", seen, count)
	}
}

func TestEngagementFanoutReadAllocationBudget(t *testing.T) {
	s := targetReadFixture(t, 6000)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	readAllFollowers(t, s, 6000)
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("6000 recipient reads / 18000 relationships allocated %d bytes", allocated)
	if allocated > 8<<20 {
		t.Fatalf("read fanout allocated %d bytes; 8 MiB budget exceeded", allocated)
	}
}

func TestEngagementTargetReadsFollowCommittedChanges(t *testing.T) {
	s := targetReadFixture(t, 2)
	ctx := t.Context()
	set := func(input Input) {
		t.Helper()
		if err := s.Set(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	set(Input{UserID: 2, TargetID: 2, Kind: Bookmark, Collection: "开发", Active: true})
	states, _ := s.States(ctx, 2, Bookmark, []int64{2})
	if len(states) != 1 || states[0].Collection != "开发" || states[0].Count != 2 {
		t.Fatal("collection update lost", states)
	}
	set(Input{UserID: 2, TargetID: 1, Kind: Follow, Active: false})
	page, _ := s.Followers(ctx, 1, 0, 100)
	if len(page) != 1 || page[0].UserID != 3 {
		t.Fatal("unfollow not reflected", page)
	}
	merge := []Input{{UserID: 4, TargetID: 1, Kind: Follow, Active: true}}
	if _, err := s.Merge(ctx, 4, merge, true); err != nil {
		t.Fatal(err)
	}
	preview, _ := s.Followers(ctx, 1, 0, 100)
	if !reflect.DeepEqual(preview, page) {
		t.Fatal("preview changed relationships")
	}
	if _, err := s.Merge(ctx, 4, merge, false); err != nil {
		t.Fatal(err)
	}
	page, _ = s.Followers(ctx, 1, 0, 100)
	if len(page) != 2 || page[0].UserID != 3 || page[1].UserID != 4 {
		t.Fatal("merge lost or reordered followers", page)
	}
	file := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(file, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Join(file, "engagement.json")
	if err := s.Set(ctx, Input{UserID: 2, TargetID: 2, Kind: Bookmark, Collection: "未保存", Active: true}); err == nil {
		t.Fatal("collection update accepted an invalid destination")
	}
	states, err := s.States(ctx, 2, Bookmark, []int64{2})
	if err != nil || len(states) != 1 || states[0].Collection != "开发" || states[0].Count != 2 {
		t.Fatal("failed collection update changed committed state", states, err)
	}
	if err := s.Set(ctx, Input{UserID: 3, TargetID: 1, Kind: Follow, Active: false}); err == nil {
		t.Fatal("invalid destination accepted")
	}
	fresh, _ := s.Followers(ctx, 1, 0, 100)
	if !reflect.DeepEqual(fresh, page) {
		t.Fatal("failed write advanced relationships")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Followers(cancelled, 1, 0, 100); !errors.Is(err, context.Canceled) {
		t.Fatal("follower cancellation lost", err)
	}
	if _, err := s.States(cancelled, 3, Follow, []int64{1}); !errors.Is(err, context.Canceled) {
		t.Fatal("state cancellation lost", err)
	}
}

func TestEngagementFollowersSurviveReopen(t *testing.T) {
	s := targetReadFixture(t, 13)
	s.path = filepath.Join(t.TempDir(), "engagement.json")
	if err := s.persist(t.Context(), s.data); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewFileStore(s.path)
	if err != nil {
		t.Fatal(err)
	}
	page, err := reopened.Followers(t.Context(), 1, 7, 4)
	if want := referenceFollowers(s, 7, 4); err != nil || !reflect.DeepEqual(page, want) {
		t.Fatalf("reopened followers changed: got=%v want=%v error=%v", page, want, err)
	}
	readAllFollowers(t, reopened, 13)
}

type targetReadContext struct {
	context.Context
	checked chan struct{}
	once    sync.Once
}

func (c *targetReadContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

func TestEngagementTargetReadCancellationDuringLockWait(t *testing.T) {
	s := targetReadFixture(t, 2)
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &targetReadContext{Context: base, checked: make(chan struct{})}
	s.mu.Lock()
	result := make(chan error, 1)
	go func() {
		_, err := s.States(ctx, 2, Follow, []int64{1})
		result <- err
	}()
	<-ctx.checked
	cancel()
	s.mu.Unlock()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled read succeeded after waiting for the lock", err)
	}
}

func BenchmarkEngagementFollowerReadFanout(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			s := targetReadFixture(b, count)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				readAllFollowers(b, s, count)
			}
		})
	}
}
