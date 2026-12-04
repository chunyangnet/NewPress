package community

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"newpress.local/newpress/internal/audit"
)

type communityLockResult struct {
	empty bool
	err   error
}

// Observe this specific goroutine inside the lock wait, including the original
// sync locks. Cancelling before entry or releasing the holder at cancellation
// would not prove that an abandoned request can leave the queue independently.
func communityWaitForLock(t *testing.T, id, method string) {
	t.Helper()
	until := time.Now().Add(800 * time.Millisecond)
	buf := make([]byte, 1<<20)
	for time.Now().Before(until) {
		n := runtime.Stack(buf, true)
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" [") && strings.Contains(stack, "newpress.local/newpress/internal/community."+method+"(") &&
				(strings.Contains(stack, "[sync.Mutex.Lock]") || strings.Contains(stack, "[sync.RWMutex.RLock]") || strings.Contains(stack, "[sync.RWMutex.Lock]") || strings.Contains(stack, "[select]")) {
				return
			}
		}
		runtime.Gosched()
	}
	t.Fatal("request did not enter the expected lock wait", method)
}

func communityRunHeld(t *testing.T, phase, method string, run func(context.Context) communityLockResult, unlock func()) communityLockResult {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	if phase == "deadline" {
		cancel()
		ctx, cancel = context.WithTimeout(t.Context(), time.Second)
	}
	defer cancel()
	if phase == "already-cancelled" {
		cancel()
	}
	started, done := make(chan string, 1), make(chan communityLockResult, 1)
	go func() {
		buf := make([]byte, 80)
		n := runtime.Stack(buf, false)
		started <- strings.Fields(string(buf[:n]))[1]
		done <- run(ctx)
	}()
	id := <-started
	if phase != "already-cancelled" {
		communityWaitForLock(t, id, method)
	}
	if phase == "allowed" {
		unlock()
	} else {
		if phase == "cancel" {
			cancel()
		}
		<-ctx.Done()
	}
	var got communityLockResult
	select {
	case got = <-done:
	case <-time.After(300 * time.Millisecond):
		t.Error("cancelled request still waits while holder remains locked")
		unlock()
		select {
		case got = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("request stuck after holder release")
		}
	}
	if phase != "allowed" && (!errors.Is(got.err, ctx.Err()) || !got.empty) {
		t.Errorf("cancelled request returned empty=%v err=%v; want %v", got.empty, got.err, ctx.Err())
	}
	unlock()
	return got
}

