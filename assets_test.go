package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstPartyAssetsRevalidateAcrossUpgrade(t *testing.T) {
	request := httptest.NewRequest("GET", "/asset.js", nil)
	old := httptest.NewRecorder()
	staticAssetHandler("text/javascript", []byte("old release"), false)(old, request)
	if old.Header().Get("Cache-Control") != "no-cache" || old.Header().Get("ETag") == "" {
		t.Fatal("missing revalidation policy")
	}
	request.Header.Set("If-None-Match", old.Header().Get("ETag"))
	unchanged := httptest.NewRecorder()
	staticAssetHandler("text/javascript", []byte("old release"), false)(unchanged, request)
	if unchanged.Code != 304 || unchanged.Body.Len() != 0 {
		t.Fatal("unchanged release should revalidate without downloading")
	}
	upgraded := httptest.NewRecorder()
	staticAssetHandler("text/javascript", []byte("new release"), false)(upgraded, request)
	if upgraded.Code != 200 || upgraded.Body.String() != "new release" || upgraded.Header().Get("ETag") == old.Header().Get("ETag") {
		t.Fatal("cached release hid upgraded content")
	}
	if assetURL("/asset.js", []byte("old release")) == assetURL("/asset.js", []byte("new release")) {
		t.Fatal("upgraded HTML would keep the old immutable cache key")
	}
}

func TestEmptyReaderUsesDefaultStyleWithoutCreatingArticles(t *testing.T) {
	directory := t.TempDir()
	s := NewServer(directory, "8080", true)
	if get(t, s.Handler(), "/").Code != 200 {
		t.Fatal("empty reader is unavailable")
	}
	style := get(t, s.Handler(), "/style.css")
	if style.Code != 200 || !bytes.Equal(style.Body.Bytes(), readerDefaultStyle) {
		t.Fatal("default style unavailable")
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatal("reading an empty directory created sample content")
	}
	custom := []byte("body { color: black; }")
	if err := os.WriteFile(filepath.Join(directory, "style.css"), custom, 0600); err != nil {
		t.Fatal(err)
	}
	oldURL := s.readerStyleURL()
	style = get(t, s.Handler(), "/style.css")
	if !bytes.Equal(style.Body.Bytes(), custom) {
		t.Fatal("custom NAS style was replaced")
	}
	if err := os.WriteFile(filepath.Join(directory, "style.css"), []byte("body { color: blue; }"), 0600); err != nil {
		t.Fatal(err)
	}
	if oldURL == s.readerStyleURL() {
		t.Fatal("style edit did not change HTML cache key")
	}
}

func TestCurrentPagesReferenceRevisedFirstPartyAssets(t *testing.T) {
	s := testServer(t, "# Diagram\n\n```mermaid\ngraph LR\nA-->B\n```\n", true)
	for _, route := range []string{"/", "/__scripts/", "/__diag/"} {
		page := get(t, s.Handler(), route)
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "?v=") {
			t.Fatalf("%s omits revised asset URLs", route)
		}
	}
}
