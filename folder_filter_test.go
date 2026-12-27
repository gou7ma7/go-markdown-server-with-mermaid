package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderFilterAppliesAtEveryNavigationLevel(t *testing.T) {
	t.Setenv("FOLDER_FILTER", "js_backup,images,lost+found,drafts, cache, ,")
	s := managedServer(t)
	for _, directory := range []string{"js_backup", "images", "lost+found", ".hidden", "drafts", "cache", "visible", "docs"} {
		for _, parent := range []string{"", "docs"} {
			if err := os.MkdirAll(filepath.Join(s.contentDir, parent, directory), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeContentFile(t, s.contentDir, "images.md", "# Visible file, not a folder")
	for _, directory := range []string{"", "docs"} {
		items, err := s.directoryItems(filepath.Join(s.contentDir, directory), "")
		if err != nil {
			t.Fatal(err)
		}
		visible := false
		for _, item := range items {
			if item.IsDirectory && (item.Label == "js_backup" || item.Label == "images" || item.Label == "lost+found" || item.Label == ".hidden" || item.Label == "drafts" || item.Label == "cache") {
				t.Fatalf("filtered directory appears in %q: %q", directory, item.Label)
			}
			visible = visible || item.IsDirectory && item.Label == "visible"
		}
		if !visible {
			t.Fatal("ordinary folder disappeared")
		}
		response := get(t, s.Handler(), folderRoute(directory))
		if response.Code != 200 {
			t.Fatal(response.Code)
		}
		for _, name := range []string{"js_backup", "images", "lost+found", ".hidden", "drafts", "cache"} {
			href := `href="` + folderRoute(filepath.ToSlash(filepath.Join(directory, name))) + `"`
			if strings.Contains(response.Body.String(), href) {
				t.Fatalf("filtered folder rendered: %s", href)
			}
		}
	}
	if !strings.Contains(get(t, s.Handler(), "/").Body.String(), `href="/images"`) {
		t.Fatal("folder filter hid a Markdown file with a similar name")
	}
}

func TestFolderFilterCanReplaceDefaultsOrShowOrdinaryFolders(t *testing.T) {
	for _, value := range []string{"archive", ""} {
		t.Setenv("FOLDER_FILTER", value)
		s := managedServer(t)
		for _, name := range []string{"images", "js_backup", "lost+found", "archive", ".hidden"} {
			if err := os.MkdirAll(filepath.Join(s.contentDir, name), 0700); err != nil {
				t.Fatal(err)
			}
		}
		page := get(t, s.Handler(), "/").Body.String()
		items, err := s.directoryItems(s.contentDir, "")
		if err != nil {
			t.Fatal(err)
		}
		visible := map[string]bool{}
		for _, item := range items {
			visible[item.Path] = true
		}
		for _, name := range []string{"images", "js_backup", "lost+found"} {
			if !visible[name] {
				t.Fatalf("override still hides %s", name)
			}
		}
		if strings.Contains(page, `href="/.hidden/"`) {
			t.Fatal("internal folder visible")
		}
		if strings.Contains(page, `href="/archive/"`) != (value == "") {
			t.Fatal("ordinary filter was not replaced")
		}
	}
}

func TestFilteredImageFolderRemainsReadableAndSynchronizable(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	picture := pngFixture(t)
	writeContentFile(t, cloud.contentDir, "images/pic.png", string(picture))
	syncPut(t, cloud, "picture.md", "# Picture\n\n![Image](images/pic.png)\n")
	refreshTest(t, cloud)
	if strings.Contains(get(t, cloud.Handler(), "/").Body.String(), `href="/images/"`) {
		t.Fatal("image folder still listed")
	}
	page := get(t, cloud.Handler(), "/picture")
	if page.Code != 200 || !strings.Contains(page.Body.String(), `src="/raw/images/pic.png"`) {
		t.Fatal("article image reference changed")
	}
	raw := get(t, cloud.Handler(), "/raw/images/pic.png")
	if raw.Code != 200 || !bytes.Equal(raw.Body.Bytes(), picture) {
		t.Fatal("filtered folder blocked an image")
	}
	if err := nas.runFileSync(testPeer(t, cloud, nil), false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "images/pic.png", picture)
	assertFile(t, nas, "picture.md", []byte("# Picture\n\n![Image](images/pic.png)\n"))
}
