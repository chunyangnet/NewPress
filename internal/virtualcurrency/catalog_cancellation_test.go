package virtualcurrency

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"
)

type catalogRequestResult struct {
	store    Store
	items    []Currency
	item     Currency
	replayed bool
	err      error
}

func catalogRequestInput() CreateCurrency {
	return CreateCurrency{Key: "silver", Name: "Silver", Symbol: "S", Precision: 2, ActorID: 1, RequestID: "catalog-cancel-create-silver"}
}

func catalogRequestFixture(tb testing.TB, backend string) *FileCatalog {
	tb.Helper()
	if backend == "memory" {
		return NewMemoryCatalog(nil)
	}
	c, err := NewFileCatalog(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

func runCatalogRequest(ctx context.Context, c *FileCatalog, action string) (r catalogRequestResult) {
	switch action {
	case "ready":
		r.err = c.Ready(ctx)
	case "list":
		r.items, r.err = c.List(ctx)
	case "store":
		r.store, r.err = c.Store(ctx, DefaultCurrencyKey)
	case "create":
		r.item, r.replayed, r.err = c.Create(ctx, catalogRequestInput())
	default:
		panic("unknown catalog action")
	}
	return
}

func checkCatalogRequestCanceled(t *testing.T, r catalogRequestResult, want error) {
	t.Helper()
	if !errors.Is(r.err, want) {
		t.Errorf("got %v, want %v", r.err, want)
	}
	r.err = nil
	if !reflect.DeepEqual(r, catalogRequestResult{}) {
		t.Errorf("canceled request exposed a partial result: %+v", r)
	}
}

// The holder remains locked until the cancellation result has been observed.
// Timeouts bound a failure; they do not decide when cancellation occurs.
func TestCatalogRequestCancellationWhileContended(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, action := range []string{"ready", "list", "store", "create"} {
			for _, holder := range []string{"writer", "reader"} {
				if holder == "reader" && action != "create" {
					continue
				}
				for _, phase := range []string{"already-canceled", "cancel", "deadline"} {
					t.Run(fmt.Sprintf("%s/%s/%s/%s", backend, action, holder, phase), func(t *testing.T) {
						c := catalogRequestFixture(t, backend)
						before := c.data
						ctx, cancel := context.WithCancel(t.Context())
						if phase == "deadline" {
							cancel()
							ctx, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
						}
						defer cancel()
						if phase == "already-canceled" {
							cancel()
						}
						unlock := c.mu.Unlock
						if holder == "reader" {
							c.mu.RLock()
							unlock = c.mu.RUnlock
						} else {
							c.mu.Lock()
						}
						locked := true
						defer func() {
							if locked {
								unlock()
							}
						}()
						started, done := make(chan struct{}), make(chan catalogRequestResult, 1)
						go func() { close(started); done <- runCatalogRequest(ctx, c, action) }()
						<-started
						if phase == "cancel" {
							cancel()
						}
						<-ctx.Done()
						var got catalogRequestResult
						select {
						case got = <-done:
						case <-time.After(250 * time.Millisecond):
							t.Error("canceled catalog request still waits for lock holder")
							unlock()
							locked = false
							select {
							case got = <-done:
							case <-time.After(2 * time.Second):
								t.Fatal("catalog request stuck after release")
							}
						}
						checkCatalogRequestCanceled(t, got, ctx.Err())
						if locked {
							unlock()
							locked = false
						}
						if !reflect.DeepEqual(c.data, before) || len(c.stores) != 1 || c.exists {
							t.Fatal("canceled operation changed catalog")
						}
						if backend == "file" {
							if _, err := os.Stat(c.path); !errors.Is(err, os.ErrNotExist) {
								t.Fatal("canceled operation persisted catalog", err)
							}
						}
						live, stop := context.WithTimeout(t.Context(), 2*time.Second)
						defer stop()
						if got = runCatalogRequest(live, c, action); got.err != nil {
							t.Fatal("normal retry failed", got.err)
						}
						if action == "create" {
							if got.replayed || got.item.Key != "silver" || len(c.stores) != 2 {
								t.Fatal("retry did not create exactly one currency", got)
							}
							if got = runCatalogRequest(live, c, action); got.err != nil || !got.replayed || len(c.stores) != 2 {
								t.Fatal("creation replay changed catalog", got)
							}
						}
						if err := c.Ready(live); err != nil {
							t.Fatal("retry leaked catalog lock", err)
						}
					})
				}
			}
		}
	}
}

func TestCatalogRequestCancellationAtPrimaryLedger(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, phase := range []string{"cancel", "deadline"} {
			t.Run(fmt.Sprintf("primary-exists=%v/%s", existing, phase), func(t *testing.T) {
				c := catalogRequestFixture(t, "file")
				if existing {
					createTestCurrency(t, c, "gold")
				}
				primary := c.stores[DefaultCurrencyKey].(*FileStore)
				before, digest, exists := c.data, c.digest, c.exists
				primaryBefore := cloneState(primary.data)
				var catalogBytes, primaryBytes []byte
				if existing {
					var err error
					catalogBytes, err = os.ReadFile(c.path)
					if err != nil {
						t.Fatal(err)
					}
					primaryBytes, err = os.ReadFile(primary.path)
					if err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				if phase == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), time.Second)
				}
				defer cancel()
				primary.mu.RLock()
				locked := true
				defer func() {
					if locked {
						primary.mu.RUnlock()
					}
				}()
				done := make(chan catalogRequestResult, 1)
				go func() { done <- runCatalogRequest(ctx, c, "create") }()
				// Unlike a scheduling delay, this proves Create is queued at the
				// primary lock after initializing the unpublished ledger.
				waitCurrencyWriter(t, &primary.mu)
				if phase == "cancel" {
					cancel()
				}
				<-ctx.Done()
				var got catalogRequestResult
				select {
				case got = <-done:
				case <-time.After(250 * time.Millisecond):
					t.Error("canceled Create holds catalog while waiting for primary ledger")
					primary.mu.RUnlock()
					locked = false
					select {
					case got = <-done:
					case <-time.After(2 * time.Second):
						t.Fatal("Create stuck after primary release")
					}
				}
				checkCatalogRequestCanceled(t, got, ctx.Err())
				if !reflect.DeepEqual(before, c.data) || c.digest != digest || c.exists != exists || len(c.stores) != len(before.Currencies) || !reflect.DeepEqual(primary.data, primaryBefore) {
					t.Fatal("canceled Create changed published catalog or funds")
				}
				if existing {
					for path, want := range map[string][]byte{c.path: catalogBytes, primary.path: primaryBytes} {
						raw, err := os.ReadFile(path)
						if err != nil || !reflect.DeepEqual(raw, want) {
							t.Fatal("canceled Create changed durable state", path, err)
						}
					}
				} else if _, err := os.Stat(primary.path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("canceled Create initialized main ledger", err)
				}
				// The primary reader is still held on the fixed path. Catalog
				// lookups and reads must recover before that holder is released.
				for _, action := range []string{"store", "list", "ready"} {
					live, stop := context.WithTimeout(t.Context(), time.Second)
					result := runCatalogRequest(live, c, action)
					stop()
					if result.err != nil {
						t.Fatal("cancellation did not release catalog or primary queue", action, result.err)
					}
				}
				if locked {
					primary.mu.RUnlock()
					locked = false
				}
				// The empty unpublished ledger is recoverable through the original
				// exact-match adoption rule, including across a process restart.
				reopened, err := NewFileCatalog(c.root)
				if err != nil || len(reopened.stores) != len(before.Currencies) {
					t.Fatal("canceled creation prevented reopen", err)
				}
				for i := range 2 {
					item, replayed, err := reopened.Create(t.Context(), catalogRequestInput())
					if err != nil || replayed != (i == 1) || item.Key != "silver" || len(reopened.stores) != len(before.Currencies)+1 {
						t.Fatal("creation retry/adoption was not exactly once", item, replayed, err)
					}
				}
				if _, err = NewFileCatalog(c.root); err != nil {
					t.Fatal("committed retry cannot reopen", err)
				}
			})
		}
	}
}

