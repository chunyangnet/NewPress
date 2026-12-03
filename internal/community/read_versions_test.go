package community

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type readVersionsFallback struct {
	Store
	listCalls, getCalls int
	err                 error
	cancel              context.CancelFunc
}

func (s *readVersionsFallback) List(ctx context.Context) ([]Circle, error) {
	s.listCalls++
	items, err := s.Store.List(ctx)
	if s.cancel != nil {
		s.cancel()
	}
	if s.err != nil {
		return nil, s.err
	}
	return items, err
}
func (s *readVersionsFallback) Get(ctx context.Context, slug string) (Circle, error) {
	s.getCalls++
	return s.Store.Get(ctx, slug)
}

func TestCommunityReadVersions(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint("fallback=", fallback), func(t *testing.T) {
			store, _, _, now := communityLockFixture(t, false)
			c, err := store.Get(t.Context(), "locks")
			if err != nil {
				t.Fatal(err)
			}
			var reader Store = store
			wrapper := &readVersionsFallback{Store: store}
			if fallback {
				reader = wrapper
			}
			expected := map[string]int64{c.Slug: c.Version}
			if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
				t.Fatal(err)
			}
			if err := CheckReadVersions(t.Context(), reader, map[string]int64{"missing": 1}); !errors.Is(err, ErrConflict) {
				t.Fatal("missing circle accepted", err)
			}
			for _, cmd := range []Command{{Action: "join"}, {Action: "topic", Title: "Topic", Body: "Body", Kind: "discussion"}, {Action: "hide_topic", TopicID: 1, Enabled: new(true)}} {
				before, _ := store.Get(t.Context(), c.Slug)
				cmd.Key, cmd.Version = "read-version-"+cmd.Action, before.Version
				actor := Actor{ID: 1, Admin: true}
				if cmd.Action == "join" {
					actor = Actor{ID: 3}
				}
				result, err := store.Apply(t.Context(), c.Slug, actor, cmd, now.Add(time.Second))
				if err != nil {
					t.Fatal(cmd.Action, err)
				}
				if err := CheckReadVersions(t.Context(), reader, expected); !errors.Is(err, ErrConflict) {
					t.Fatal("changed snapshot accepted", cmd.Action, err)
				}
				expected[c.Slug] = result.Version
				if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
					t.Fatal("fresh snapshot failed", err)
				}
			}
			if fallback && (wrapper.getCalls != 0 || wrapper.listCalls == 0) {
				t.Fatal("fallback copies full content")
			}
		})
	}
}

func TestCommunityReadVersionsFailureAndCancellation(t *testing.T) {
	store, _, _, _ := communityLockFixture(t, false)
	c, err := store.Get(t.Context(), "locks")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]int64{c.Slug: c.Version}
	ctx, cancel := context.WithCancel(t.Context())
	fault := errors.New("version storage failed")
	if err := CheckReadVersions(ctx, &readVersionsFallback{Store: store, err: fault}, expected); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	if err := CheckReadVersions(ctx, &readVersionsFallback{Store: store, cancel: cancel}, expected); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := CheckReadVersions(ctx, store, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := CheckReadVersions(t.Context(), store, map[string]int64{"invalid/slug": 1}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := CheckReadVersions(t.Context(), store, map[string]int64{"locks": 0}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	oversized := make(map[string]int64)
	for i := range MaxCircles + 1 {
		oversized[fmt.Sprintf("circle-%d", i)] = 1
	}
	if err := CheckReadVersions(t.Context(), store, oversized); !errors.Is(err, ErrCapacity) {
		t.Fatal(err)
	}
	versions, err := store.ReadVersions(t.Context(), []string{c.Slug, "missing", c.Slug})
	if err != nil || len(versions) != 1 || versions[c.Slug] != c.Version {
		t.Fatal(versions, err)
	}
	versions[c.Slug]++
	if err := CheckReadVersions(t.Context(), store, expected); err != nil {
		t.Fatal("returned map aliases state", err)
	}
	if _, err := store.ReadVersions(t.Context(), make([]string, MaxCircles+1)); !errors.Is(err, ErrCapacity) {
		t.Fatal(err)
	}
}

func TestCommunityReadVersionsWaitCancellation(t *testing.T) {
	for _, phase := range []string{"already-cancelled", "cancel", "deadline", "allowed"} {
		t.Run(phase, func(t *testing.T) {
			s, _, _, _ := communityLockFixture(t, false)
			s.mu.Lock()
			var release sync.Once
			unlock := func() { release.Do(s.mu.Unlock) }
			defer unlock()
			got := communityRunHeld(t, phase, "(*FileStore).ReadVersions", func(ctx context.Context) communityLockResult {
				v, err := s.ReadVersions(ctx, []string{"locks"})
				return communityLockResult{empty: len(v) == 0, err: err}
			}, unlock)
			if phase == "allowed" && (got.err != nil || got.empty) {
				t.Fatal(got)
			}
		})
	}
}

func BenchmarkCommunityReadVersions(b *testing.B) {
	for _, size := range []int{1, 500} {
		for _, mode := range []string{"versions", "headers", "full"} {
			b.Run(fmt.Sprintf("topics=%d/%s", size, mode), func(b *testing.B) {
				s, _ := NewFileStore("")
				now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
				c := Circle{Slug: "bench", Name: "Benchmark", JoinPolicy: "open", Visibility: "public", OwnerID: 1, CreatedAt: now, UpdatedAt: now, NextTopic: int64(size + 1), NextReply: int64(size*5 + 1), Version: 1, Members: make([]Member, MaxMembers), Topics: make([]Topic, size)}
				for i := range c.Members {
					c.Members[i] = Member{UserID: int64(i + 2), Role: "member", JoinedAt: now}
				}
				for i := range c.Topics {
					c.Topics[i] = Topic{ID: int64(i + 1), AuthorID: 1, Title: "Discussion", Body: strings.TrimSpace(strings.Repeat("body ", 40)), Kind: "discussion", CreatedAt: now, Replies: make([]Reply, 5)}
					for j := range c.Topics[i].Replies {
						c.Topics[i].Replies[j] = Reply{ID: int64(i*5 + j + 1), AuthorID: 1, Body: "Reply", CreatedAt: now}
					}
				}
				if err := Validate(c); err != nil {
					b.Fatal(err)
				}
				encoded, err := json.Marshal(c)
				if err != nil || len(encoded) > MaxCircleBytes {
					b.Fatal("fixture exceeds real capacity", len(encoded), err)
				}
				s.circles[c.Slug] = c
				expected := map[string]int64{c.Slug: c.Version}
				var reader Store = s
				if mode == "headers" {
					reader = &readVersionsFallback{Store: s}
				}
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					var err error
					if mode == "full" {
						_, err = s.Get(context.Background(), c.Slug)
					} else {
						err = CheckReadVersions(context.Background(), reader, expected)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
