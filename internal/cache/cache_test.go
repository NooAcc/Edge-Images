package cache

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestBuildCacheKeyNSFW(t *testing.T) {
	a := BuildCacheKey("nsfw", "https://e/x", "modelA", "0.5000")
	if !strings.HasPrefix(a, "nsfw:") {
		t.Fatal(a)
	}
	if a != BuildCacheKey("nsfw", "https://e/x", "modelA", "0.5000") {
		t.Fatal("key is not stable")
	}
	if a == BuildCacheKey("nsfw", "https://e/x", "modelB", "0.5000") {
		t.Fatal("model ID is not part of the key")
	}
	if a == BuildCacheKey("nsfw", "https://e/x", "modelA", "0.6000") {
		t.Fatal("threshold is not part of the key")
	}
	if a == BuildCacheKey("nsfw", "https://e/y", "modelA", "0.5000") {
		t.Fatal("URL is not part of the key")
	}
}

func TestBuildCacheKeyProcessedUnchanged(t *testing.T) {
	got := BuildCacheKey("processed", "https://e/x", "800", "600")
	if !strings.HasPrefix(got, "processed:") {
		t.Fatal(got)
	}
	if got == BuildCacheKey("processed", "https://e/x", "400", "600") {
		t.Fatal("processed params are not part of the key")
	}
}

func TestDiskInitFailureDisablesDiskTier(t *testing.T) {
	// Pass a regular file as basePath so MkdirAll fails.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := New(1, 1, blocker, log)
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}
	defer c.Close()

	if c.maxBytes != 0 {
		t.Fatalf("maxBytes = %d, want 0 when disk init fails", c.maxBytes)
	}
}

func TestConcurrentSetGetAtomicMetadata(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c, err := New(0, 1, t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	key := BuildCacheKey("processed", "https://example.com/a.jpg", "800")
	payload := bytes.Repeat([]byte("WEBP"), 4096)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				c.Set(key, &Entry{Buffer: payload, ContentType: "image/webp"})
				if e, ok := c.Get(key); ok {
					if e.ContentType != "image/webp" {
						t.Errorf("ContentType = %q, want image/webp", e.ContentType)
					}
					if !bytes.Equal(e.Buffer, payload) {
						t.Errorf("corrupted buffer read: len=%d", len(e.Buffer))
					}
				}
			}
		}()
	}
	wg.Wait()
}
