package commerce

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func assertCommerceSnapshot(t *testing.T, backend Backend, want []byte) State {
	t.Helper()
	state, err := backend.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(state)
	if err != nil || !bytes.Equal(got, want) || ValidateState(state) != nil {
		t.Fatal("a caller changed a committed commerce snapshot outside a transaction", err)
	}
	return state
}

func tamperCommerceSnapshot(state *State, id string) {
	state.Settings.Channels[0].Name = "unsaved gateway"
	state.Settings.Products[0].Price++
	state.Settings.Exchanges[0].FeeBPS++
	o := state.Orders[id]
	o.Checkout.Fields["signed_order"] = "unsaved checkout"
	o.ResourceTerms.Amount++
	*o.ResourceTerms.EndsAt = o.ResourceTerms.EndsAt.Add(time.Hour)
	state.Orders[id] = o
}

func TestCommerceFileSnapshotsIsolateCheckoutAndResourceTerms(t *testing.T) {
	f := newCommerceFixture(t)
	in := resourcePaymentInput()
	end := time.Now().Add(time.Hour).UTC()
	in.Terms.EndsAt = &end
	o := createResourceOrder(t, f, in)
	fields := map[string]string{"signed_order": "fixture-signed-order"}
	var retained *State
	var returned Order
	if err := f.service.Backend.Update(t.Context(), func(st *State) error {
		v := st.Orders[o.ID]
		v.Checkout.Fields, v.ResourceTerms = fields, in.Terms
		st.Orders[v.ID] = v
		retained, returned = st, v
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	committed, err := f.service.Backend.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(committed)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, "commerce.json")
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	fields["signed_order"] = "changed input map"
	in.Terms.Amount++
	end = end.Add(time.Hour)
	returned.Checkout.Fields["returned"] = "changed output map"
	returned.ResourceTerms.Kind = "points"
	tamperCommerceSnapshot(retained, o.ID)
	delete(retained.Orders, o.ID)
	assertCommerceSnapshot(t, f.service.Backend, want)

	tamperCommerceSnapshot(&committed, o.ID)
	delete(committed.Orders, o.ID)
	assertCommerceSnapshot(t, f.service.Backend, want)

	var rejected *State
	rollback := errors.New("fixture rejected transaction")
	err = f.service.Backend.Update(t.Context(), func(st *State) error {
		tamperCommerceSnapshot(st, o.ID)
		rejected = st
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal("rejected transaction was committed", err)
	}
	tamperCommerceSnapshot(rejected, o.ID)
	assertCommerceSnapshot(t, f.service.Backend, want)
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, disk) {
		t.Fatal("caller aliases or a rejected transaction changed persisted bytes", err)
	}
	reopened, err := NewFileBackend(path)
	if err != nil {
		t.Fatal(err)
	}
	assertCommerceSnapshot(t, reopened, want)
}

func TestCommerceFileSnapshotEncodingFailureDoesNotPublish(t *testing.T) {
	f := newCommerceFixture(t)
	o := createResourceOrder(t, f, resourcePaymentInput())
	before, err := f.service.Backend.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	err = f.service.Backend.Update(t.Context(), func(st *State) error {
		v := st.Orders[o.ID]
		unencodable := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		v.ResourceTerms.EndsAt, v.ResourceDeadline = &unencodable, unencodable
		st.Orders[v.ID] = v
		return nil
	})
	if err == nil {
		t.Fatal("unencodable state was accepted")
	}
	assertCommerceSnapshot(t, f.service.Backend, want)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.service.Backend.Read(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled snapshot read was accepted", err)
	}
	if err := f.service.Backend.Update(cancelled, func(st *State) error { tamperCommerceSnapshot(st, o.ID); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled snapshot transaction was accepted", err)
	}
	assertCommerceSnapshot(t, f.service.Backend, want)
}

func TestCommerceFileDigestCoversTrailingDataAndPrecommitChanges(t *testing.T) {
	for _, phase := range []string{"read", "during-update"} {
		t.Run(phase, func(t *testing.T) {
			f := newCommerceFixture(t)
			o := f.purchase(t, "credit", "large-checkout-integrity")
			if err := f.service.Backend.Update(t.Context(), func(st *State) error {
				v := st.Orders[o.ID]
				v.Checkout.Fields = map[string]string{
					"a": strings.Repeat("a", 16384), "b": strings.Repeat("b", 16384),
					"c": strings.Repeat("c", 16384), "d": strings.Repeat("d", 16384), "e": strings.Repeat("z", 16384),
				}
				st.Orders[v.ID] = v
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			state, err := f.service.Backend.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.dir, "commerce.json")
			disk, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			corrupt := bytes.Clone(disk)
			position := bytes.LastIndex(corrupt, []byte(strings.Repeat("z", 128)))
			if position < 64<<10 {
				t.Fatal("fixture does not span multiple digest buffers", position)
			}
			corrupt[position] = 'q'
			if phase == "during-update" {
				err = f.service.Backend.Update(t.Context(), func(st *State) error {
					st.Settings.Channels[0].Name = "uncommitted gateway"
					return os.WriteFile(path, corrupt, 0600)
				})
				if !errors.Is(err, ErrUnavailable) {
					t.Fatal("commit overwrote an intervening external write", err)
				}
			} else if err := os.WriteFile(path, corrupt, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.Backend.Read(t.Context()); !errors.Is(err, ErrUnavailable) {
				t.Fatal("digest ignored a same-size change in the file tail", err)
			}
			if err := f.service.Backend.Update(t.Context(), func(*State) error { return nil }); !errors.Is(err, ErrUnavailable) {
				t.Fatal("update overwrote externally changed bytes", err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, corrupt) {
				t.Fatal("failed integrity checks changed the external file", err)
			}
			if err := os.WriteFile(path, disk, 0600); err != nil {
				t.Fatal(err)
			}
			assertCommerceSnapshot(t, f.service.Backend, want)
		})
	}
}
