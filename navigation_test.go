package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNavigationOrdersByModificationTimeAndRefreshes(t *testing.T) {
	server := testServer(t, "# Home\n", true)
	now := time.Now().Truncate(time.Second)
	files := []struct {
		name string
		age  time.Duration
	}{
		{"index.md", 2 * time.Hour},
		{"a-old.md", 4 * time.Hour},
		{"z-new.md", 10 * time.Second},
		{"b-tie.md", 10 * time.Second},
		{"m-middle.md", 20 * time.Second},
		{"docs/newest.md", 5 * time.Second},
	}
	for _, file := range files {
		writeContentFile(t, server.contentDir, file.name, "# Document\n")
		modified := now.Add(-file.age)
		if err := os.Chtimes(filepath.Join(server.contentDir, file.name), modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	active := filepath.Join(server.contentDir, "a-old.md")
	items, err := server.directoryItems(filepath.Dir(active), active)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/b-tie", "/z-new", "/m-middle", "/", "/a-old", "/docs/"}
	if len(items) != len(want) {
		t.Fatalf("navigation has %d items, want %d", len(items), len(want))
	}
	for i, href := range want {
		if items[i].Href != href {
			t.Errorf("navigation[%d] = %q, want %q", i, items[i].Href, href)
		}
		if items[i].Active != (href == "/a-old") {
			t.Errorf("incorrect active state for %q", href)
		}
	}
	// A subsequent request must reflect a newly modified document.
	if err := os.Chtimes(active, now, now); err != nil {
		t.Fatal(err)
	}
	items, err = server.directoryItems(filepath.Dir(active), active)
	if err != nil {
		t.Fatal(err)
	}
	if items[0].Href != "/a-old" || !items[0].Active {
		t.Fatalf("updated document should be first and active, got %+v", items[0])
	}
}

func TestSkipToContentPrecedesNavigationOnEveryPage(t *testing.T) {
	server := testServer(t, "# Home\n", true)
	writeContentFile(t, server.contentDir, "article.md", "# Article\n")
	for _, route := range []string{"/", "/article"} {
		response := get(t, server.Handler(), route)
		if response.Code != 200 {
			t.Fatalf("%s: unexpected HTTP status %d", route, response.Code)
		}
		body := response.Body.String()
		link := `<a class="skip-to-content" href="#markdown-main-content">跳转到正文</a>`
		target := `<main id="markdown-main-content" tabindex="-1">`
		linkIndex := strings.Index(body, link)
		navIndex := strings.Index(body, `<nav aria-label="Markdown navigation">`)
		mainIndex := strings.Index(body, target)
		if linkIndex < 0 || navIndex <= linkIndex || mainIndex <= navIndex {
			t.Errorf("%s: expected skip link, original navigation, then main target", route)
		}
		if strings.Count(body, `id="markdown-main-content"`) != 1 {
			t.Errorf("%s: expected a unique jump target", route)
		}
	}
}