func communityLockFixture(t *testing.T, disk bool) (*FileStore, *Files, string, time.Time) {
	t.Helper()
	root, path, objects := t.TempDir(), "", ""
	var ledger *audit.Ledger
	if disk {
		path, objects = filepath.Join(root, "community.json"), filepath.Join(root, "objects")
		var err error
		ledger, err = audit.Open(filepath.Join(root, audit.FileName))
		if err != nil {
			t.Fatal(err)
		}
		if err := ledger.EnsureBaselinePath(audit.FactCommunity, path); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewFileStore(path, ledger)
	if err != nil {
		t.Fatal(err)
	}
	files, err := NewFiles(objects)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	owner := Actor{ID: 1, Admin: true}
	result, err := store.Apply(t.Context(), "locks", owner, Command{Action: "create", Key: "lock-create-circle", Name: "Private circle", JoinPolicy: "open", Visibility: "members", OwnerID: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	result, err = store.Apply(t.Context(), "locks", Actor{ID: 2}, Command{Action: "join", Key: "lock-join-member", Version: result.Version}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Apply(t.Context(), "locks", owner, Command{Action: "topic", Key: "lock-create-topic", Version: result.Version, Title: "Private topic", Body: "Private content", Kind: "discussion"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.circles["locks"].Activities) == 0 {
		t.Fatal("fixture did not create pending activity")
	}
	return store, files, root, now
}

func communityState(t *testing.T, store *FileStore, files *Files, root string) []byte {
	t.Helper()
	disk := map[string][]byte{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		disk[path], err = os.ReadFile(path)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]any{store.circles, store.digest, store.exists, store.auditFault, files.memory, files.uncertain, disk})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func communityLockAction(store *FileStore, operation string, now time.Time) func(context.Context) communityLockResult {
	circle := store.circles["locks"]
	return func(ctx context.Context) communityLockResult {
		switch operation {
		case "Ready":
			return communityLockResult{true, store.Ready(ctx)}
		case "List":
			v, err := store.List(ctx)
			return communityLockResult{v == nil, err}
		case "Get":
			v, err := store.Get(ctx, "locks")
			return communityLockResult{reflect.ValueOf(v).IsZero(), err}
		case "Apply":
			v, err := store.Apply(ctx, "locks", Actor{ID: 1, Admin: true}, Command{Action: "topic", Key: "lock-second-topic", Version: circle.Version, Title: "New topic", Body: "New body", Kind: "discussion"}, now)
			return communityLockResult{reflect.ValueOf(v).IsZero(), err}
		case "PendingActivity":
			v, err := store.PendingActivity(ctx, now.Add(time.Hour), 10)
			return communityLockResult{v == nil, err}
		case "PendingActivityAfter":
			v, err := store.PendingActivityAfter(ctx, now.Add(time.Hour), 10, "")
			return communityLockResult{v == nil, err}
		case "AckActivity":
			return communityLockResult{true, store.AckActivity(ctx, circle.Activities[0].Key)}
		default:
			panic(operation)
		}
	}
}

func TestCommunityLockCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, operation := range []string{"Ready", "List", "Get", "Apply", "PendingActivity", "PendingActivityAfter", "AckActivity"} {
			for _, holder := range []string{"writer", "reader"} {
				if holder == "reader" && operation != "Apply" && operation != "AckActivity" {
					continue
				}
				for _, phase := range []string{"already-cancelled", "cancel", "deadline", "allowed"} {
					t.Run(fmt.Sprintf("disk=%v/%s/%s/%s", disk, operation, holder, phase), func(t *testing.T) {
						t.Parallel()
						store, files, root, now := communityLockFixture(t, disk)
						before := communityState(t, store, files, root)
						lock, release := store.mu.Lock, store.mu.Unlock
						if holder == "reader" {
							lock, release = store.mu.RLock, store.mu.RUnlock
						}
						lock()
						var once sync.Once
						unlock := func() { once.Do(release) }
						defer unlock()
						got := communityRunHeld(t, phase, "(*FileStore)."+operation, communityLockAction(store, operation, now), unlock)
						if phase == "allowed" {
							if got.err != nil {
								t.Fatal(got.err)
							}
						} else if !bytes.Equal(before, communityState(t, store, files, root)) {
							t.Error("cancelled request changed state, fact or audit")
						}
						if err := store.Ready(t.Context()); err != nil {
							t.Fatal("cancellation poisoned store", err)
						}
						if phase != "allowed" {
							if got := communityLockAction(store, operation, now)(t.Context()); got.err != nil {
								t.Fatal("live retry failed", got.err)
							}
						}
					})
				}
			}
		}
	}
}

func TestCommunityAttachmentLockCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, operation := range []string{"stage/object", "read/object", "upload/object", "upload/queue", "remove/object", "remove/queue", "reconcile/object", "reconcile/queue"} {
			for _, phase := range []string{"already-cancelled", "cancel", "deadline", "allowed"} {
				t.Run(fmt.Sprintf("disk=%v/%s/%s", disk, operation, phase), func(t *testing.T) {
					t.Parallel()
					store, files, root, now := communityLockFixture(t, disk)
					file, err := files.Stage(t.Context(), "locks", "lock-orphan-object", 1, "private.txt", strings.NewReader("private object"))
					if err != nil {
						t.Fatal(err)
					}
					if strings.HasPrefix(operation, "reconcile/") {
						files.uncertain = "startup-recovery-required"
					}
					before := communityState(t, store, files, root)
					lock, release := files.mu.Lock, files.mu.Unlock
					if strings.HasSuffix(operation, "/queue") {
						lock, release = files.uploads.Lock, files.uploads.Unlock
					}
					lock()
					var once sync.Once
					unlock := func() { once.Do(release) }
					defer unlock()
					method := map[string]string{"stage": "Stage", "read": "Read", "upload": "Upload", "remove": "RemoveUnreferenced", "reconcile": "Reconcile"}[strings.Split(operation, "/")[0]]
					run := func(ctx context.Context) communityLockResult {
						switch method {
						case "Stage":
							v, err := files.Stage(ctx, "locks", "lock-second-object", 1, "next.txt", strings.NewReader("next object"))
							return communityLockResult{v == (Attachment{}), err}
						case "Read":
							v, err := files.Read(ctx, file)
							return communityLockResult{v == nil, err}
						case "Upload":
							v, r, err := files.Upload(ctx, store, "locks", Actor{ID: 1, Admin: true}, "lock-second-object", 3, "next.txt", strings.NewReader("next object"), now)
							return communityLockResult{v == (Attachment{}) && reflect.ValueOf(r).IsZero(), err}
						case "RemoveUnreferenced":
							return communityLockResult{true, files.RemoveUnreferenced(ctx, store, "locks", []Attachment{file})}
						default:
							return communityLockResult{true, files.Reconcile(ctx, store)}
						}
					}
					got := communityRunHeld(t, phase, "(*Files)."+method, run, unlock)
					if phase == "allowed" {
						if got.err != nil {
							t.Fatal(got.err)
						}
					} else {
						if !bytes.Equal(before, communityState(t, store, files, root)) {
							t.Error("cancelled attachment request changed objects, metadata, audit or uncertainty")
						}
						if got := run(t.Context()); got.err != nil {
							t.Fatal("live retry failed", got.err)
						}
					}
				})
			}
		}
	}
}

type communityCleanupStore struct {
	Store
	files *Files
	once  sync.Once
}

func (s *communityCleanupStore) Get(ctx context.Context, slug string) (Circle, error) {
	circle, err := s.Store.Get(ctx, slug)
	if err == nil {
		s.once.Do(s.files.mu.Lock)
	}
	return circle, err
}

func TestCommunityUploadCleanupCancellation(t *testing.T) {
	for _, disk := range []bool{false, true} {
		for _, phase := range []string{"cancel", "deadline", "allowed"} {
			t.Run(fmt.Sprintf("disk=%v/%s", disk, phase), func(t *testing.T) {
				t.Parallel()
				store, files, _, now := communityLockFixture(t, disk)
				wrapper := &communityCleanupStore{Store: store, files: files}
				var once sync.Once
				unlock := func() { once.Do(files.mu.Unlock) }
				// The wrapper acquires the object lock after staging and the
				// canonical read, immediately before rejected-upload cleanup.
				var staged Attachment
				run := func(ctx context.Context) communityLockResult {
					var err error
					staged, _, err = files.Upload(ctx, wrapper, "locks", Actor{ID: 1, Admin: true}, "lock-cleanup-object", 999, "draft.txt", strings.NewReader("draft"), now)
					return communityLockResult{true, err}
				}
				// Upload also waits in earlier disk/audit operations. Only the
				// remove frame proves that the wrapper holds the cleanup lock.
				got := communityRunHeld(t, phase, "(*Files).remove", run, unlock)
				if phase == "allowed" {
					if !errors.Is(got.err, ErrConflict) || files.uncertain != "" {
						t.Fatal("rejected upload cleanup", got.err, files.uncertain)
					}
					if _, err := files.Read(t.Context(), staged); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("rejected object retained", err)
					}
					return
				}
				if files.uncertain != staged.ID {
					t.Error("cancelled cleanup did not retain recovery marker")
				}
				if data, err := files.Read(t.Context(), staged); err != nil || string(data) != "draft" {
					t.Error("cancelled cleanup deleted staged object", err)
				}
				_, _, err := files.Upload(t.Context(), store, "locks", Actor{ID: 1, Admin: true}, "lock-cleanup-object", 999, "draft.txt", strings.NewReader("draft"), now)
				if !errors.Is(err, ErrConflict) || files.uncertain != "" {
					t.Fatal("same-key retry did not finish cleanup", err)
				}
				if _, err := files.Read(t.Context(), staged); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("retry retained orphan", err)
				}
			})
		}
	}
}
