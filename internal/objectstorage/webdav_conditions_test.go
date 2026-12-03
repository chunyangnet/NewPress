package objectstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"
)

// Deliberately ignores PUT If-None-Match like Cloudreve. Only the same-folder
// MOVE with Overwrite:F and DELETE If-Match protect the final resource.
type conditionalDAVFixture struct {
	mu         sync.Mutex
	files      map[string]string
	calls      []string
	moveStatus int
	before     func(*http.Request)
}

func (d *conditionalDAVFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, r.Method+" "+r.URL.Path)
	if d.before != nil {
		d.before(r)
	}
	key := r.URL.Path
	switch r.Method {
	case "MKCOL":
		w.WriteHeader(http.StatusCreated)
	case "PUT":
		data, err := io.ReadAll(r.Body)
		if err != nil || r.ContentLength != int64(len(data)) || len(r.TransferEncoding) != 0 {
			w.WriteHeader(400)
			return
		}
		d.files[key] = string(data)
		w.WriteHeader(http.StatusCreated)
	case "PROPFIND":
		data, ok := d.files[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		io.WriteString(w, strings.Replace(davTestMetadata(fmt.Sprint(len(data)), false), "opaque-dav-etag", transferChecksum([]byte(data)), 1))
	case "GET":
		data, ok := d.files[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Header().Set("ETag", `"`+transferChecksum([]byte(data))+`"`)
		io.WriteString(w, data)
	case "MOVE":
		target, err := url.Parse(r.Header.Get("Destination"))
		if err != nil || target.Host != r.Host || path.Dir(target.Path) != path.Dir(key) || r.Header.Get("Overwrite") != "F" {
			w.WriteHeader(400)
			return
		}
		if _, ok := d.files[target.Path]; ok {
			w.WriteHeader(412)
			return
		}
		data, ok := d.files[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		if d.moveStatus != 0 {
			w.WriteHeader(d.moveStatus)
			return
		}
		d.files[target.Path] = data
		delete(d.files, key)
		w.WriteHeader(http.StatusCreated)
	case "DELETE":
		data, ok := d.files[key]
		if !ok || r.Header.Get("If-Match") != `"`+transferChecksum([]byte(data))+`"` {
			w.WriteHeader(412)
			return
		}
		delete(d.files, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(405)
	}
}

func newConditionalDAV(t *testing.T, provider string) (*webDAVBackend, *conditionalDAVFixture) {
	t.Helper()
	d := &conditionalDAVFixture{files: map[string]string{}}
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	backend, err := newWebDAVBackend(Profile{Provider: provider, Endpoint: server.URL + "/dav", Username: "fixture", Password: "secret", AllowHTTP: true, AllowPrivate: true, TimeoutSeconds: 10, FileConditions: "create-delete"})
	if err != nil {
		t.Fatal(err)
	}
	b := backend.(*webDAVBackend)
	t.Cleanup(func() { b.Close() })
	return b, d
}

func conditionalUploadInfo(data string) ObjectInfo {
	return ObjectInfo{Size: int64(len(data)), ContentType: "text/plain", SHA256: transferChecksum([]byte(data))}
}

func TestWebDAVConditionalCreatePreservesConcurrentTarget(t *testing.T) {
	for _, provider := range []string{"cloudreve", "webdav"} {
		t.Run(provider, func(t *testing.T) {
			b, d := newConditionalDAV(t, provider)
			const target = "assets/a + 文.txt"
			var staged string
			d.before = func(r *http.Request) {
				if r.Method == "GET" && strings.Contains(r.URL.Path, "newpress-upload-") {
					staged = r.URL.Path
					d.files["/dav/"+target] = "other client"
				}
			}
			err := b.PutIfAbsent(t.Context(), target, strings.NewReader("our copy"), conditionalUploadInfo("our copy"))
			if !errors.Is(err, ErrTargetExists) {
				t.Fatalf("want conflict, got %v", err)
			}
			if staged == "" || d.files["/dav/"+target] != "other client" || d.files[staged] != "our copy" {
				t.Fatalf("lost conflict data: %#v", d.files)
			}
			if !strings.Contains(PublicError(err), path.Base(staged)) {
				t.Fatal("temporary recovery location missing")
			}
			for _, call := range d.calls {
				if call == "PUT /dav/"+target || strings.HasPrefix(call, "DELETE ") {
					t.Fatal("unprotected write or rollback:", call)
				}
			}
		})
	}
}

func TestWebDAVConditionalCreatePublishesOnlyOnCreated(t *testing.T) {
	for _, status := range []int{0, 204, 207, 302, 405, 409, 412, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			b, d := newConditionalDAV(t, "cloudreve")
			d.moveStatus = status
			err := b.PutIfAbsent(t.Context(), "assets/result.txt", strings.NewReader("copy"), conditionalUploadInfo("copy"))
			if status == 0 {
				if err != nil || len(d.files) != 1 || d.files["/dav/assets/result.txt"] != "copy" {
					t.Fatalf("publish failed: %v %#v", err, d.files)
				}
			} else if err == nil || d.files["/dav/assets/result.txt"] != "" || len(d.files) != 1 {
				t.Fatalf("unexpected status became success: %v %#v", err, d.files)
			}
			moves := 0
			for _, call := range d.calls {
				if strings.HasPrefix(call, "MOVE ") {
					moves++
				}
				if strings.HasPrefix(call, "DELETE ") {
					t.Fatal("unsafe compensation:", call)
				}
			}
			if moves != 1 {
				t.Fatalf("ambiguous publication retried: %d", moves)
			}
		})
	}
}

func TestWebDAVConditionalCreateRechecksAuthorityAtEachStage(t *testing.T) {
	for _, stage := range []string{"MKCOL", "PUT", "GET", "MOVE"} {
		t.Run(stage, func(t *testing.T) {
			b, d := newConditionalDAV(t, "cloudreve")
			revoked := false
			denied := errors.New("original caller revoked")
			ctx := WithFileAuthorization(t.Context(), func(context.Context) error {
				if revoked {
					return denied
				}
				return nil
			})
			d.before = func(r *http.Request) {
				if r.Method == stage {
					revoked = true
				}
			}
			err := b.PutIfAbsent(ctx, "assets/dir/result.txt", strings.NewReader("copy"), conditionalUploadInfo("copy"))
			if !errors.Is(err, denied) || !revoked {
				t.Fatalf("revocation lost or boundary missed: %v", err)
			}
			seen := false
			for _, call := range d.calls {
				method := strings.SplitN(call, " ", 2)[0]
				if seen && (method == "PUT" || method == "MOVE" || method == "DELETE" || method == "MKCOL") {
					t.Fatalf("write after revocation: %s in %#v", call, d.calls)
				}
				if method == stage {
					seen = true
				}
			}
		})
	}
}

func TestWebDAVConditionalDeletePreservesNewSource(t *testing.T) {
	b, d := newConditionalDAV(t, "webdav")
	d.files["/dav/source.txt"] = "original"
	reader, info, err := b.OpenForMove(t.Context(), "source.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(data) != "original" {
		t.Fatal("bad source", err)
	}
	d.files["/dav/source.txt"] = "later bytes"
	err = b.DeleteIfMatch(t.Context(), "source.txt", info)
	if !errors.Is(err, ErrSourceChanged) || d.files["/dav/source.txt"] != "later bytes" {
		t.Fatalf("changed source lost: %v %#v", err, d.files)
	}
	info.ETag = `"` + transferChecksum([]byte("later bytes")) + `"`
	if err := b.DeleteIfMatch(t.Context(), "source.txt", info); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.files["/dav/source.txt"]; ok {
		t.Fatal("matching delete did not commit")
	}
}

func TestWebDAVConditionalMoveRejectsMissingContractOrValidator(t *testing.T) {
	for _, state := range []string{"cloudreve", "unknown", "weak", "empty", "wildcard", "header-injection"} {
		t.Run(state, func(t *testing.T) {
			b, d := newConditionalDAV(t, "webdav")
			info := ObjectInfo{ETag: `"source"`}
			switch state {
			case "cloudreve":
				b.profile.Provider = "cloudreve"
			case "unknown":
				b.profile.FileConditions = ""
			case "weak":
				info.ETag = `W/"source"`
			case "empty":
				info.ETag = ""
			case "wildcard":
				info.ETag = "*"
			case "header-injection":
				info.ETag = "\"source\"\r\nOther: yes"
			}
			if err := b.DeleteIfMatch(t.Context(), "source.txt", info); err == nil {
				t.Fatal("accepted unprotected deletion")
			}
			if len(d.calls) != 0 {
				t.Fatalf("invalid delete reached HTTP: %#v", d.calls)
			}
		})
	}
}

func TestWebDAVMoveRejectsRedirectValidatorAndCollections(t *testing.T) {
	for _, state := range []string{"redirect", "collection", "changed"} {
		t.Run(state, func(t *testing.T) {
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method+" "+r.URL.Path)
				if r.Method == "PROPFIND" {
					w.WriteHeader(207)
					io.WriteString(w, davTestMetadata("4", state == "collection"))
					return
				}
				if state == "redirect" && r.URL.Path == "/dav/source.txt" {
					w.Header().Set("Location", "/download")
					w.WriteHeader(302)
					return
				}
				w.Header().Set("ETag", `"opaque-dav-etag"`)
				if state == "changed" {
					w.Header().Set("ETag", `"changed"`)
				}
				io.WriteString(w, "copy")
			}))
			defer server.Close()
			backend, err := newWebDAVBackend(Profile{Provider: "webdav", Endpoint: server.URL + "/dav", Username: "u", Password: "p", AllowHTTP: true, AllowPrivate: true, FileConditions: "create-delete"})
			if err != nil {
				t.Fatal(err)
			}
			defer backend.(*webDAVBackend).Close()
			reader, _, err := backend.(*webDAVBackend).OpenForMove(t.Context(), "source.txt")
			if reader != nil {
				reader.Close()
			}
			if err == nil {
				t.Fatalf("accepted %s source", state)
			}
			for _, call := range requests {
				if strings.HasPrefix(call, "DELETE ") {
					t.Fatal("source deleted")
				}
			}
			if state == "collection" && len(requests) != 1 {
				t.Fatal("collection GET should be rejected")
			}
		})
	}
}
