package httpserver

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

type responseRecorder struct {
	http.ResponseWriter
	status int
}

func (writer *responseRecorder) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func (writer *responseRecorder) WriteHeader(status int) {
	if writer.status != 0 {
		return
	}
	writer.ResponseWriter.WriteHeader(status)
	if status >= 200 || status == http.StatusSwitchingProtocols {
		writer.status = status
	}
}

func (writer *responseRecorder) Write(body []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.ResponseWriter.Write(body)
}

// Keep net/http's optimized file transfer available through the logging layer.
// Recording the implicit status after a successful read preserves the behavior
// of a source that fails before any response bytes have been written.
func (writer *responseRecorder) ReadFrom(reader io.Reader) (int64, error) {
	if direct, ok := writer.ResponseWriter.(io.ReaderFrom); ok {
		n, err := direct.ReadFrom(reader)
		if n > 0 && writer.status == 0 {
			writer.status = http.StatusOK
		}
		return n, err
	}
	return io.Copy(struct{ io.Writer }{writer}, reader)
}

func (writer *responseRecorder) FlushError() error {
	err := http.NewResponseController(writer.ResponseWriter).Flush()
	// A supported flush commits headers before attempting network I/O, even
	// when that I/O fails. Unsupported writers do not commit a response.
	if !errors.Is(err, http.ErrNotSupported) && writer.status == 0 {
		writer.status = http.StatusOK
	}
	return err
}

func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		started := time.Now()
		recorder := &responseRecorder{ResponseWriter: writer}
		next.ServeHTTP(recorder, request)
		if recorder.status == 0 {
			recorder.status = http.StatusOK
		}
		slog.Info("http request",
			"method", request.Method,
			"path", request.URL.Path,
			"status", recorder.status,
			"duration_ms", time.Since(started).Milliseconds(),
			"request_id", request.Header.Get("X-Request-ID"),
		)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		writer.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		writer.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		writer.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(writer, request)
	})
}

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		identifier := ""
		values := request.Header.Values("X-Request-ID")
		if len(values) == 1 && validRequestID(values[0]) {
			identifier = values[0]
		}
		if identifier == "" {
			identifier = newRequestID()
		}
		request.Header.Set("X-Request-ID", identifier)
		writer.Header().Set("X-Request-ID", identifier)
		next.ServeHTTP(writer, request)
	})
}

func validRequestID(value string) bool {
	if len(value) < 1 || len(value) > 128 {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '.' || character == '_' || character == ':' || character == '-' {
			continue
		}
		return false
	}
	return true
}

func newRequestID() string {
	var bytes [12]byte
	if _, err := rand.Read(bytes[:]); err == nil {
		return hex.EncodeToString(bytes[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				if recovered == http.ErrAbortHandler {
					panic(recovered)
				}
				slog.Error("panic recovered", "error", recovered, "request_id", request.Header.Get("X-Request-ID"))
				writeJSON(writer, http.StatusInternalServerError, map[string]string{"error": "internal_server_error"})
			}
		}()
		next.ServeHTTP(writer, request)
	})
}
