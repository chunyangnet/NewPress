package httpserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrivateResponseFirstBodyAuthority(t *testing.T) {
	for _, mode := range []string{"json", "without-length"} {
		t.Run(mode, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/private", nil)
			response := httptest.NewRecorder()
			allowed := true
			w := &submissionBoundaryWriter{ResponseWriter: response, after: func() { allowed = false }}
			access := func() error {
				if !allowed {
					return errors.New("revoked")
				}
				return nil
			}
			aborted := false
			func() {
				defer func() {
					if v := recover(); v != nil {
						if v != http.ErrAbortHandler {
							panic(v)
						}
						aborted = true
					}
				}()
				if mode == "json" {
					writePrivateJSON(w, r, 200, strings.Repeat("PRIVATE", 1<<18), nil, access, func(err error) { t.Fatal(err) })
				} else {
					output := privateResponse(w, r, access)
					output.WriteHeader(200)
					_, _ = output.Write([]byte("PRIVATE"))
				}
			}()
			if !aborted || response.Body.Len() != 0 {
				t.Fatalf("header revocation leaked %d bytes; aborted=%v", response.Body.Len(), aborted)
			}
		})
	}
}
