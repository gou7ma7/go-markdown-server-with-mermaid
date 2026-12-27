package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNestedDocumentPutAppendAndVersionChecks(t *testing.T) {
	s := syncTestServer(t, "nas")
	if err := os.MkdirAll(filepath.Join(s.contentDir, "progress", "学习"), 0755); err != nil {
		t.Fatal(err)
	}
	name := "progress/学习/每日记录.md"
	endpoint := (&url.URL{Path: "/api/v1/documents/" + name}).EscapedPath()
	put := writeAPIRequest(t, s, "PUT", endpoint, "sync-test-token", "# Initial\n")
	if put.Code != 200 {
		t.Fatal(put.Code, put.Body.String())
	}
	assertFile(t, s, name, []byte("# Initial\n"))
	r := httptest.NewRequest("PUT", endpoint, strings.NewReader("# Wrong version"))
	r.Header.Set("X-API-Write-Token", "sync-test-token")
	r.Header.Set("If-Match", `"wrong-version"`)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 412 {
		t.Fatal("wrong revision accepted", w.Code)
	}
	assertFile(t, s, name, []byte("# Initial\n"))
	body := `{"title":"Update","content":"New section"}`
	var etag string
	for i := 0; i < 2; i++ {
		r = httptest.NewRequest("POST", endpoint+"/append", strings.NewReader(body))
		r.Header.Set("X-API-Write-Token", "sync-test-token")
		r.Header.Set("X-Operation-ID", "nested-append-once")
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		etag = w.Header().Get("ETag")
	}
	data, _ := os.ReadFile(filepath.Join(s.contentDir, filepath.FromSlash(name)))
	if strings.Count(string(data), "New section") != 1 || etag == "" {
		t.Fatal("append replay was not idempotent")
	}
	if get(t, s.Handler(), "/raw/"+strings.TrimPrefix((&url.URL{Path: "/" + name}).EscapedPath(), "/")).Body.String() != string(data) {
		t.Fatal("raw readback differs")
	}
	if get(t, s.Handler(), "/progress/%E5%AD%A6%E4%B9%A0/%E6%AF%8F%E6%97%A5%E8%AE%B0%E5%BD%95").Code != 200 {
		t.Fatal("nested reader link unavailable")
	}
}

func TestNestedDocumentPathsRejectEscapesAndMissingDirectory(t *testing.T) {
	s := syncTestServer(t, "nas")
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(s.contentDir, "outside")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../escape.md", "a/../escape.md", "/absolute.md", "a//escape.md", "a\\escape.md", ".sync-state.json.md", "assets/file.md"} {
		if validateDocumentPath(path) == nil {
			t.Fatalf("invalid path accepted: %s", path)
		}
	}
	if writeAPIRequest(t, s, "PUT", "/api/v1/documents/outside/escape.md", "sync-test-token", "# Escape").Code != 400 {
		t.Fatal("symlink path accepted")
	}
	if writeAPIRequest(t, s, "PUT", "/api/v1/documents/missing/file.md", "sync-test-token", "# Missing").Code != 404 {
		t.Fatal("missing parent was not reported")
	}
	if writeAPIRequest(t, s, "PUT", "/api/v1/documents/missing/file.md", "", "# Anonymous").Code != http.StatusUnauthorized {
		t.Fatal("nested path bypassed token")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("file escaped content directory")
	}
}
