package update

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduledDiscoveryRefreshesExpiredManifestAndBacksOffFailure(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "success"
		if failed {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			m, hits := discoveryProbe(t)
			if err := m.save(State{ID: "last-install", Phase: "rolled_back"}); err != nil {
				t.Fatal(err)
			}
			before := preparationStateBytes(t, m.root)
			m.scheduledCheck(t.Context())
			filename := filepath.Join(m.root, "available.json")
			var available Available
			if err := readJSON(filename, &available); err != nil {
				t.Fatal(err)
			}
			available.Manifest.Expires = time.Now().Add(-time.Second)
			if err := writeJSON(filename, available); err != nil {
				t.Fatal(err)
			}
			if !m.checkDue() {
				t.Fatal("expired signed manifest waited for the full check interval")
			}
			var attempts int
			if failed {
				m.client.client.Transport = preparationTransport(func(*http.Request) (*http.Response, error) {
					attempts++
					return nil, errors.New("offline")
				})
			}
			m.scheduledCheck(t.Context())
			if failed {
				if attempts == 0 {
					t.Fatal("expired catalog did not trigger another request")
				}
				if _, err := os.Stat(filename); !os.IsNotExist(err) {
					t.Fatal("failed refresh retained the expired installation candidate", err)
				}
			} else if hits.Load() != 4 {
				t.Fatal("expired catalog did not refresh", hits.Load())
			}
			if m.checkDue() {
				t.Fatal("completed attempt did not restore the configured check interval")
			}
			previousAttempts, previousHits := attempts, hits.Load()
			m.scheduledCheck(t.Context())
			if attempts != previousAttempts || hits.Load() != previousHits {
				t.Fatal("scheduled discovery retried before its interval")
			}
			if after := preparationStateBytes(t, m.root); !bytes.Equal(before, after) {
				t.Fatal("discovery changed the installation receipt")
			}
		})
	}
}
