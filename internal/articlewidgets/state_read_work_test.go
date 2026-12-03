package articlewidgets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

func widgetReadFixture(tb testing.TB, backend, kind string, records int) (*Store, Config, Record) {
	tb.Helper()
	c := example(kind)
	if kind == "redpacket" {
		c.Amount, c.Count = "2", 10000
	}
	d := Record{Version: 1, Fingerprint: c.InteractionFingerprint(), Author: 1, Votes: map[string]int{}, Claims: map[string]Claim{}}
	recordKey := key(1, 1, c)
	if kind == "redpacket" {
		d.Active, d.Amount, d.SettingsVersion = true, 2, 1
	}
	for i := range records {
		actor := "u:" + strconv.Itoa(i+2)
		switch kind {
		case "poll":
			d.Votes[actor] = i % len(c.Items)
		case "rating":
			d.Votes[actor] = i%int(c.Max) + 1
		case "redpacket":
			d.Claims[actor] = Claim{RequestID: "npw_" + digest(recordKey+":"+actor), Done: i%2 == 0}
		}
	}
	path := ""
	if backend == "file" {
		path = filepath.Join(tb.TempDir(), "widgets")
	}
	s := NewStore(path)
	writeWidgetReadFixture(tb, s, c, d)
	return s, c, d
}

func writeWidgetReadFixture(tb testing.TB, s *Store, c Config, d Record) {
	tb.Helper()
	if s.path == "" {
		s.memory[key(1, 1, c)] = d
		return
	}
	if err := os.MkdirAll(s.path, 0700); err != nil {
		tb.Fatal(err)
	}
	body, err := json.Marshal(d)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.path, key(1, 1, c)+".json"), body, 0600); err != nil {
		tb.Fatal(err)
	}
}

func expectedWidgetRead(c Config, records int, actor string) State {
	n := len(c.Items)
	if c.Kind == "rating" {
		n = int(c.Max) + 1
	}
	st := State{Counts: make([]int, n), Choice: -1, Active: c.Kind == "redpacket"}
	sum := 0
	for i := range records {
		self := actor == "u:"+strconv.Itoa(i+2)
		if c.Kind == "redpacket" {
			if i%2 == 0 {
				st.Claimed++
				if self {
					st.Participated = true
				}
			} else {
				st.Pending++
				if self {
					st.PendingSelf = true
				}
			}
			continue
		}
		value := i % len(c.Items)
		if c.Kind == "rating" {
			value = i%int(c.Max) + 1
		}
		st.Counts[value]++
		st.Total++
		sum += value
		if self {
			st.Participated, st.Choice = true, value
		}
	}
	if st.Total > 0 {
		st.Average = float64(sum) / float64(st.Total)
	}
	return st
}

func TestWidgetStateReadAllocationWork(t *testing.T) {
	for _, kind := range []string{"poll", "rating", "redpacket"} {
		t.Run(kind, func(t *testing.T) {
			allocs := func(records int) float64 {
				s, c, _ := widgetReadFixture(t, "memory", kind, records)
				return testing.AllocsPerRun(5, func() {
					if _, err := s.State(t.Context(), 1, 1, c, "u:42"); err != nil {
						t.Fatal(err)
					}
				})
			}
			small, large := allocs(1), allocs(2000)
			t.Logf("state allocations: 1 record=%.0f; 2000 records=%.0f", small, large)
			if large > small+32 {
				t.Fatalf("read materializes per-participant copies: small=%.0f large=%.0f", small, large)
			}
		})
	}
}

type widgetReadCancelContext struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
	armed     bool
}

func (c *widgetReadCancelContext) Err() error {
	if c.armed {
		c.remaining--
		if c.remaining <= 0 {
			c.cancel()
		}
	}
	return c.Context.Err()
}

func TestWidgetStateReadCancellationDuringAggregation(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"poll", "rating", "redpacket"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, c, _ := widgetReadFixture(t, backend, kind, 1024)
				base, cancel := context.WithCancel(t.Context())
				defer cancel()
				budget := &widgetReadCancelContext{Context: base, cancel: cancel}
				// Arm only after the record has loaded and the authority check ran.
				// The check's final Err consumes one step; later steps belong to
				// aggregation, so cancellation is deterministic without sleeps.
				ctx := WithWriteAuthorization(budget, func(context.Context) error { budget.armed, budget.remaining = true, 3; return nil })
				state, err := s.State(ctx, 1, 1, c, "u:42")
				if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(state, State{}) {
					t.Fatalf("aggregation ignored cancellation or exposed partial results: state=%+v err=%v", state, err)
				}
				state, err = s.State(t.Context(), 1, 1, c, "u:42")
				if err != nil || !reflect.DeepEqual(state, expectedWidgetRead(c, 1024, "u:42")) {
					t.Fatal("cancelled read changed stored state", state, err)
				}
			})
		}
	}
}

