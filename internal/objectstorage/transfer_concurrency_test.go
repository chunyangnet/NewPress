package objectstorage

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestRemoteTransferPreservesTargetCreatedDuringSourceRead(t *testing.T) {
	for _, action := range []string{"upload", "copy", "move"} {
		t.Run(action, func(t *testing.T) {
			s, _, _, memory := storageFixture(t)
			const source, target = "assets/source.txt", "assets/new.txt"
			original, concurrent := []byte("original source"), []byte("created by another client")
			info := ObjectInfo{Size: int64(len(original)), ContentType: "text/plain", SHA256: transferChecksum(original), ETag: `"original-version"`}
			memory.objects[source], memory.metadata[source] = bytes.Clone(original), info
			createTarget := func() {
				memory.mu.Lock()
				defer memory.mu.Unlock()
				memory.objects[target] = bytes.Clone(concurrent)
				memory.metadata[target] = ObjectInfo{Size: int64(len(concurrent)), ContentType: "text/plain"}
			}
			backend := &transferSourceBackend{memoryBackend: memory, source: source, data: bytes.Clone(original), info: info, sourceRead: createTarget}
			s.factory = func(Profile) (Backend, error) { return backend, nil }
			var err error
			if action == "upload" {
				reader := &transferFinalReader{data: bytes.Clone(original), finish: createTarget}
				err = s.RemoteUpload(t.Context(), "primary", target, s.settings.Version, reader, "text/plain")
			} else {
				err = s.RemoteAction(t.Context(), "primary", source, "primary", target, action, s.settings.Version)
			}
			if !errors.Is(err, ErrTargetExists) {
				t.Errorf("want target conflict, got %v", err)
			}
			if !bytes.Equal(memory.objects[target], concurrent) {
				t.Errorf("destination overwritten: got %q, want %q", memory.objects[target], concurrent)
			}
			if !bytes.Equal(memory.objects[source], original) || memory.deletes != 0 {
				t.Error("conflicting transfer removed its source")
			}
		})
	}
}

func TestRemoteMovePreservesSourceChangedDuringVerification(t *testing.T) {
	s, _, _, memory := storageFixture(t)
	const source, target = "assets/source.txt", "assets/new.txt"
	original, changed := []byte("original source"), []byte("new independent source version")
	info := ObjectInfo{Size: int64(len(original)), ContentType: "text/plain", SHA256: transferChecksum(original), ETag: `"first-version"`}
	memory.objects[source], memory.metadata[source] = bytes.Clone(original), info
	backend := &transferSourceBackend{memoryBackend: memory, source: source, data: bytes.Clone(original), info: info}
	backend.targetRead = func() {
		memory.mu.Lock()
		defer memory.mu.Unlock()
		memory.objects[source] = bytes.Clone(changed)
		memory.metadata[source] = ObjectInfo{Size: int64(len(changed)), ContentType: "text/plain", SHA256: transferChecksum(changed), ETag: `"second-version"`}
	}
	s.factory = func(Profile) (Backend, error) { return backend, nil }
	err := s.RemoteAction(t.Context(), "primary", source, "primary", target, "move", s.settings.Version)
	var incomplete *MoveIncompleteError
	if !errors.Is(err, ErrSourceChanged) || !errors.As(err, &incomplete) {
		t.Errorf("want incomplete move and source conflict, got %v", err)
	}
	if !bytes.Equal(memory.objects[source], changed) || memory.deletes != 0 {
		t.Errorf("changed source removed: got %q, deletes=%d", memory.objects[source], memory.deletes)
	}
	reader, _, openErr := memory.Open(t.Context(), target)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer reader.Close()
	copied, readErr := io.ReadAll(reader)
	if readErr != nil || !bytes.Equal(copied, original) {
		t.Fatalf("verified copy lost: %q, %v", copied, readErr)
	}
}
