package site

import (
	"testing"
	"time"
)

func TestTryRegistrationPolicyDoesNotWaitForSave(t *testing.T) {
	m, err := NewManager("", DefaultSettings("Test", ""))
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	done := make(chan bool, 1)
	go func() { _, _, ok := m.TryRegistrationPolicy(); done <- ok }()
	select {
	case ok := <-done:
		m.mu.Unlock()
		if ok {
			t.Fatal("read accepted uncommitted settings")
		}
	case <-time.After(time.Second):
		m.mu.Unlock()
		<-done
		t.Fatal("registration waited for a settings writer")
	}
	mode, p, ok := m.TryRegistrationPolicy()
	if !ok || mode != "closed" {
		t.Fatal(mode, ok)
	}
	p.PhoneRegion.Codes[0] = "+999"
	_, next, ok := m.TryRegistrationPolicy()
	if !ok || next.PhoneRegion.Codes[0] == "+999" {
		t.Fatal("snapshot aliases committed settings")
	}
}
