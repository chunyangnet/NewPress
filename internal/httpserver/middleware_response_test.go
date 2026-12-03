package httpserver

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ServeContent uses CopyN, which hides a source's WriterTo method and relies on
// the response writer's ReaderFrom to reach net/http's optimized file transfer.
type transferResponseWriter struct {
	header  http.Header
	status  int
	reads   int
	writes  int
	bytes   int64
	scratch [32 << 10]byte
}

func (w *transferResponseWriter) Header() http.Header { return w.header }
func (w *transferResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *transferResponseWriter) Write(data []byte) (int, error) {
	w.writes++
	w.bytes += int64(len(data))
	return len(data), nil
}
func (w *transferResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.reads++
	n, err := io.CopyBuffer(io.Discard, r, w.scratch[:])
	w.bytes += n
	return n, err
}

func TestAccessLogPreservesStreamingTransfer(t *testing.T) {
	body := strings.Repeat("media bytes ", 10000)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			output := &transferResponseWriter{header: make(http.Header)}
			handler := accessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "asset.txt", time.Time{}, strings.NewReader(body))
			}))
			handler.ServeHTTP(output, httptest.NewRequest(method, "/asset.txt", nil))
			if output.status != http.StatusOK {
				t.Fatalf("status = %d", output.status)
			}
			if method == http.MethodGet && (output.reads != 1 || output.writes != 0 || output.bytes != int64(len(body))) {
				t.Fatalf("optimized transfer lost: reads=%d writes=%d bytes=%d", output.reads, output.writes, output.bytes)
			}
			if method == http.MethodHead && (output.reads != 0 || output.writes != 0 || output.bytes != 0) {
				t.Fatal("HEAD sent a response body")
			}
		})
	}
}

func TestResponseRecorderKeepsCommittedStatus(t *testing.T) {
	t.Run("duplicate header", func(t *testing.T) {
		output := httptest.NewRecorder()
		writer := &responseRecorder{ResponseWriter: output}
		writer.WriteHeader(http.StatusCreated)
		writer.WriteHeader(http.StatusInternalServerError)
		if writer.status != output.Code {
			t.Fatalf("recorded %d, sent %d", writer.status, output.Code)
		}
	})
	t.Run("informational before implicit OK", func(t *testing.T) {
		output := &informationalResponseWriter{header: make(http.Header)}
		writer := &responseRecorder{ResponseWriter: output}
		writer.WriteHeader(http.StatusEarlyHints)
		_, _ = writer.Write([]byte("page"))
		if writer.status != http.StatusOK || output.status != http.StatusOK || output.hints != 1 {
			t.Fatalf("recorded=%d sent=%d hints=%d", writer.status, output.status, output.hints)
		}
	})
	t.Run("controller flush commits OK", func(t *testing.T) {
		output := httptest.NewRecorder()
		writer := &responseRecorder{ResponseWriter: output}
		if err := http.NewResponseController(writer).Flush(); err != nil {
			t.Fatal(err)
		}
		writer.WriteHeader(http.StatusInternalServerError)
		if writer.status != output.Code || writer.status != http.StatusOK || !output.Flushed {
			t.Fatalf("recorded=%d sent=%d flushed=%t", writer.status, output.Code, output.Flushed)
		}
	})
	t.Run("failed flush keeps committed OK", func(t *testing.T) {
		failure := errors.New("connection write failed")
		output := &failedFlushResponseWriter{ResponseRecorder: httptest.NewRecorder(), err: failure}
		writer := &responseRecorder{ResponseWriter: output}
		if err := http.NewResponseController(writer).Flush(); !errors.Is(err, failure) {
			t.Fatalf("flush error was lost: %v", err)
		}
		writer.WriteHeader(http.StatusInternalServerError)
		if writer.status != http.StatusOK || output.Code != http.StatusOK {
			t.Fatalf("failed flush changed committed status: recorded=%d sent=%d", writer.status, output.Code)
		}
	})
}

type failedFlushResponseWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w *failedFlushResponseWriter) FlushError() error {
	w.WriteHeader(http.StatusOK)
	return w.err
}

func TestResponseRecorderTransferFallbackAndReadErrors(t *testing.T) {
	output := httptest.NewRecorder()
	writer := &responseRecorder{ResponseWriter: output}
	if n, err := io.CopyN(writer, strings.NewReader("fallback"), 8); err != nil || n != 8 || output.Body.String() != "fallback" || writer.status != http.StatusOK {
		t.Fatalf("fallback copy: n=%d err=%v status=%d body=%q", n, err, writer.status, output.Body.String())
	}
	errSource := errors.New("source failed")
	for _, direct := range []bool{false, true} {
		var target http.ResponseWriter = httptest.NewRecorder()
		if direct {
			target = &transferResponseWriter{header: make(http.Header)}
		}
		writer := &responseRecorder{ResponseWriter: target}
		if n, err := io.Copy(writer, errorTransferReader{errSource}); n != 0 || !errors.Is(err, errSource) || writer.status != 0 {
			t.Fatalf("read failure committed response: direct=%t n=%d err=%v status=%d", direct, n, err, writer.status)
		}
	}
	unsupported := &responseRecorder{ResponseWriter: &transferResponseWriter{header: make(http.Header)}}
	if err := http.NewResponseController(unsupported).Flush(); !errors.Is(err, http.ErrNotSupported) || unsupported.status != 0 {
		t.Fatalf("unsupported flush: %v, status=%d", err, unsupported.status)
	}
}

type errorTransferReader struct{ err error }

func (r errorTransferReader) Read([]byte) (int, error) { return 0, r.err }

func TestAccessLogPreservesRangeResponses(t *testing.T) {
	for _, tc := range []struct {
		requested string
		status    int
		body      string
	}{
		{"bytes=2-5", http.StatusPartialContent, "2345"},
		{"bytes=50-", http.StatusRequestedRangeNotSatisfiable, "invalid range: failed to overlap\n"},
	} {
		response := httptest.NewRecorder()
		recorder := &responseRecorder{ResponseWriter: response}
		request := httptest.NewRequest(http.MethodGet, "/asset.txt", nil)
		request.Header.Set("Range", tc.requested)
		http.ServeContent(recorder, request, "asset.txt", time.Time{}, strings.NewReader("0123456789"))
		if response.Code != tc.status || recorder.status != tc.status || response.Body.String() != tc.body {
			t.Fatalf("range %s: recorded=%d sent=%d body=%q", tc.requested, recorder.status, response.Code, response.Body.String())
		}
	}
}

type informationalResponseWriter struct {
	header http.Header
	status int
	hints  int
}

func (w *informationalResponseWriter) Header() http.Header { return w.header }
func (w *informationalResponseWriter) WriteHeader(status int) {
	if status == http.StatusEarlyHints {
		w.hints++
	} else if w.status == 0 {
		w.status = status
	}
}
func (w *informationalResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(data), nil
}

func BenchmarkAccessLogMediaTransfer(b *testing.B) {
	body := bytes.Repeat([]byte("media"), 1<<18)
	output := &transferResponseWriter{header: make(http.Header)}
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for b.Loop() {
		writer := &responseRecorder{ResponseWriter: output}
		if n, err := io.CopyN(writer, bytes.NewReader(body), int64(len(body))); err != nil || n != int64(len(body)) {
			b.Fatalf("copy: %d %v", n, err)
		}
	}
}
