package fetcher

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"edge-image/internal/allowlist"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestNewClientHasNoGlobalTimeout(t *testing.T) {
	f := New(testLogger())
	if f.client.Timeout != 0 {
		t.Fatalf("client.Timeout = %v, want 0 (per-request context timeout should control)", f.client.Timeout)
	}
}

func TestFetchImageRangeWhenOriginIgnoresRange(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 128*1024) // 128KB > DefaultMetaRange (64KB)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Origin ignores Range header and returns full 200 OK
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	f := New(testLogger())
	res, err := f.FetchImageRange(srv.URL+"/photo.jpg", DefaultMetaRange)
	if err != nil {
		t.Fatalf("FetchImageRange failed when origin returned 200 OK: %v", err)
	}
	if len(res.Buffer) != DefaultMetaRange {
		t.Fatalf("len(Buffer) = %d, want %d", len(res.Buffer), DefaultMetaRange)
	}
	if res.SourceSize != int64(len(payload)) {
		t.Fatalf("SourceSize = %d, want %d", res.SourceSize, len(payload))
	}
}

func TestFetchImageChunkedExceedsMaxBytes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		flusher, _ := w.(http.Flusher)
		chunk := bytes.Repeat([]byte("B"), 1024)
		for i := 0; i < 10; i++ {
			_, _ = w.Write(chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	f := New(testLogger())
	f.maxBytes = 2048

	_, err := f.FetchImage(srv.URL + "/huge.png")
	if err == nil {
		t.Fatal("expected error for response exceeding maxBytes")
	}
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Retryable {
		t.Fatalf("expected non-retryable FetchError, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "exceeds 2048 bytes") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRedirectBlockedByAllowlist(t *testing.T) {
	disallowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret"))
	}))
	defer disallowed.Close()

	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://evil.example.com/secret.jpg", http.StatusFound)
	}))
	defer allowed.Close()

	t.Setenv("IMAGE_URL_ALLOWLIST", "127.0.0.1")
	al := allowlist.NewFromEnv()
	f := New(testLogger()).WithAllowlist(al)

	_, err := f.FetchImage(allowed.URL + "/redir")
	if err == nil {
		t.Fatal("expected redirect to disallowed host to fail")
	}
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Retryable {
		t.Fatalf("expected non-retryable FetchError, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "IMAGE_URL_ALLOWLIST") {
		t.Fatalf("unexpected error: %v", err)
	}
}
