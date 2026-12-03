package accessconfig

import (
	"testing"
	"time"
)

func TestTryRuntimeDoesNotWaitForSave(t *testing.T) {
	s, err := NewStore("")
	if err != nil {
		t.Fatal(err)
	}
	config := s.Runtime()
	config.Providers = []Provider{{ID: "github", Enabled: true, ClientID: "runtime-client", Secret: "runtime-secret"}}
	if _, err = s.Save(config); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	done := make(chan bool, 1)
	go func() { _, ok := s.TryRuntime(); done <- ok }()
	select {
	case ok := <-done:
		s.mu.Unlock()
		if ok {
			t.Fatal("read accepted uncommitted credentials")
		}
	case <-time.After(time.Second):
		s.mu.Unlock()
		<-done
		t.Fatal("registration waited for a credential writer")
	}
	runtime, ok := s.TryRuntime()
	if !ok {
		t.Fatal("committed credentials unavailable")
	}
	runtime.Providers[0].Secret = "modified-copy"
	next, ok := s.TryRuntime()
	if !ok || next.Providers[0].Secret != "runtime-secret" {
		t.Fatal("snapshot aliases committed credentials")
	}
}
