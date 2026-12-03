package commerce

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"newpress.local/newpress/internal/packagefs"
	"newpress.local/newpress/internal/virtualcurrency"
)

const MaxStateBytes = 64 << 20

type FileBackend struct {
	mu           sync.Mutex
	path         string
	state        State
	digest       [32]byte
	exists       bool
	digestBuffer []byte
}

func NewFileBackend(path string) (*FileBackend, error) {
	b := &FileBackend{path: path, state: InitialState()}
	if path != "" {
		body, ok, e := readStateFile(path)
		if e != nil {
			return nil, e
		}
		if ok {
			if b.state, e = packagefs.DecodeJSON[State](bytes.NewReader(body), MaxStateBytes, "commerce state"); e != nil {
				return nil, e
			}
			if e = ValidateState(b.state); e != nil {
				return nil, e
			}
			b.digest, b.exists = sha256.Sum256(body), true
		}
	}
	return b, nil
}
func readStateFile(path string) ([]byte, bool, error) {
	f, info, e := packagefs.OpenRegularNoSymlink(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	defer f.Close()
	if info.Size() > MaxStateBytes {
		return nil, false, ErrUnavailable
	}
	body, e := io.ReadAll(io.LimitReader(f, MaxStateBytes+1))
	if len(body) > MaxStateBytes {
		return nil, false, ErrUnavailable
	}
	return body, true, e
}
func (b *FileBackend) unchanged() error {
	if b.path == "" {
		return nil
	}
	f, info, e := packagefs.OpenRegularNoSymlink(b.path)
	if errors.Is(e, os.ErrNotExist) {
		if b.exists {
			return ErrUnavailable
		}
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	if !b.exists || info.Size() > MaxStateBytes {
		return ErrUnavailable
	}
	// Integrity checks still cover the complete bounded file, without allocating
	// its entire contents on every read and twice during every transaction.
	if b.digestBuffer == nil {
		b.digestBuffer = make([]byte, 32<<10)
	}
	hash := sha256.New()
	size, e := io.CopyBuffer(hash, io.LimitReader(f, MaxStateBytes+1), b.digestBuffer)
	if e != nil {
		return e
	}
	if size > MaxStateBytes || !bytes.Equal(hash.Sum(nil), b.digest[:]) {
		return ErrUnavailable
	}
	return nil
}
func clone(s State) State {
	out := s
	out.Codes = maps.Clone(s.Codes)
	out.Claims = maps.Clone(s.Claims)
	out.Settings.Channels = slices.Clone(s.Settings.Channels)
	out.Settings.Products = slices.Clone(s.Settings.Products)
	out.Settings.Exchanges = slices.Clone(s.Settings.Exchanges)
	if s.Orders != nil {
		out.Orders = make(map[string]Order, len(s.Orders))
		for id, o := range s.Orders {
			o.Checkout.Fields = maps.Clone(o.Checkout.Fields)
			if o.ResourceTerms != nil {
				terms := *o.ResourceTerms
				if terms.EndsAt != nil {
					end := *terms.EndsAt
					terms.EndsAt = &end
				}
				o.ResourceTerms = &terms
			}
			out.Orders[id] = o
		}
	}
	return out
}
func (b *FileBackend) Read(ctx context.Context) (State, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return State{}, e
	}
	if e := b.unchanged(); e != nil {
		return State{}, e
	}
	return clone(b.state), nil
}
func (b *FileBackend) Update(ctx context.Context, fn func(*State) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := b.unchanged(); e != nil {
		return e
	}
	s := clone(b.state)
	if e := fn(&s); e != nil {
		return e
	}
	if e := ValidateState(s); e != nil {
		return e
	}
	body, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if len(body) > MaxStateBytes {
		return ErrUnavailable
	}
	if e = virtualcurrency.CheckWriteAuthorization(ctx); e != nil {
		return e
	}
	if b.path != "" {
		if e = os.MkdirAll(filepath.Dir(b.path), 0700); e != nil {
			return e
		}
		if _, e = packagefs.LstatNoSymlink(filepath.Dir(b.path)); e != nil {
			return e
		}
		f, e := os.CreateTemp(filepath.Dir(b.path), ".commerce-*")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		if e = f.Chmod(0600); e == nil {
			_, e = f.Write(body)
		}
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
		if e = b.unchanged(); e != nil {
			return e
		}
		if e = virtualcurrency.CheckWriteAuthorization(ctx); e != nil {
			return e
		}
		if e = packagefs.ReplaceRegularFileNoSymlink(f.Name(), b.path); e != nil {
			return e
		}
		b.digest, b.exists = sha256.Sum256(body), true
	}
	// Mutation callbacks may retain input slices or result maps. Publish an
	// isolated snapshot so no caller can mutate state outside a transaction.
	b.state = clone(s)
	return nil
}
