package verification

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func challengeWithContext(s *Service, ctx context.Context, c PublicConfig, source string) (Challenge, error) {
	if current, ok := any(s).(interface {
		ChallengeContext(context.Context, PublicConfig, string) (Challenge, error)
	}); ok {
		return current.ChallengeContext(ctx, c, source)
	}
	return s.Challenge(c, source)
}

func TestLocalChallengeAdmission(t *testing.T) {
	t.Run("full-rejects-before-image-work", func(t *testing.T) {
		s := testService(t, "local")
		c := s.Config("comment", false, "")
		for i := range 4096 {
			s.challenges[strconv.Itoa(i)] = ticket{expires: time.Now().Add(time.Hour)}
		}
		allocations := testing.AllocsPerRun(5, func() {
			ch, err := s.Challenge(c, "source")
			if !errors.Is(err, ErrUnavailable) || ch.ID != "" || ch.Image != "" {
				t.Fatal("full inventory returned a challenge", err)
			}
		})
		if allocations > 100 {
			t.Errorf("rejection allocated %.0f objects; image-sized work should not start at capacity", allocations)
		}
		if len(s.challenges) != 4096 {
			t.Error("capacity rejection changed inventory")
		}
	})
	t.Run("expired-capacity-reused", func(t *testing.T) {
		s := testService(t, "local")
		c := s.Config("comment", false, "")
		for i := range 4096 {
			s.challenges[strconv.Itoa(i)] = ticket{expires: time.Now().Add(-time.Second)}
		}
		ch, err := s.Challenge(c, "source")
		if err != nil || ch.ID == "" || len(s.challenges) != 1 {
			t.Fatal("expired entries prevented a new challenge", err, len(s.challenges))
		}
	})
	t.Run("canceled-before-work", func(t *testing.T) {
		s := testService(t, "local")
		c := s.Config("comment", false, "")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		ch, err := challengeWithContext(s, ctx, c, "source")
		if !errors.Is(err, context.Canceled) || ch.ID != "" || ch.Image != "" || len(s.challenges) != 0 {
			t.Fatal("canceled request generated or retained a challenge", err, len(s.challenges))
		}
	})
	t.Run("canceled-while-waiting", func(t *testing.T) {
		s := testService(t, "local")
		c := s.Config("comment", false, "")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.mu.Lock()
		held := true
		defer func() {
			if held {
				s.mu.Unlock()
			}
		}()
		started, done := make(chan string, 1), make(chan error, 1)
		go func() {
			buf := make([]byte, 100)
			n := runtime.Stack(buf, false)
			started <- strings.Fields(string(buf[:n]))[1]
			ch, err := challengeWithContext(s, ctx, c, "source")
			if ch.ID != "" || ch.Image != "" {
				err = errors.New("waiter returned a challenge")
			}
			done <- err
		}()
		id := <-started
		deadline := time.Now().Add(3 * time.Second)
		parked := false
		for time.Now().Before(deadline) {
			buf := make([]byte, 1<<20)
			for _, stack := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
				if strings.HasPrefix(stack, "goroutine "+id+" ") && strings.Contains(stack, "challengeWithContext(") && (strings.Contains(stack, "(*Weighted).Acquire(") || strings.Contains(stack, "(*Mutex).Lock(")) {
					parked = true
					break
				}
			}
			if parked {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if !parked {
			t.Fatal("challenge request did not enter the actual store lock wait")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error("canceled wait result", err)
			}
		case <-time.After(750 * time.Millisecond):
			t.Error("canceled request still waiting for service lock")
			s.mu.Unlock()
			held = false
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("waiter failed to finish")
			}
		}
		if held {
			s.mu.Unlock()
			held = false
		}
		if len(s.challenges) != 0 {
			t.Error("canceled waiter retained challenge")
		}
	})
}
