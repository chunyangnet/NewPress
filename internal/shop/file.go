package shop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sync/semaphore"
	"newpress.local/newpress/internal/packagefs"
)

type FileBackend struct {
	gate     *semaphore.Weighted
	path     string
	snapshot []byte
	digest   [32]byte
	exists   bool
}

func NewFileBackend(path string) (*FileBackend, error) {
	state := InitialState()
	b := &FileBackend{path: path, gate: semaphore.NewWeighted(1)}
	if path != "" {
		body, ok, e := readStateFile(path)
		if e != nil {
			return nil, e
		}
		if ok {
			if state, e = packagefs.DecodeJSON[State](bytes.NewReader(body), MaxStateBytes, "shop state"); e != nil {
				return nil, e
			}
			NormalizeState(&state)
			if e = ValidateState(state); e != nil {
				return nil, e
			}
			b.digest, b.exists = sha256.Sum256(body), true
		}
	}
	// Publish immutable canonical bytes. Each caller decodes its own state.
	var err error
	b.snapshot, err = json.Marshal(state)
	if err != nil {
		return nil, err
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
	body, ok, e := readStateFile(b.path)
	if e != nil {
		return e
	}
	if ok != b.exists || ok && sha256.Sum256(body) != b.digest {
		return ErrUnavailable
	}
	return nil
}
func decodeSnapshot(ctx context.Context, body []byte) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(body, &state); err != nil {
		return State{}, err
	}
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	NormalizeState(&state)
	return state, nil
}

func (b *FileBackend) Read(ctx context.Context) (State, error) {
	if err := b.gate.Acquire(ctx, 1); err != nil {
		return State{}, err
	}
	err := b.unchanged()
	body := b.snapshot
	b.gate.Release(1)
	if err != nil {
		return State{}, err
	}
	return decodeSnapshot(ctx, body)
}
func (b *FileBackend) Update(ctx context.Context, fn func(*State) error) error {
	if err := b.gate.Acquire(ctx, 1); err != nil {
		return err
	}
	defer b.gate.Release(1)
	if err := b.unchanged(); err != nil {
		return err
	}
	s, err := decodeSnapshot(ctx, b.snapshot)
	if err != nil {
		return err
	}
	if e := fn(&s); e != nil {
		return e
	}
	if err := ctx.Err(); err != nil {
		return err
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
	if e = ctx.Err(); e != nil {
		return e
	}
	if bytes.Equal(body, b.snapshot) {
		return nil
	}
	if b.path != "" {
		if e = os.MkdirAll(filepath.Dir(b.path), 0700); e != nil {
			return e
		}
		if _, e = packagefs.LstatNoSymlink(filepath.Dir(b.path)); e != nil {
			return e
		}
		f, e := os.CreateTemp(filepath.Dir(b.path), ".shop-*")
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
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = packagefs.ReplaceRegularFileNoSymlink(f.Name(), b.path); e != nil {
			return e
		}
		b.digest, b.exists = sha256.Sum256(body), true
	}
	b.snapshot = body
	return nil
}
