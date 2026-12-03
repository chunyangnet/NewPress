package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"newpress.local/newpress/internal/auth"
)

type registrationInventoryChunkWriter struct {
	http.ResponseWriter
	after func()
}

func (w *registrationInventoryChunkWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		runAutosaveBoundary(&w.after)
	}
	return n, err
}

func TestRegistrationInventoryOutputBoundaries(t *testing.T) {
	for _, operation := range []string{"create", "generate", "update", "delete", "list", "check", "large-list"} {
		for _, change := range []string{"logout", "logout-fallback", "permission", "outage", "cancel", "allowed"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				t.Parallel()
				f := newRegistrationInventoryFixture(t)
				requestOperation := operation
				if operation == "large-list" {
					requestOperation = "list"
					for batch := 0; batch < 3; batch++ {
						codes := make([]string, auth.MaxRegistrationCodeBatch)
						for i := range codes {
							codes[i] = fmt.Sprintf("INVENTORY-LARGE-%04d", batch*len(codes)+i)
						}
						_, err := f.m.MutateRegistrationCodes(t.Context(), auth.RegistrationCodeMutation{Action: "create", Codes: codes, Rules: auth.RegistrationCodeRules{Enabled: true, Note: strings.Repeat("备", 200)}}, f.owner.Username)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := f.request(t, requestOperation).WithContext(ctx)
				if change == "logout-fallback" {
					r.AddCookie(f.fallback)
				}
				var committed []auth.RegistrationCode
				var beforeFile, beforeAudit []byte
				reached := false
				after := func() {
					reached = true
					f.change(t, change, cancel)
					var err error
					committed, err = f.store.FileUserStore.ListRegistrationCodes(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					beforeFile, _ = os.ReadFile(f.userPath)
					beforeAudit, _ = os.ReadFile(f.journal)
				}
				w := httptest.NewRecorder()
				var writer http.ResponseWriter = &mediaWorkHeaderWriter{ResponseWriter: w, after: after}
				if operation == "large-list" {
					writer = &registrationInventoryChunkWriter{ResponseWriter: w, after: after}
				}
				aborted := serveAIGenerationBoundary(f.h, writer, r)
				if !reached || w.Code != http.StatusOK {
					t.Fatal("successful response boundary not reached", reached, w.Code)
				}
				if change == "allowed" {
					if aborted || !json.Valid(w.Body.Bytes()) {
						t.Fatal("authorized response was interrupted", aborted)
					}
				} else {
					want := 0
					if operation == "large-list" {
						want = privateResponseCheckBytes
					}
					if !aborted || w.Body.Len() != want || json.Valid(w.Body.Bytes()) {
						t.Error("revoked output was completed or exceeded its bounded prefix", aborted, w.Body.Len(), want)
					}
					if strings.Contains(w.Body.String(), "private invitation session") {
						t.Error("driver details appended to partial response")
					}
				}
				if aborted || w.Header().Get("Content-Length") != "" {
					length, err := strconv.Atoi(w.Header().Get("Content-Length"))
					if err != nil || (change == "allowed" && length != w.Body.Len()) || (change != "allowed" && length <= w.Body.Len()) {
						t.Error("response length does not distinguish a completed document from a truncated one", length, w.Body.Len(), err)
					}
				}
				if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
					t.Error("private cache or cookie behavior changed")
				}
				afterFile, _ := os.ReadFile(f.userPath)
				afterAudit, _ := os.ReadFile(f.journal)
				if !bytes.Equal(beforeFile, afterFile) || !bytes.Equal(beforeAudit, afterAudit) {
					t.Error("output interruption altered a completed durable operation")
				}
				reopened, err := auth.NewFileUserStore(f.userPath)
				if err != nil {
					t.Fatal(err)
				}
				persisted, err := reopened.ListRegistrationCodes(t.Context())
				if err != nil || !reflect.DeepEqual(persisted, committed) {
					t.Fatal("committed inventory was lost or changed", err)
				}
			})
		}
	}
}
