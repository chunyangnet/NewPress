package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func mutationMedia(t *testing.T, disk bool, action string) (*Manager, Item, []byte) {
	t.Helper()
	root := ""
	if disk {
		root = t.TempDir()
	}
	m, err := NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	data := testPNG(t, 5, 3)
	item, err := m.Upload(t.Context(), bytes.NewReader(data), UploadInput{Filename: "guarded.png", Title: "Original"}, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if action == "restore" || action == "delete" {
		item, err = m.Trash(item.ID, item.Version)
		if err != nil {
			t.Fatal(err)
		}
	}
	return m, item, data
}

func mutateMedia(ctx context.Context, m *Manager, item Item, action string) error {
	var err error
	switch action {
	case "save":
		_, err = m.UpdateContext(ctx, item.ID, item.Version, UpdateInput{Title: "Changed"})
	case "trash":
		_, err = m.TrashContext(ctx, item.ID, item.Version)
	case "restore":
		_, err = m.Restore(ctx, item.ID, item.Version)
	case "delete":
		err = m.DeleteContext(ctx, item.ID, item.Version)
	case "get":
		_, err = m.GetContext(ctx, item.ID)
	}
	return err
}

func assertMutationMediaPreserved(t *testing.T, m *Manager, item Item, data []byte, before Snapshot) {
	t.Helper()
	if !reflect.DeepEqual(before, m.Snapshot()) {
		t.Error("denied mutation changed index")
	}
	check := func(m *Manager) {
		_, r, err := m.OpenForManagement(item.ID)
		if err != nil {
			t.Fatal("object missing", err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(b, data) {
			t.Fatal("object changed", err)
		}
	}
	check(m)
	if m.root != "" {
		reopened, err := NewManager(m.root)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, reopened.Snapshot()) {
			t.Error("denied mutation changed persistent index")
		}
		check(reopened)
		entries, err := filepath.Glob(filepath.Join(m.root, "tmp", ".delete-*.tmp"))
		if err != nil || len(entries) != 0 {
			t.Error("staged deletions left behind", entries, err)
		}
		entries, err = filepath.Glob(filepath.Join(filepath.Dir(m.indexPath), ".media-library-*.tmp"))
		if err != nil || len(entries) != 0 {
			t.Error("prepared indexes left behind", entries, err)
		}
	}
}

func TestMediaMutationCommitAccess(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, action := range []string{"save", "trash", "restore", "delete"} {
			for _, boundary := range []int{1, 2, 3} {
				for _, outcome := range []string{"denied", "cancel", "allowed"} {
					t.Run(fmt.Sprintf("disk=%t/%s/check=%d/%s", disk, action, boundary, outcome), func(t *testing.T) {
						m, item, data := mutationMedia(t, disk, action)
						before := m.Snapshot()
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						denied := errors.New("mutation authority unavailable")
						calls := 0
						ctx = WithWriteAccess(ctx, func(context.Context) error {
							calls++
							if calls != boundary {
								return nil
							}
							if action == "delete" && boundary == 2 {
								if disk {
									target, err := m.objectPath(item.ObjectKey)
									if err != nil {
										t.Fatal(err)
									}
									if _, err = os.Stat(target); !errors.Is(err, os.ErrNotExist) {
										t.Error("deletion was not staged", err)
									}
								} else if _, exists := m.memoryObjects[item.ObjectKey]; exists {
									t.Error("memory deletion was not staged")
								}
							}
							if disk && boundary == 3 {
								files, err := filepath.Glob(filepath.Join(filepath.Dir(m.indexPath), ".media-library-*.tmp"))
								if err != nil || len(files) != 1 {
									t.Error("index not prepared before final check", files, err)
								}
							}
							switch outcome {
							case "denied":
								return denied
							case "cancel":
								cancel()
							}
							return nil
						})
						err := mutateMedia(ctx, m, item, action)
						if outcome == "allowed" {
							if err != nil || calls != 3 || reflect.DeepEqual(before, m.Snapshot()) {
								t.Fatal("allowed commit failed", err, calls)
							}
							return
						}
						want := denied
						if outcome == "cancel" {
							want = context.Canceled
						}
						if !errors.Is(err, want) || calls != boundary {
							t.Error("commit authority ignored", err, calls, boundary)
						}
						assertMutationMediaPreserved(t, m, item, data, before)
					})
				}
			}
		}
	}
}

type mediaMutationWaitContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *mediaMutationWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestMediaMutationStorageWait(t *testing.T) {
	for _, action := range []string{"save", "trash", "restore", "delete", "get"} {
		for _, outcome := range []string{"cancel", "deadline", "denied", "allowed"} {
			if action == "get" && outcome == "denied" {
				continue
			}
			t.Run(action+"/"+outcome, func(t *testing.T) {
				m, item, data := mutationMedia(t, false, action)
				before := m.Snapshot()
				ctx, cancel := context.WithCancel(t.Context())
				if outcome == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 80*time.Millisecond)
				}
				defer cancel()
				wait := &mediaMutationWaitContext{Context: ctx, waiting: make(chan struct{})}
				denied := errors.New("revoked while waiting")
				revoked := false
				bound := WithWriteAccess(wait, func(context.Context) error {
					if revoked {
						return denied
					}
					return nil
				})
				m.mu.Lock()
				done := make(chan error, 1)
				go func() { done <- mutateMedia(bound, m, item, action) }()
				select {
				case <-wait.waiting:
				case err := <-done:
					m.mu.Unlock()
					t.Fatal("did not wait", err)
				case <-time.After(3 * time.Second):
					m.mu.Unlock()
					t.Fatal("wait not observed")
				}
				if outcome == "denied" {
					revoked = true
				}
				if outcome == "cancel" {
					cancel()
				}
				var err error
				if outcome == "cancel" || outcome == "deadline" {
					select {
					case err = <-done:
					case <-time.After(350 * time.Millisecond):
						m.mu.Unlock()
						<-done
						t.Fatal("cancelled mutation retained waiter")
					}
					m.mu.Unlock()
				} else {
					m.mu.Unlock()
					select {
					case err = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("released mutation did not finish")
					}
				}
				if outcome == "allowed" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				want := denied
				if outcome == "cancel" || outcome == "deadline" {
					want = ctx.Err()
				}
				if !errors.Is(err, want) {
					t.Error("wait authority lost", err, want)
				}
				assertMutationMediaPreserved(t, m, item, data, before)
			})
		}
	}
}
