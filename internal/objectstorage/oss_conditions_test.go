package objectstorage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type sdkConditionCreator interface {
	CheckFileCreate(context.Context) error
	PutIfAbsent(context.Context, string, io.ReadSeeker, ObjectInfo) error
}

func newVersionedConditionsFixture(t *testing.T, provider, declaration string, handler http.HandlerFunc) (Backend, sdkConditionCreator) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p := sdkTestProfile(server.URL)
	p.Provider, p.FileConditions = provider, declaration
	var backend Backend
	var err error
	if provider == "oss" {
		backend, err = newOSSBackend(p)
	} else {
		backend, err = newS3Backend(p)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backend.(io.Closer).Close() })
	return backend, backend.(sdkConditionCreator)
}

func TestCOSAndOSSConditionalCreateRequiresStableUnversionedBucket(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		for _, tc := range []struct {
			name, declaration, xml string
			status                 int
			wantGet, wantPut       int32
		}{
			{"automatic", "", `<VersioningConfiguration/>`, 200, 0, 0},
			{"declared unversioned", "create", `<VersioningConfiguration/>`, 200, 1, 1},
			{"enabled", "create", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`, 200, 1, 0},
			{"suspended", "create", `<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>`, 200, 1, 0},
			{"unknown status", "create", `<VersioningConfiguration><Status>Unknown</Status></VersioningConfiguration>`, 200, 1, 0},
			{"unrelated xml", "create", `<html/>`, 200, 1, 0},
			{"duplicate status", "create", `<VersioningConfiguration><Status>Enabled</Status><Status/></VersioningConfiguration>`, 200, 1, 0},
			{"empty status", "create", `<VersioningConfiguration><Status/></VersioningConfiguration>`, 200, 1, 0},
			{"whitespace status", "create", `<VersioningConfiguration><Status> </Status></VersioningConfiguration>`, 200, 1, 0},
			{"second document", "create", `<VersioningConfiguration/><VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`, 200, 1, 0},
			{"trailing junk", "create", `<VersioningConfiguration/>not xml`, 200, 1, 0},
			{"empty response", "create", ``, 200, 1, 0},
			{"unexpected created", "create", `<VersioningConfiguration/>`, 201, 1, 0},
			{"unexpected no content", "create", ``, 204, 1, 0},
			{"unexpected partial response", "create", `<VersioningConfiguration/>`, 206, 1, 0},
			{"oversized xml", "create", `<VersioningConfiguration>` + strings.Repeat(" ", 64<<10) + `</VersioningConfiguration>`, 200, 1, 0},
			{"forbidden", "create", `<Error><Code>Denied</Code><Message>private details</Message></Error>`, 403, 1, 0},
			{"transient failure", "create", `<Error><Code>ServiceUnavailable</Code></Error>`, 503, 1, 0},
		} {
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				var gets, puts atomic.Int32
				_, creator := newVersionedConditionsFixture(t, provider, tc.declaration, func(w http.ResponseWriter, r *http.Request) {
					switch r.Method {
					case http.MethodGet:
						gets.Add(1)
						if !r.URL.Query().Has("versioning") || strings.TrimSuffix(r.URL.Path, "/") != "/media-test" {
							t.Errorf("not a bucket versioning check: %s", r.URL.RequestURI())
						}
						w.Header().Set("Content-Type", "application/xml")
						w.WriteHeader(tc.status)
						_, _ = io.WriteString(w, tc.xml)
					case http.MethodPut:
						puts.Add(1)
						if r.Header.Get("x-"+provider+"-forbid-overwrite") != "true" || r.Header.Get("If-None-Match") != "" {
							t.Error("native forbid-overwrite header missing or replaced by S3 condition")
						}
						if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
							t.Error("empty conditional upload has incorrect framing")
						}
					default:
						t.Errorf("unexpected method: %s", r.Method)
					}
				})
				err := creator.PutIfAbsent(t.Context(), "assets/new", bytes.NewReader(nil), ObjectInfo{})
				if (err == nil) != (tc.wantPut == 1) || gets.Load() != tc.wantGet || puts.Load() != tc.wantPut {
					t.Fatalf("gets=%d puts=%d err=%v", gets.Load(), puts.Load(), err)
				}
				if err != nil && strings.Contains(err.Error(), "private") {
					t.Fatalf("private version response leaked: %v", err)
				}
			})
		}
	}
}

func TestCOSAndOSSConditionalCreateChecksVersioningAgainAtCommit(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		t.Run(provider, func(t *testing.T) {
			var gets, puts atomic.Int32
			_, creator := newVersionedConditionsFixture(t, provider, "create", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.Header().Set("Content-Type", "application/xml")
					if gets.Add(1) == 1 {
						_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
					} else {
						_, _ = io.WriteString(w, `<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>`)
					}
				} else {
					puts.Add(1)
				}
			})
			if err := creator.CheckFileCreate(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := creator.PutIfAbsent(t.Context(), "assets/new", bytes.NewReader(nil), ObjectInfo{}); err == nil {
				t.Error("stale bucket capability authorized upload")
			}
			if gets.Load() != 2 || puts.Load() != 0 {
				t.Fatalf("gets=%d puts=%d", gets.Load(), puts.Load())
			}
		})
	}
}

func TestCOSAndOSSConditionalCreateRechecksAuthorityAfterVersioning(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		t.Run(provider, func(t *testing.T) {
			var revoked atomic.Bool
			var puts atomic.Int32
			_, creator := newVersionedConditionsFixture(t, provider, "create", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					revoked.Store(true)
					_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
				} else {
					puts.Add(1)
				}
			})
			denied := errors.New("permission revoked after bucket check")
			ctx := WithFileAuthorization(t.Context(), func(context.Context) error {
				if revoked.Load() {
					return denied
				}
				return nil
			})
			if err := creator.PutIfAbsent(ctx, "assets/new", bytes.NewReader(nil), ObjectInfo{}); !errors.Is(err, denied) {
				t.Fatalf("authorization error lost: %v", err)
			}
			if puts.Load() != 0 {
				t.Fatal("revoked operation uploaded after preflight")
			}
		})
	}
}

func TestCOSAndOSSConditionalPutFailuresDoNotRetry(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		for _, status := range []int{409, 412, 503} {
			t.Run(provider+strconv.Itoa(status), func(t *testing.T) {
				var puts atomic.Int32
				_, creator := newVersionedConditionsFixture(t, provider, "create", func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
						return
					}
					puts.Add(1)
					sdkConditionResponse(w, status)
				})
				err := creator.PutIfAbsent(t.Context(), "assets/new", bytes.NewReader(nil), ObjectInfo{})
				if err == nil || errors.Is(err, ErrTargetExists) != (status == 409 || status == 412) || puts.Load() != 1 {
					t.Fatalf("puts=%d err=%v", puts.Load(), err)
				}
			})
		}
	}
}

func TestCOSAndOSSConditionalCreateObservesLeaseAtCommit(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		t.Run(provider, func(t *testing.T) {
			lease, revoke := context.WithCancel(t.Context())
			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			defer revoke()
			// No AfterFunc is installed here: the synchronous Err boundary must
			// observe revocation even before asynchronous callbacks can run.
			ctx := &fileSessionContext{Context: base, lease: lease, config: t.Context(), cancel: cancel}
			var puts atomic.Int32
			_, creator := newVersionedConditionsFixture(t, provider, "create", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					revoke()
					_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
				} else {
					puts.Add(1)
				}
			})
			if err := creator.PutIfAbsent(ctx, "assets/new", bytes.NewReader(nil), ObjectInfo{}); !errors.Is(err, context.Canceled) {
				t.Fatalf("lease cancellation lost: %v", err)
			}
			if puts.Load() != 0 {
				t.Fatal("upload submitted after lease revocation")
			}
		})
	}
}

func TestCOSAndOSSCannotDeclareSourceDeleteSupport(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		t.Run(provider, func(t *testing.T) {
			var requests atomic.Int32
			backend, _ := newVersionedConditionsFixture(t, provider, "create-delete", func(w http.ResponseWriter, r *http.Request) { requests.Add(1) })
			mover := backend.(interface {
				CheckFileMove(context.Context) error
				DeleteIfMatch(context.Context, string, ObjectInfo) error
			})
			if err := mover.CheckFileMove(t.Context()); err == nil {
				t.Error("unsupported source move accepted")
			}
			if err := mover.DeleteIfMatch(t.Context(), "assets/source", ObjectInfo{ETag: `"version"`}); err == nil {
				t.Error("unsupported source delete accepted")
			}
			if requests.Load() != 0 {
				t.Fatal("unsupported conditional delete reached service")
			}
		})
	}
}

func TestConditionalOptionsDoNotChangeOrdinaryWrites(t *testing.T) {
	for _, provider := range []string{"cos", "oss"} {
		t.Run(provider, func(t *testing.T) {
			var puts atomic.Int32
			backend, creator := newVersionedConditionsFixture(t, provider, "create", func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, `<VersioningConfiguration/>`)
					return
				}
				if r.Method == http.MethodPut {
					conditional := puts.Add(1) == 1
					if (r.Header.Get("x-"+provider+"-forbid-overwrite") == "true") != conditional {
						t.Error("per-operation conditional option escaped into ordinary upload")
					}
				} else if r.Method == http.MethodDelete && r.Header.Get("If-Match") != "" {
					t.Error("ordinary deletion acquired an unrelated source condition")
				}
			})
			if err := creator.PutIfAbsent(t.Context(), "assets/new", bytes.NewReader(nil), ObjectInfo{}); err != nil {
				t.Fatal(err)
			}
			if err := backend.Put(t.Context(), "assets/new", bytes.NewReader(nil), ObjectInfo{}); err != nil {
				t.Fatal(err)
			}
			if err := backend.Delete(t.Context(), "assets/new"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
