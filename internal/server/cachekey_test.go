package server

import "testing"

func TestBuildProcessedCacheKeyIncludesBackground(t *testing.T) {
	const src = "https://example.com/a.jpg"
	const base = "width=800&height=600&crop=none"

	key := func(extra string) string {
		q := base
		if extra != "" {
			q += "&" + extra
		}
		return buildProcessedCacheKey(parseTestParams(t, src, q))
	}

	red := key("background=FF0000")
	blue := key("background=0000FF")
	if red == blue {
		t.Fatal("different background colours must not share a cache key")
	}

	// Same colour written differently must hit the same entry.
	if got := key("background=%23ff0000"); got != red {
		t.Fatalf("#ff0000 and FF0000 should normalise to the same key: %s != %s", got, red)
	}

	// Default (white) and an explicit FFFFFF are equivalent.
	if key("") != key("background=FFFFFF") {
		t.Fatal("default background and explicit FFFFFF should share a key")
	}

	// Invalid values fall back to white, so they must match the default too.
	if key("background=zzz") != key("") {
		t.Fatal("invalid background should fall back to the default key")
	}

	// A non-white background must differ from the default.
	if red == key("") {
		t.Fatal("non-white background must differ from the default key")
	}
}
