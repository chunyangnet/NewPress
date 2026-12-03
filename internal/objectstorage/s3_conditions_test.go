package objectstorage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestS3FileConditionsRespectEndpointAndDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name, provider, endpoint, declaration, mode string
		canDelete                                   bool
	}{
		{"aws regional", "s3", "https://s3.us-east-1.amazonaws.com", "", "s3", true},
		{"aws global", "s3-compatible", "https://s3.amazonaws.com", "", "s3", true},
		{"aws china", "s3", "https://s3.cn-north-1.amazonaws.com.cn", "", "s3", true},
		{"aws dualstack", "s3", "https://s3.dualstack.eu-west-1.amazonaws.com", "", "s3", true},
		{"aws fips", "s3", "https://s3-fips.us-gov-west-1.amazonaws.com", "", "s3", true},
		{"aws website", "s3", "https://s3-website-us-east-1.amazonaws.com", "", "", false},
		{"custom automatic", "s3", "https://objects.example.test", "", "", false},
		{"custom create", "s3-compatible", "https://objects.example.test", "create", "s3", false},
		{"custom move", "s3", "https://objects.example.test", "create-delete", "s3", true},
		{"lookalike aws", "s3", "https://s3.us-east-1.amazonaws.com.example.test", "", "", false},
		{"aws proxy path", "s3", "https://s3.us-east-1.amazonaws.com/proxy", "", "", false},
		{"aws nonstandard port", "s3", "https://s3.us-east-1.amazonaws.com:8443", "", "", false},
		{"r2", "r2", "https://account.r2.cloudflarestorage.com", "", "s3", false},
		{"r2 renamed", "s3", "https://account.r2.cloudflarestorage.com", "create-delete", "s3", false},
		{"r2 custom automatic", "r2", "https://objects.example.test", "", "", false},
		{"r2 custom declared", "r2", "https://objects.example.test", "create", "s3", false},
		{"r2 mismatched", "r2", "https://s3.us-east-1.amazonaws.com", "create", "", false},
		{"cos automatic", "cos", "https://cos.ap-guangzhou.myqcloud.com", "", "", false},
		{"cos declared", "cos", "https://cos.ap-guangzhou.myqcloud.com", "create", "cos", false},
		{"cos renamed", "s3", "https://cos.ap-guangzhou.myqcloud.com", "create", "cos", false},
		{"cos renamed move", "s3", "https://cos.ap-guangzhou.myqcloud.com", "create-delete", "", false},
		{"oss renamed", "s3", "https://oss-cn-hangzhou.aliyuncs.com", "create-delete", "", false},
		{"qiniu renamed", "s3", "https://s3.cn-east-1.qiniucs.com", "create-delete", "", false},
		{"qiniu explicit", "qiniu", "https://objects.example.test", "create-delete", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := sdkTestProfile(tc.endpoint)
			p.Provider, p.FileConditions = tc.provider, tc.declaration
			mode, canDelete := s3FileConditionMode(p)
			if mode != tc.mode || canDelete != tc.canDelete {
				t.Fatalf("mode=%q move=%v; want %q %v", mode, canDelete, tc.mode, tc.canDelete)
			}
		})
	}
}

