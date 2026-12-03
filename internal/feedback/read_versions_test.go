package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type feedbackVersionFallback struct {
	Store
	lists, gets int
	err         error
	after       func()
}

func (s *feedbackVersionFallback) List(ctx context.Context) ([]Board, error) {
	s.lists++
	items, err := s.Store.List(ctx)
	if s.after != nil {
		s.after()
	}
	if s.err != nil {
		return nil, s.err
	}
	return items, err
}
func (s *feedbackVersionFallback) Get(ctx context.Context, slug string) (Board, error) {
	s.gets++
	return s.Store.Get(ctx, slug)
}

func TestFeedbackReadVersions(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, fallback := range []bool{false, true} {
			t.Run(fmt.Sprintf("disk=%t/fallback=%t", disk, fallback), func(t *testing.T) {
				s, now := feedbackAuthorityFixture(t, disk)
				wrapper := &feedbackVersionFallback{Store: s}
				var reader Store = s
				if fallback {
					reader = wrapper
				}
				expected := map[string]int64{"authority": 1}
				if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
					t.Fatal(err)
				}
				if err := CheckReadVersions(t.Context(), reader, map[string]int64{"missing": 1}); !errors.Is(err, ErrConflict) {
					t.Fatal(err)
				}
				settings := Defaults()
				settings.Description = "Changed description"
				commands := []Command{
					{Action: "submit", Title: "Feedback item", Body: "Feedback body", Kind: "issue"},
					{Action: "reply", ItemID: 1, Body: "Reply body"},
					{Action: "hide_reply", ItemID: 1, ReplyID: 1, Enabled: new(true)},
					{Action: "visibility", ItemID: 1, Visibility: "hidden"},
					{Action: "configure", Settings: &settings},
				}
				for _, cmd := range commands {
					cmd.Key, cmd.Version = "read-version-"+cmd.Action, expected["authority"]
					result, err := s.Apply(t.Context(), "authority", Actor{ID: 1, Admin: true}, cmd, now)
					if err != nil {
						t.Fatal(err)
					}
					if err := CheckReadVersions(t.Context(), reader, expected); !errors.Is(err, ErrConflict) {
						t.Fatal("stale view accepted", cmd.Action, err)
					}
					expected["authority"] = result.Version
					if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
						t.Fatal("fresh view failed", cmd.Action, err)
					}
					if _, err := s.Apply(t.Context(), "authority", Actor{ID: 1, Admin: true}, cmd, now); err != nil {
						t.Fatal(err)
					}
					if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
						t.Fatal("receipt replay changed version", err)
					}
				}
				if fallback && (wrapper.gets != 0 || wrapper.lists == 0) {
					t.Fatal("fallback copied full content")
				}
				versions, err := s.ReadVersions(t.Context(), []string{"authority", "missing", "authority"})
				if err != nil || len(versions) != 1 || versions["authority"] != expected["authority"] {
					t.Fatal(versions, err)
				}
				versions["authority"]++
				if err := CheckReadVersions(t.Context(), reader, expected); err != nil {
					t.Fatal("returned map aliases state", err)
				}
			})
		}
	}
}