type catalogRequestCancelStore struct {
	Store
	cancel context.CancelFunc
}

func (s catalogRequestCancelStore) Ready(ctx context.Context) error {
	err := s.Store.Ready(ctx)
	s.cancel()
	return err
}

func (s catalogRequestCancelStore) Settings(ctx context.Context) (Settings, error) {
	value, err := s.Store.Settings(ctx)
	s.cancel()
	return value, err
}

func TestCatalogRequestCancellationAfterStoreRead(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, action := range []string{"ready", "list", "create"} {
			t.Run(backend+"/"+action, func(t *testing.T) {
				c := catalogRequestFixture(t, backend)
				if action == "create" {
					if _, _, err := c.Create(t.Context(), catalogRequestInput()); err != nil {
						t.Fatal(err)
					}
				}
				before, digest, exists := c.data, c.digest, c.exists
				key := DefaultCurrencyKey
				if action == "create" {
					key = "silver"
				}
				original := c.stores[key]
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c.stores[key] = catalogRequestCancelStore{Store: original, cancel: cancel}
				got := runCatalogRequest(ctx, c, action)
				if ctx.Err() != context.Canceled {
					t.Fatal("store hook did not cancel the real context")
				}
				checkCatalogRequestCanceled(t, got, context.Canceled)
				c.stores[key] = original
				if !reflect.DeepEqual(before, c.data) || c.digest != digest || c.exists != exists {
					t.Fatal("canceled read/replay mutated catalog")
				}
				if got = runCatalogRequest(t.Context(), c, action); got.err != nil {
					t.Fatal("normal read/replay did not recover", got.err)
				}
			})
		}
	}
}

func TestCatalogRequestConcurrentReaders(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			c := catalogRequestFixture(t, backend)
			c.mu.RLock()
			defer c.mu.RUnlock()
			for _, action := range []string{"ready", "list", "store"} {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				got := runCatalogRequest(ctx, c, action)
				cancel()
				if got.err != nil {
					t.Fatal("reader blocked reader", action, got.err)
				}
			}
		})
	}
}

func BenchmarkCatalogRequestUncontended(b *testing.B) {
	for _, backend := range []string{"memory", "file"} {
		for _, size := range []int{1, MaxCurrencies} {
			b.Run(fmt.Sprintf("%s/currencies=%d", backend, size), func(b *testing.B) {
				c := catalogRequestFixture(b, backend)
				for i := 1; i < size; i++ {
					in := catalogRequestInput()
					in.Key, in.RequestID = fmt.Sprintf("coin-%d", i), fmt.Sprintf("benchmark-catalog-create-%d", i)
					if _, _, err := c.Create(context.Background(), in); err != nil {
						b.Fatal(err)
					}
				}
				for _, action := range []string{"store", "list", "ready"} {
					b.Run(action, func(b *testing.B) {
						if got := runCatalogRequest(context.Background(), c, action); got.err != nil {
							b.Fatal(got.err)
						}
						b.ReportAllocs()
						for b.Loop() {
							if got := runCatalogRequest(context.Background(), c, action); got.err != nil {
								b.Fatal(got.err)
							}
						}
					})
				}
			})
		}
	}
}