func newS3ConditionsFixture(t *testing.T, handler http.HandlerFunc, declaration string) *s3Backend {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p := sdkTestProfile(server.URL)
	p.FileConditions = declaration
	backend, err := newS3Backend(p)
	if err != nil {
		t.Fatal(err)
	}
	b := backend.(*s3Backend)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func sdkConditionResponse(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<Error><Code>ConditionFailed</Code><Message>private provider details and credentials</Message></Error>`)
}

func TestS3ConditionalCreateAndDeleteUseReadETag(t *testing.T) {
	var mu sync.Mutex
	var stored []byte
	etag := `"Original-OPAQUE-2"`
	b := newS3ConditionsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/media-test/assets/中文 %.txt" {
			t.Errorf("unexpected object path: %q", r.URL.Path)
		}
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") != "*" || r.Header.Get("If-Match") != "" {
				t.Errorf("missing create precondition: %v", r.Header)
			}
			if stored != nil {
				sdkConditionResponse(w, http.StatusPreconditionFailed)
				return
			}
			stored, _ = io.ReadAll(r.Body)
			if r.ContentLength != int64(len(stored)) || len(r.TransferEncoding) != 0 {
				t.Error("conditional upload lost known body length")
			}
			w.Header().Set("ETag", etag)
		case http.MethodGet:
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.Itoa(len(stored)))
			_, _ = w.Write(stored)
		case http.MethodDelete:
			if r.Header.Get("If-Match") == "" || r.Header.Get("If-None-Match") != "" {
				t.Error("missing source precondition")
			}
			if r.Header.Get("If-Match") != etag {
				sdkConditionResponse(w, http.StatusPreconditionFailed)
				return
			}
			stored = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method: %s", r.Method)
		}
	}, "create-delete")
	key, payload := "assets/中文 %.txt", []byte("original bytes")
	info := ObjectInfo{Size: int64(len(payload)), ContentType: "text/plain"}
	if err := b.PutIfAbsent(t.Context(), key, bytes.NewReader(payload), info); err != nil {
		t.Fatal(err)
	}
	if err := b.PutIfAbsent(t.Context(), key, bytes.NewReader(payload), info); !errors.Is(err, ErrTargetExists) {
		t.Fatalf("target conflict: %v", err)
	}
	reader, opened, err := b.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, reader)
	_ = reader.Close()
	if opened.ETag != etag {
		t.Fatalf("source ETag changed: %q", opened.ETag)
	}
	mu.Lock()
	etag, stored = `"Changed-OPAQUE-3"`, []byte("new independent bytes")
	mu.Unlock()
	if err := b.DeleteIfMatch(t.Context(), key, opened); !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("source change not rejected: %v", err)
	}
	mu.Lock()
	if string(stored) != "new independent bytes" {
		t.Error("changed source deleted")
	}
	opened.ETag = etag
	mu.Unlock()
	if err := b.DeleteIfMatch(t.Context(), key, opened); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if stored != nil {
		t.Fatal("matching source not deleted")
	}
}

func TestS3ConditionalRequestsDoNotRetryOrLeakErrors(t *testing.T) {
	for _, operation := range []string{"put", "delete"} {
		for _, status := range []int{409, 412, 403, 404, 503} {
			t.Run(operation+strconv.Itoa(status), func(t *testing.T) {
				var requests atomic.Int32
				b := newS3ConditionsFixture(t, func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					sdkConditionResponse(w, status)
				}, "create-delete")
				var err error
				if operation == "put" {
					err = b.PutIfAbsent(t.Context(), "assets/a", bytes.NewReader(nil), ObjectInfo{})
				} else {
					err = b.DeleteIfMatch(t.Context(), "assets/a", ObjectInfo{ETag: `"read-version"`})
				}
				if err == nil || strings.Contains(err.Error(), "private") || requests.Load() != 1 {
					t.Fatalf("calls=%d unsafe or missing error=%v", requests.Load(), err)
				}
				wantConflict := status == 409 || status == 412
				if operation == "put" && errors.Is(err, ErrTargetExists) != wantConflict {
					t.Fatalf("target conflict mapping: %v", err)
				}
				if operation == "delete" && errors.Is(err, ErrSourceChanged) != (wantConflict || status == 404) {
					t.Fatalf("source conflict mapping: %v", err)
				}
			})
		}
	}
}

func TestS3ConditionalWritesRequireContractAndAuthority(t *testing.T) {
	var requests atomic.Int32
	b := newS3ConditionsFixture(t, func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }, "")
	if err := b.PutIfAbsent(t.Context(), "assets/a", bytes.NewReader(nil), ObjectInfo{}); err == nil {
		t.Error("unconfirmed endpoint accepted conditional create")
	}
	b.profile.FileConditions = "create-delete"
	for _, etag := range []string{"", "*", `W/"weak"`, `"one", "two"`, "\"bad\r\nInjected: value\"", "unquoted"} {
		if err := b.DeleteIfMatch(t.Context(), "assets/a", ObjectInfo{ETag: etag}); err == nil {
			t.Errorf("invalid source validator accepted: %q", etag)
		}
	}
	denied := errors.New("test permission revoked")
	ctx := WithFileAuthorization(t.Context(), func(context.Context) error { return denied })
	if err := b.PutIfAbsent(ctx, "assets/a", bytes.NewReader(nil), ObjectInfo{}); !errors.Is(err, denied) {
		t.Fatalf("upload authorization: %v", err)
	}
	if err := b.DeleteIfMatch(ctx, "assets/a", ObjectInfo{ETag: `"valid"`}); !errors.Is(err, denied) {
		t.Fatalf("delete authorization: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("unsupported or revoked operation issued %d requests", requests.Load())
	}
}

func TestS3ConcurrentConditionalCreatePreservesWinner(t *testing.T) {
	var mu sync.Mutex
	var stored string
	b := newS3ConditionsFixture(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("If-None-Match") != "*" {
			t.Error("unconditional request in competing create")
		}
		if stored != "" {
			sdkConditionResponse(w, http.StatusPreconditionFailed)
			return
		}
		stored = string(data)
	}, "create")
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			data := []byte(fmt.Sprintf("client-%d", i))
			results <- b.PutIfAbsent(t.Context(), "assets/race", bytes.NewReader(data), ObjectInfo{Size: int64(len(data))})
		}()
	}
	first, second := <-results, <-results
	if !((first == nil && errors.Is(second, ErrTargetExists)) || (second == nil && errors.Is(first, ErrTargetExists))) {
		t.Fatalf("competing creates: %v / %v", first, second)
	}
}
