package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func assertMediaWorkFiles(t *testing.T, m *Manager, before Snapshot, items ...Item) {
	t.Helper()
	if !reflect.DeepEqual(before, m.Snapshot()) {
		t.Error("denied work changed snapshot")
	}
	for _, item := range items {
		for _, object := range item.Objects() {
			m.mu.RLock()
			_, reader, err := m.openObjectLocked(object.descriptor())
			m.mu.RUnlock()
			if err != nil {
				t.Fatal("indexed object missing", err)
			}
			data, err := io.ReadAll(reader)
			reader.Close()
			digest := sha256.Sum256(data)
			if err != nil || int64(len(data)) != object.SizeBytes || hex.EncodeToString(digest[:]) != object.ChecksumSHA256 {
				t.Fatal("indexed object changed", err)
			}
		}
	}
	if m.root == "" {
		want := 0
		for _, item := range items {
			want += len(item.Objects())
		}
		if len(m.memoryObjects) != want {
			t.Error("denied work left objects", len(m.memoryObjects), want)
		}
		return
	}
	for _, pattern := range []string{filepath.Join(m.root, "tmp", "*"), filepath.Join(m.root, ".media-library-*.tmp")} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) != 0 {
			t.Error("work left temporary files", files, err)
		}
	}
	want := make(map[string]bool)
	for _, item := range items {
		for _, object := range item.Objects() {
			want[filepath.FromSlash(object.ObjectKey)] = true
		}
	}
	err := filepath.WalkDir(filepath.Join(m.root, "objects"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			relative, _ := filepath.Rel(m.root, name)
			if !want[relative] {
				t.Error("unindexed object left behind", relative)
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	reopened, err := NewManager(m.root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, reopened.Snapshot()) {
		t.Error("denied work changed persistent index")
	}
}

func TestMediaUploadWriteAccess(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, boundary := range []string{"entry", "staged", "commit"} {
			for _, outcome := range []string{"denied", "cancel", "allowed"} {
				t.Run(fmt.Sprintf("disk=%t/%s/%s", disk, boundary, outcome), func(t *testing.T) {
					root := ""
					if disk {
						root = t.TempDir()
					}
					m, err := NewManager(root)
					if err != nil {
						t.Fatal(err)
					}
					before := m.Snapshot()
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					consumed, reached := false, false
					denied := errors.New("upload authority lost")
					ctx = WithWriteAccess(ctx, func(context.Context) error {
						if reached {
							return nil
						}
						match := boundary == "entry" && !consumed || boundary == "staged" && consumed && len(m.items) == 0 || boundary == "commit" && len(m.items) > 0
						if !match {
							return nil
						}
						reached = true
						if boundary == "commit" && disk {
							files, e := filepath.Glob(filepath.Join(m.root, ".media-library-*.tmp"))
							if e != nil || len(files) != 1 {
								t.Error("commit did not prepare index", files, e)
							}
						}
						if outcome == "denied" {
							return denied
						}
						if outcome == "cancel" {
							cancel()
						}
						return nil
					})
					reader := &finalUploadReader{data: testPNG(t, 5, 6), done: func() { consumed = true }}
					_, err = m.Upload(ctx, reader, UploadInput{Filename: "guarded.png"}, 8192)
					if !reached {
						t.Error("authorization boundary not reached")
					}
					if outcome == "allowed" {
						if err != nil || m.Snapshot().Count != 1 {
							t.Fatal("allowed upload failed", err)
						}
						return
					}
					want := denied
					if outcome == "cancel" {
						want = context.Canceled
					}
					if !errors.Is(err, want) {
						t.Error("upload authority ignored", err)
					}
					if m.nextID != 1 {
						t.Error("denied upload consumed an id")
					}
					assertMediaWorkFiles(t, m, before)
				})
			}
		}
	}
}

func TestMediaWorkStorageCancellation(t *testing.T) {
	for _, action := range []string{"upload", "process"} {
		for _, kind := range []string{"cancel", "deadline"} {
			t.Run(action+"/"+kind, func(t *testing.T) {
				m, item, data := mutationMedia(t, true, "save")
				before := m.Snapshot()
				ctx, cancel := context.WithCancel(t.Context())
				if kind == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 40*time.Millisecond)
				}
				defer cancel()
				m.mu.Lock()
				done := make(chan error, 1)
				go func() {
					var err error
					if action == "upload" {
						_, err = m.Upload(ctx, bytes.NewReader(data), UploadInput{Filename: "other.png", UploadSource: "media-api"}, 8192)
					} else {
						_, err = m.ProcessImage(ctx, item.ID, item.Version, ImageInput{50, 50})
					}
					done <- err
				}()
				if kind == "cancel" {
					time.Sleep(20 * time.Millisecond)
					cancel()
				}
				var observed error
				returned := false
				select {
				case observed = <-done:
					returned = true
				case <-time.After(250 * time.Millisecond):
				}
				m.mu.Unlock()
				if !returned {
					t.Error("cancelled work stayed behind media lock")
					select {
					case observed = <-done:
					case <-time.After(3 * time.Second):
						t.Fatal("worker did not stop")
					}
				}
				if !errors.Is(observed, ctx.Err()) {
					t.Error("cancellation lost", observed, ctx.Err())
				}
				assertMediaWorkFiles(t, m, before, item)
			})
		}
	}
}

