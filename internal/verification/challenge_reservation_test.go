package verification

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLocalChallengeReservation(t *testing.T) {
	for _, outcome := range []string{"success", "error", "cancel", "panic"} {
		t.Run(outcome, func(t *testing.T) {
			s := testService(t, "local")
			c := s.Config("comment", false, "")
			for i := range 4095 {
				s.challenges[strconv.Itoa(i)] = ticket{expires: time.Now().Add(time.Hour)}
			}
			s.receipts[hash("ready")] = ticket{scene: c.Scene, source: "other", revision: c.Revision, expires: time.Now().Add(time.Minute)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			type result struct {
				ch       Challenge
				err      error
				panicked bool
			}
			done := make(chan result, 1)
			failure := errors.New("synthetic PNG failure")
			go func() {
				got := result{}
				defer func() {
					if recover() != nil {
						got.panicked = true
					}
					done <- got
				}()
				got.ch, got.err = s.challengeContext(ctx, c, "source", func(context.Context) (string, string, error) {
					close(entered)
					<-release
					if outcome == "error" {
						return "", "", failure
					}
					if outcome == "panic" {
						panic("synthetic renderer panic")
					}
					return "12345", "synthetic-image", nil
				})
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("renderer did not start")
			}
			ctx2, cancel2 := context.WithTimeout(t.Context(), time.Second)
			defer cancel2()
			rendered := false
			if _, err := s.challengeContext(ctx2, c, "second", func(context.Context) (string, string, error) { rendered = true; return "12345", "unexpected", nil }); !errors.Is(err, ErrUnavailable) || rendered {
				t.Fatal("in-flight capacity not reserved", err, rendered)
			}
			consumed := make(chan error, 1)
			go func() { consumed <- s.Consume(c, "other", "ready") }()
			select {
			case err := <-consumed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("rendering blocked unrelated receipt consumption")
			}
			if outcome == "cancel" {
				cancel()
			}
			release <- struct{}{}
			var got result
			select {
			case got = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("renderer failed to complete")
			}
			want := 4095
			switch outcome {
			case "success":
				want++
				if got.err != nil || got.ch.ID == "" || got.panicked {
					t.Error("successful render lost", got.err)
				}
			case "error":
				if !errors.Is(got.err, failure) || got.ch.ID != "" {
					t.Error("render error outcome", got.err)
				}
			case "cancel":
				if !errors.Is(got.err, context.Canceled) || got.ch.ID != "" {
					t.Error("canceled render outcome", got.err)
				}
			case "panic":
				if !got.panicked || got.ch.ID != "" {
					t.Error("panic was hidden or published challenge")
				}
			}
			if len(s.challenges) != want {
				t.Fatal("unexpected durable challenge count", len(s.challenges), want)
			}
			if outcome != "success" {
				ch, err := s.Challenge(c, "replacement")
				if err != nil || ch.ID == "" || len(s.challenges) != 4096 {
					t.Fatal("failed render leaked capacity", err)
				}
			}
		})
	}
}

func TestLocalChallengeCanceledPublication(t *testing.T) {
	s := testService(t, "local")
	c := s.Config("comment", false, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, started, done := make(chan struct{}), make(chan string, 1), make(chan error, 1)
	go func() {
		buf := make([]byte, 100)
		n := runtime.Stack(buf, false)
		started <- strings.Fields(string(buf[:n]))[1]
		_, err := s.challengeContext(ctx, c, "source", func(context.Context) (string, string, error) {
			s.mu.Lock()
			close(entered)
			return "12345", "encoded", nil
		})
		done <- err
	}()
	id := <-started
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("renderer not reached")
	}
	var once sync.Once
	release := func() { once.Do(s.mu.Unlock) }
	defer release()
	deadline := time.Now().Add(3 * time.Second)
	parked := false
	for time.Now().Before(deadline) {
		buf := make([]byte, 1<<20)
		for _, stack := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.HasPrefix(stack, "goroutine "+id+" ") && strings.Contains(stack, "(*Service).challengeContext(") && strings.Contains(stack, "(*Weighted).Acquire(") {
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
		t.Fatal("rendered challenge never waited for publication lock")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("canceled publication result", err)
		}
	case <-time.After(750 * time.Millisecond):
		t.Fatal("reservation cleanup waited for the service lock after cancellation")
	}
	if len(s.challenges) != 0 || s.pendingChallenges.Load() != 0 {
		t.Fatal("canceled publication retained challenge or reservation")
	}
	release()
	if _, err := s.Challenge(c, "replacement"); err != nil {
		t.Fatal(err)
	}
}

func TestLocalChallengeConcurrentCapacity(t *testing.T) {
	s := testService(t, "local")
	c := s.Config("comment", false, "")
	for i := range 4090 {
		s.challenges[strconv.Itoa(i)] = ticket{expires: time.Now().Add(time.Hour)}
	}
	start, done := make(chan struct{}), make(chan error, 32)
	for range 32 {
		go func() {
			<-start
			ch, err := s.Challenge(c, "source")
			if err == nil && (ch.ID == "" || !strings.HasPrefix(ch.Image, "data:image/png;base64,")) {
				err = errors.New("accepted request did not produce a real PNG")
			}
			done <- err
		}()
	}
	close(start)
	accepted, denied := 0, 0
	for range 32 {
		select {
		case err := <-done:
			if err == nil {
				accepted++
			} else if errors.Is(err, ErrUnavailable) {
				denied++
			} else {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent challenge request did not finish")
		}
	}
	if accepted != 6 || denied != 26 || len(s.challenges) != 4096 || s.pendingChallenges.Load() != 0 {
		t.Fatal("capacity accounting changed under concurrent rendering", accepted, denied, len(s.challenges), s.pendingChallenges.Load())
	}
}
