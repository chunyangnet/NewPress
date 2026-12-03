package linkpage

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

type metadataObservedBody struct {
	io.Reader
	afterRead, afterClose func()
	reads, closes         int
}

func (b *metadataObservedBody) Read(p []byte) (int, error) {
	b.reads++
	n, err := b.Reader.Read(p)
	if b.afterRead != nil {
		f := b.afterRead
		b.afterRead = nil
		f()
	}
	return n, err
}

func (b *metadataObservedBody) Close() error {
	b.closes++
	if b.afterClose != nil {
		f := b.afterClose
		b.afterClose = nil
		f()
	}
	return nil
}

func TestLinkMetadataExtractionAuthority(t *testing.T) {
	for _, boundary := range []string{"before-request", "document-headers", "document-body", "document-failure", "redirect-close", "icon-headers", "icon-body", "icon-failure", "final", "allowed"} {
		t.Run(boundary, func(t *testing.T) {
			denied := errors.New("authority changed")
			revoked := boundary == "before-request"
			var icon bytes.Buffer
			if err := png.Encode(&icon, image.NewNRGBA(image.Rect(0, 0, 4, 4))); err != nil {
				t.Fatal(err)
			}
			var requests []string
			var bodies []*metadataObservedBody
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			client.Transport = metadataRoundTripper(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.URL.Path)
				isIcon := r.URL.Path == "/icon.png"
				if (boundary == "document-failure" && !isIcon) || (boundary == "icon-failure" && isIcon) {
					revoked = true
					return nil, errors.New("PRIVATE-TRANSPORT-DETAIL")
				}
				body := &metadataObservedBody{Reader: strings.NewReader(`<html><title>PRIVATE-METADATA</title><link rel="icon" href="/icon.png"></html>`)}
				status, headers := 200, make(http.Header)
				headers.Set("Content-Type", "text/html")
				if isIcon {
					body.Reader = bytes.NewReader(icon.Bytes())
					headers.Set("Content-Type", "image/png")
				}
				if boundary == "redirect-close" {
					status = 302
					headers.Set("Location", "https://example.org/second")
					body.afterClose = func() { revoked = true }
				}
				if boundary == "document-headers" && !isIcon || boundary == "icon-headers" && isIcon {
					revoked = true
				}
				if boundary == "document-body" && !isIcon || boundary == "icon-body" && isIcon {
					body.afterRead = func() { revoked = true }
				}
				bodies = append(bodies, body)
				return &http.Response{StatusCode: status, Header: headers, Body: body, Request: r}, nil
			})
			postIconChecks := 0
			check := func(context.Context) error {
				if boundary == "final" && len(bodies) == 2 && bodies[1].closes > 0 {
					postIconChecks++
					if postIconChecks > 1 {
						revoked = true
					}
				}
				if revoked {
					return denied
				}
				return nil
			}
			m, err := extractMetadata(t.Context(), client, "https://example.com/", check)
			if boundary == "allowed" {
				if err != nil || m.Title != "PRIVATE-METADATA" || m.Logo == "" || m.Notice != "" {
					t.Fatal("allowed extraction", m, err)
				}
			} else if !errors.Is(err, denied) || m != (Metadata{}) {
				t.Fatal("revoked metadata returned", m, err)
			}
			wantCalls := 1
			if boundary == "before-request" {
				wantCalls = 0
			}
			if strings.HasPrefix(boundary, "icon-") || boundary == "final" || boundary == "allowed" {
				wantCalls = 2
			}
			if len(requests) != wantCalls {
				t.Fatal("unexpected further network request", requests, wantCalls)
			}
			for i, b := range bodies {
				if b.closes != 1 {
					t.Error("response body close count", i, b.closes)
				}
				if boundary == "document-headers" || boundary == "icon-headers" && i == 1 {
					if b.reads != 0 {
						t.Error("denied response was read", i, b.reads)
					}
				}
			}
		})
	}
}

func TestLinkMetadataExpectedRemoteFailures(t *testing.T) {
	for _, failure := range []string{"document-network", "document-status", "document-size", "non-html", "redirect-limit", "unsafe-redirect", "icon-network", "icon-status", "icon-format"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			client.Transport = metadataRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls++
				isIcon := r.URL.Path == "/favicon.ico"
				if failure == "document-network" || isIcon && failure == "icon-network" {
					return nil, errors.New("PRIVATE-NETWORK-FAULT")
				}
				status, headers, data := 200, make(http.Header), `<html><title>Example</title></html>`
				headers.Set("Content-Type", "text/html")
				switch {
				case failure == "document-status", isIcon && failure == "icon-status":
					status = 503
					data = "PRIVATE-REMOTE-FAULT"
				case failure == "document-size":
					data = strings.Repeat("x", (1<<20)+1)
				case failure == "non-html":
					headers.Set("Content-Type", "application/json")
					data = "PRIVATE-REMOTE-FAULT"
				case failure == "redirect-limit":
					status = 302
					headers.Set("Location", "https://example.org/redirect")
				case failure == "unsafe-redirect":
					status = 302
					headers.Set("Location", "http://127.0.0.1/private")
				}
				return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(data)), Request: r}, nil
			})
			m, err := extractMetadata(t.Context(), client, "https://example.com/", nil)
			if strings.HasPrefix(failure, "icon-") {
				if err != nil || m.Title != "Example" || m.Logo != "" || m.Notice == "" || calls != 2 {
					t.Fatal("optional icon failure", m, err, calls)
				}
			} else if failure == "unsafe-redirect" {
				if !errors.Is(err, ErrInvalid) || calls != 1 || m != (Metadata{}) {
					t.Fatal("unsafe redirect followed", err, calls)
				}
			} else {
				var remote *MetadataError
				if !errors.As(err, &remote) || strings.Contains(err.Error(), "PRIVATE-") || m != (Metadata{}) {
					t.Fatal("unsafe remote failure", m, err)
				}
				if failure == "redirect-limit" && calls != 4 {
					t.Error("redirect bound", calls)
				}
			}
		})
	}
}