func TestWidgetStateReadPreservesResultsAndIsolation(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, kind := range []string{"poll", "rating", "redpacket"} {
			t.Run(backend+"/"+kind, func(t *testing.T) {
				s, c, _ := widgetReadFixture(t, backend, kind, 600)
				for _, actor := range []string{"u:42", "u:43", "u:999999", ""} {
					state, err := s.State(t.Context(), 1, 1, c, actor)
					if err != nil || !reflect.DeepEqual(state, expectedWidgetRead(c, 600, actor)) {
						t.Fatalf("unexpected %s state for %q: %+v %v", kind, actor, state, err)
					}
					for i := range state.Counts {
						state.Counts[i] = -123
					}
				}
				styled := c
				styled.Tone, styled.Width = "amber", "compact"
				state, err := s.State(t.Context(), 1, 1, styled, "u:42")
				if err != nil || !reflect.DeepEqual(state, expectedWidgetRead(c, 600, "u:42")) {
					t.Fatal("appearance changed statistics", state, err)
				}
				if kind == "redpacket" {
					ledger := &recordingLedger{}
					state, err = s.Claim(t.Context(), 1, 1, 999999, c, ledger)
					if err != nil || state.Claimed != 301 || state.Pending != 300 || ledger.calls != 1 {
						t.Fatal("read affected later claim", state, err, ledger.calls)
					}
				} else {
					state, err = s.Vote(t.Context(), 1, 1, c, "u:999999", 1)
					if err != nil || state.Total != 601 || state.Choice != 1 {
						t.Fatal("read affected later vote", state, err)
					}
				}
			})
		}
	}
}

func TestWidgetStateReadPreservesRecordRejection(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		for _, change := range []string{"version", "fingerprint", "author", "missing-map"} {
			t.Run(backend+"/"+change, func(t *testing.T) {
				s, c, d := widgetReadFixture(t, backend, "poll", 2)
				switch change {
				case "version":
					d.Version = 2
				case "fingerprint":
					d.Fingerprint = "wrong"
				case "author":
					d.Author = 9
				case "missing-map":
					d.Votes = nil
				}
				writeWidgetReadFixture(t, s, c, d)
				if state, err := s.State(t.Context(), 1, 1, c, "u:2"); !errors.Is(err, ErrInvalid) || !reflect.DeepEqual(state, State{}) {
					t.Fatal("invalid record read", state, err)
				}
			})
		}
	}
}

func TestWidgetStateReadLargestFixtures(t *testing.T) {
	for _, kind := range []string{"poll", "rating", "redpacket"} {
		t.Run(kind, func(t *testing.T) {
			records := 50000
			if kind == "redpacket" {
				records = 10000
			}
			s, c, _ := widgetReadFixture(t, "memory", kind, records)
			state, err := s.State(t.Context(), 1, 1, c, "u:42")
			if err != nil || !reflect.DeepEqual(state, expectedWidgetRead(c, records, "u:42")) {
				t.Fatalf("largest fixture was not fully aggregated: records=%d state=%+v err=%v", records, state, err)
			}
		})
	}
}

func BenchmarkWidgetStateReadWork(b *testing.B) {
	for _, kind := range []string{"poll", "rating", "redpacket"} {
		sizes := []int{100, 5000, 50000}
		if kind == "redpacket" {
			sizes = []int{100, 1000, 10000}
		}
		for _, records := range sizes {
			b.Run(fmt.Sprintf("%s/records=%d", kind, records), func(b *testing.B) {
				s, c, _ := widgetReadFixture(b, "memory", kind, records)
				state, err := s.State(b.Context(), 1, 1, c, "u:42")
				if err != nil || !reflect.DeepEqual(state, expectedWidgetRead(c, records, "u:42")) {
					b.Fatal("benchmark fixture was not fully aggregated", state, err)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					if _, err := s.State(b.Context(), 1, 1, c, "u:42"); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
