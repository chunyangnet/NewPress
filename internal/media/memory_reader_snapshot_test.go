package media

import (
	"bytes"
	"io"
	"testing"
)

func TestMemoryObjectReadersRetainDeletedSnapshot(t *testing.T) {
	m, err := NewManager("")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("%PDF-1.4 original data")
	item, err := m.Upload(t.Context(), bytes.NewReader(payload), UploadInput{Filename: "fixture.pdf"}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	_, first, err := m.Open(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_, second, err := m.OpenStorageObject(item.ID, item.ObjectKey)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	prefix := make([]byte, 6)
	if _, err := io.ReadFull(first, prefix); err != nil {
		t.Fatal(err)
	}
	trashed, err := m.Trash(item.ID, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(item.ID, trashed.Version); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(first)
	if err != nil || !bytes.Equal(rest, payload[len(prefix):]) {
		t.Fatalf("first snapshot changed: %q, %v", rest, err)
	}
	whole, err := io.ReadAll(second)
	if err != nil || !bytes.Equal(whole, payload) {
		t.Fatalf("second snapshot changed: %q, %v", whole, err)
	}
}

func BenchmarkOpenMemoryObjectSnapshot(b *testing.B) {
	m, err := NewManager("")
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("x"), 1<<20)
	copy(payload, "%PDF-1.4")
	item, err := m.Upload(b.Context(), bytes.NewReader(payload), UploadInput{Filename: "fixture.pdf"}, int64(len(payload)))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	var prefix [8]byte
	for b.Loop() {
		_, reader, err := m.Open(item.ID)
		if err != nil {
			b.Fatal(err)
		}
		_, err = io.ReadFull(reader, prefix[:])
		reader.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
}
