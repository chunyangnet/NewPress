package objectstorage

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type storageRequestBody struct {
	io.Reader
	closed bool
}

func (b *storageRequestBody) Close() error { b.closed = true; return nil }

func TestStorageTransportClosesRejectedBody(t *testing.T) {
	client, err := newStorageHTTPClient(sdkTestProfile("https://storage.example"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	for _, target := range []string{"https://another.example/file", "http://storage.example/file", "https://storage.example/file#fragment"} {
		t.Run(target, func(t *testing.T) {
			body := &storageRequestBody{Reader: strings.NewReader("upload bytes")}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, target, body)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := client.Do(req); err == nil {
				t.Fatal("request escaped the configured storage")
			}
			if !body.closed {
				t.Error("rejected storage request left its body open")
			}
		})
	}
}