func TestFeedbackReadVersionsErrors(t *testing.T) {
	s, _ := feedbackAuthorityFixture(t, false)
	expected := map[string]int64{"authority": 1}
	t.Run("fallback-outage", func(t *testing.T) {
		fault := errors.New("version lookup failed")
		if err := CheckReadVersions(t.Context(), &feedbackVersionFallback{Store: s, err: fault}, expected); !errors.Is(err, fault) {
			t.Fatal(err)
		}
	})
	t.Run("fallback-cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := CheckReadVersions(ctx, &feedbackVersionFallback{Store: s, after: cancel}, expected); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
	t.Run("invalid-bounds", func(t *testing.T) {
		for _, versions := range []map[string]int64{{"invalid/slug": 1}, {"authority": 0}} {
			if err := CheckReadVersions(t.Context(), s, versions); !errors.Is(err, ErrInvalid) {
				t.Fatal(err)
			}
		}
		large := make(map[string]int64)
		for i := range MaxBoards + 1 {
			large[fmt.Sprintf("board-%d", i)] = 1
		}
		if err := CheckReadVersions(t.Context(), s, large); !errors.Is(err, ErrCapacity) {
			t.Fatal(err)
		}
		if _, err := s.ReadVersions(t.Context(), make([]string, MaxBoards+1)); !errors.Is(err, ErrCapacity) {
			t.Fatal(err)
		}
	})
	t.Run("empty-without-lock", func(t *testing.T) {
		s.mu.Lock()
		defer s.mu.Unlock()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if v, err := s.ReadVersions(ctx, nil); err != nil || len(v) != 0 {
			t.Fatal(v, err)
		}
		if err := CheckReadVersions(ctx, s, nil); err != nil {
			t.Fatal(err)
		}
		cancel()
		if v, err := s.ReadVersions(ctx, nil); !errors.Is(err, context.Canceled) || len(v) != 0 {
			t.Fatal(v, err)
		}
		if err := CheckReadVersions(ctx, s, nil); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestFeedbackReadVersionsWaitCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, phase := range []string{"already-cancelled", "cancel", "deadline", "allowed"} {
			t.Run(fmt.Sprintf("disk=%t/%s", disk, phase), func(t *testing.T) {
				s, _ := feedbackAuthorityFixture(t, disk)
				s.mu.Lock()
				var once sync.Once
				unlock := func() { once.Do(s.mu.Unlock) }
				defer unlock()
				ctx, cancel := context.WithCancel(t.Context())
				if phase == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 300*time.Millisecond)
				}
				defer cancel()
				if phase == "already-cancelled" {
					cancel()
				}
				started, done := make(chan string, 1), make(chan error, 1)
				go func() {
					buf := make([]byte, 80)
					n := runtime.Stack(buf, false)
					started <- strings.Fields(string(buf[:n]))[1]
					_, err := s.ReadVersions(ctx, []string{"authority"})
					done <- err
				}()
				id := <-started
				if phase != "already-cancelled" {
					feedbackWaitForLock(t, id, "ReadVersions")
				}
				if phase == "allowed" {
					unlock()
				} else {
					if phase == "cancel" {
						cancel()
					}
					<-ctx.Done()
				}
				select {
				case err := <-done:
					if !errors.Is(err, ctx.Err()) {
						t.Fatal(err, ctx.Err())
					}
				case <-time.After(200 * time.Millisecond):
					t.Fatal("cancelled version lookup still waits for holder")
				}
				unlock()
				if err := CheckReadVersions(t.Context(), s, map[string]int64{"authority": 1}); err != nil {
					t.Fatal("lock leaked", err)
				}
			})
		}
	}
}

func BenchmarkFeedbackReadVersions(b *testing.B) {
	for _, size := range []int{1, 1000} {
		for _, mode := range []string{"versions", "headers", "full"} {
			b.Run(fmt.Sprintf("items=%d/%s", size, mode), func(b *testing.B) {
				s, err := NewFileStore("")
				if err != nil {
					b.Fatal(err)
				}
				now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
				board := Board{Slug: "bench", Version: 1, Settings: Defaults(), Items: make([]Item, size), NextItem: int64(size + 1), NextReply: int64(size*5 + 1), CreatedAt: now, UpdatedAt: now}
				for i := range board.Items {
					board.Items[i] = Item{ID: int64(i + 1), AuthorID: 1, Title: "Feedback item", Body: strings.Repeat("Body ", 80), Kind: "issue", Status: "new", Priority: "normal", Visibility: "public", CreatedAt: now, UpdatedAt: now, Votes: []int64{1, 2, 3, 4, 5}, Replies: make([]Reply, 5)}
					for j := range board.Items[i].Replies {
						board.Items[i].Replies[j] = Reply{ID: int64(i*5 + j + 1), AuthorID: 1, Body: "Reply body", CreatedAt: now}
					}
				}
				if err := Validate(board); err != nil {
					b.Fatal(err)
				}
				encoded, err := json.Marshal(board)
				if err != nil || len(encoded) > MaxBoardBytes {
					b.Fatal("fixture exceeds real limit", len(encoded), err)
				}
				s.boards[board.Slug] = board
				var reader Store = s
				if mode == "headers" {
					reader = &feedbackVersionFallback{Store: s}
				}
				expected := map[string]int64{board.Slug: board.Version}
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					var err error
					if mode == "full" {
						_, err = s.Get(context.Background(), board.Slug)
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
