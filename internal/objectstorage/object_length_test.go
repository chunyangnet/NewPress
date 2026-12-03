package objectstorage

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWebDAVPutChecksLengthBeforeWriting(t *testing.T) {
	for _, test := range []struct {
		name  string
		body  string
		size  int64
		valid bool
	}{
		{"nonempty_declared_empty", "abcd", 0, false},
		{"source_short", "abcd", 5, false},
		{"source_long", "abcd", 3, false},
		{"empty", "", 0, true},
		{"complete", "abcd", 4, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method == http.MethodPut && test.valid {
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != test.body || r.ContentLength != test.size {
						t.Errorf("PUT length=%d data=%q error=%v", r.ContentLength, body, err)
					}
				}
				w.WriteHeader(http.StatusCreated)
			}))
			defer server.Close()
			backend, err := newWebDAVBackend(Profile{Provider: "webdav", Endpoint: server.URL, Username: "fixture", Password: "fixture", AllowHTTP: true, AllowPrivate: true})
			if err != nil {
				t.Fatal(err)
			}
			err = backend.Put(t.Context(), "folder/object", strings.NewReader(test.body), ObjectInfo{Size: test.size})
			if (err == nil) != test.valid {
				t.Errorf("Put returned %v", err)
			}
			if !test.valid && calls.Load() != 0 {
				t.Errorf("invalid input sent %d requests", calls.Load())
			}
			if test.valid && calls.Load() != 2 {
				t.Errorf("wanted MKCOL and PUT, got %d requests", calls.Load())
			}
		})
	}
}

func TestS3VerifyReadsBodyWhenHeadOmitsLength(t *testing.T) {
	const original = "complete object"
	for _, test := range []struct {
		name, body      string
		download, valid bool
	}{
		{"complete", original, false, true},
		{"explicit_readback", original, true, true},
		{"truncated", original[:4], false, false},
		{"extended", original + "x", false, false},
		{"different_equal_size", strings.Repeat("x", len(original)), false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			digest := transferChecksum([]byte(original))
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Amz-Meta-Newpress-Sha256", digest)
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusOK)
					return
				}
				reads.Add(1)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			backend, err := newS3Backend(sdkTestProfile(server.URL))
			if err != nil {
				t.Fatal(err)
			}
			r := Record{RemoteKey: "object", Size: int64(len(original)), SHA256: digest}
			err = verifyRemote(t.Context(), backend, r, test.download)
			if (err == nil) != test.valid {
				t.Errorf("verifyRemote returned %v", err)
			}
			if reads.Load() != 1 {
				t.Errorf("expected verification GET, got %d", reads.Load())
			}
		})
	}
}
