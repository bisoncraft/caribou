//go:build !live

package appserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestFileServerCacheControl checks the caching policy of each serving mode:
// embedded files are revalidated by ETag, and on-disk files by modification
// time.
func TestFileServerCacheControl(t *testing.T) {
	const file = "/img/favicon-brown.png"
	get := func(diskDir string, ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		mux := chi.NewRouter()
		fileServer(mux, "/img", diskDir, sharedAssets, sharedAssetsDir, "img", "")
		req := httptest.NewRequest("GET", file, nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Embedded: stored, revalidated, a weak tag.
	rec := get("", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("embedded code = %d, wanted 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("embedded Cache-Control = %q, wanted no-cache", cc)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, wanted image/png", ct)
	}
	tag := rec.Header().Get("ETag")
	if !strings.HasPrefix(tag, `W/"`) {
		t.Fatalf("ETag = %q, wanted a weak tag", tag)
	}
	if rec.Header().Get("Last-Modified") != "" {
		t.Fatal("embedded response has Last-Modified")
	}
	size := rec.Body.Len()

	// A matching tag is answered with 304 and no body.
	rec = get("", tag)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("matching If-None-Match code = %d, wanted 304", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("304 response has a %d byte body", rec.Body.Len())
	}

	// A tag from another build gets the whole file.
	rec = get("", `W/"0000000000000000"`)
	if rec.Code != http.StatusOK || rec.Body.Len() != size {
		t.Fatalf("stale If-None-Match: code = %d, body %d bytes, wanted 200 and %d bytes",
			rec.Code, rec.Body.Len(), size)
	}
	if rec.Header().Get("ETag") != tag {
		t.Fatalf("ETag changed between requests: %q, then %q", tag, rec.Header().Get("ETag"))
	}

	// On disk: revalidated by modification time, no ETag.
	rec = get("shared", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("on-disk code = %d, wanted 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("on-disk Cache-Control = %q, wanted no-cache", cc)
	}
	if rec.Header().Get("Last-Modified") == "" {
		t.Fatal("on-disk response has no Last-Modified")
	}
	if tag := rec.Header().Get("ETag"); tag != "" {
		t.Fatalf("on-disk response has ETag %q", tag)
	}
}

// TestFileServerForcedContentType checks that a forced Content-Type, as the
// /js and /css mounts set, is sent on a full response and not replaced by
// ServeContent's detection.
func TestFileServerForcedContentType(t *testing.T) {
	const forced = "text/javascript"
	mux := chi.NewRouter()
	fileServer(mux, "/img", "", sharedAssets, sharedAssetsDir, "img", forced)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/img/favicon-brown.png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, wanted 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != forced {
		t.Fatalf("Content-Type = %q, wanted %q", ct, forced)
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("response has no ETag")
	}
}

// TestServeSPAIndexCacheControl checks that the embedded page is never
// stored, while the on-disk page is revalidated.
func TestServeSPAIndexCacheControl(t *testing.T) {
	const page = "<!DOCTYPE html><html></html>"
	defer func(orig func() ([]byte, error)) { readEmbeddedSPAIndex = orig }(readEmbeddedSPAIndex)
	readEmbeddedSPAIndex = func() ([]byte, error) { return []byte(page), nil }

	rec := httptest.NewRecorder()
	(&AppServer{}).serveSPAIndex(rec)
	if rec.Code != http.StatusOK || rec.Body.String() != page {
		t.Fatalf("embedded: code = %d, body %q", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("embedded Cache-Control = %q, wanted no-store", cc)
	}

	siteDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(siteDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(siteDir, "dist", "index.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	(&AppServer{siteDir: siteDir}).serveSPAIndex(rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("on-disk code = %d, wanted 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("on-disk Cache-Control = %q, wanted no-cache", cc)
	}
}