func TestMediaImageWriteAccess(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, processed := range []bool{false, true} {
			for _, boundary := range []int{1, 2, 3, 4, 7, 10, 11} {
				for _, outcome := range []string{"denied", "cancel", "allowed"} {
					t.Run(fmt.Sprintf("disk=%t/processed=%t/check=%d/%s", disk, processed, boundary, outcome), func(t *testing.T) {
						m, item, data := mutationMedia(t, disk, "save")
						var err error
						if processed {
							item, err = m.ProcessImage(t.Context(), item.ID, item.Version, ImageInput{50, 50})
							if err != nil {
								t.Fatal(err)
							}
						}
						before := m.Snapshot()
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						denied := errors.New("processing authority lost")
						calls := 0
						ctx = WithWriteAccess(ctx, func(context.Context) error {
							calls++
							if calls != boundary {
								return nil
							}
							if disk && boundary == 11 {
								files, e := filepath.Glob(filepath.Join(m.root, ".media-library-*.tmp"))
								if e != nil || len(files) != 1 {
									t.Error("processing commit index not prepared", files, e)
								}
							}
							if outcome == "denied" {
								return denied
							}
							if outcome == "cancel" {
								cancel()
							}
							return nil
						})
						updated, err := m.ProcessImage(ctx, item.ID, item.Version, ImageInput{70, 30})
						if outcome == "allowed" {
							if err != nil || calls != 11 || updated.Version != item.Version+1 {
								t.Fatal("allowed processing failed", err, calls)
							}
						} else {
							want := denied
							if outcome == "cancel" {
								want = context.Canceled
							}
							if !errors.Is(err, want) || calls != boundary {
								t.Error("processing ignored authority", err, calls)
							}
							assertMediaWorkFiles(t, m, before, item)
							assertMutationMediaPreserved(t, m, item, data, before)
						}
						if !m.processing.tryAcquire(item) {
							t.Fatal("denied processing leaked budget")
						}
						m.processing.release(item)
					})
				}
			}
		}
	}
}

func TestMediaDuplicateWriteAccess(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, trashed := range []bool{false, true} {
			for _, outcome := range []string{"denied", "cancel", "allowed"} {
				t.Run(fmt.Sprintf("disk=%t/trashed=%t/%s", disk, trashed, outcome), func(t *testing.T) {
					m, item, data := mutationMedia(t, disk, "save")
					if trashed {
						var err error
						item, err = m.Trash(item.ID, item.Version)
						if err != nil {
							t.Fatal(err)
						}
					}
					before := m.Snapshot()
					next := m.nextID
					calls := 0
					denied := errors.New("duplicate authority lost")
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					ctx = WithWriteAccess(ctx, func(context.Context) error {
						calls++
						if calls == 3 {
							if outcome == "denied" {
								return denied
							}
							if outcome == "cancel" {
								cancel()
							}
						}
						return nil
					})
					got, err := m.Upload(ctx, bytes.NewReader(data), UploadInput{Filename: item.Filename}, 8192)
					want := denied
					if outcome == "cancel" {
						want = context.Canceled
					}
					if outcome == "allowed" {
						want = ErrDuplicate
						if trashed {
							want = ErrDuplicateTrash
						}
						if got != item {
							t.Error("duplicate identity lost")
						}
					} else if got.ID != 0 {
						t.Error("denied duplicate returned identity")
					}
					if !errors.Is(err, want) || calls != 3 || m.nextID != next {
						t.Error("duplicate authority ignored", err, calls)
					}
					assertMediaWorkFiles(t, m, before, item)
					assertMutationMediaPreserved(t, m, item, data, before)
				})
			}
		}
	}
}

func TestMediaImageLaterStorageCancellation(t *testing.T) {
	for _, boundary := range []int{2, 9} {
		t.Run(fmt.Sprintf("check=%d", boundary), func(t *testing.T) {
			m, item, _ := mutationMedia(t, true, "save")
			before := m.Snapshot()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			held := make(chan struct{})
			calls := 0
			ctx = WithWriteAccess(ctx, func(context.Context) error {
				calls++
				if calls == boundary {
					m.mu.Lock()
					close(held)
				}
				return nil
			})
			done := make(chan error, 1)
			go func() { _, err := m.ProcessImage(ctx, item.ID, item.Version, ImageInput{50, 50}); done <- err }()
			select {
			case <-held:
			case <-time.After(3 * time.Second):
				t.Fatal("later boundary not reached")
			}
			// A zero-weight probe succeeds without consuming permits until a
			// waiter is queued. Fairness then rejects it, proving actual waiting.
			deadline := time.Now().Add(3 * time.Second)
			for m.mu.permits.TryAcquire(0) {
				if time.Now().After(deadline) {
					m.mu.Unlock()
					t.Fatal("processing never awaited the lock")
				}
				time.Sleep(time.Millisecond)
			}
			cancel()
			var err error
			returned := false
			select {
			case err = <-done:
				returned = true
			case <-time.After(250 * time.Millisecond):
			}
			m.mu.Unlock()
			if !returned {
				t.Error("later storage wait ignored cancellation")
				select {
				case err = <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("worker did not recover")
				}
			}
			if !errors.Is(err, context.Canceled) {
				t.Error("cancellation lost", err)
			}
			assertMediaWorkFiles(t, m, before, item)
		})
	}
}
