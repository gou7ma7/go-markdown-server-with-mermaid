package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScriptLibraryConfigReloadsDirectoryAndCategories(t *testing.T) {
	s := libraryServer(t)
	writeContentFile(t, s.contentDir, "scripts/我的脚本.user.js", "// ==UserScript==\n// @name 我的脚本\n// @category 工具\n// ==/UserScript==\nvoid 0;")
	file := filepath.Join(s.contentDir, ".script-library.json")
	if err := os.WriteFile(file, []byte(`{"directory":"scripts","categories":{"我的脚本.user.js":"导航"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil || len(items) != 2 || items[0].Filename != "我的脚本.user.js" || items[0].Category != "导航" {
		t.Fatal("configuration was not applied", err)
	}
	page := libraryRequest(s, "GET", "/__scripts/", "", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "<option>导航</option>") {
		t.Fatal("filter omits configured categories")
	}
	if err := os.WriteFile(file, []byte(`{"directory":"scripts"}`), 0600); err != nil {
		t.Fatal(err)
	}
	items, err = s.libraryScripts(libraryCatalogRequest())
	if err != nil || items[0].Category != "工具" {
		t.Fatal("refresh did not reload metadata category")
	}
	if err := os.WriteFile(file, []byte(`{"directory":"js_backup"}`), 0600); err != nil {
		t.Fatal(err)
	}
	items, err = s.libraryScripts(libraryCatalogRequest())
	if err != nil || items[0].Filename != "reader.js" {
		t.Fatal("directory change needs a restart")
	}
}

func TestScriptLibraryRejectsInvalidAndSymlinkConfig(t *testing.T) {
	s := libraryServer(t)
	file := filepath.Join(s.contentDir, ".script-library.json")
	for _, config := range []string{`{"directory":"../secret"}`, `{"directory":"/tmp"}`, `{"unknown":true}`, `broken`} {
		if err := os.WriteFile(file, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		if libraryRequest(s, "GET", "/__scripts/", "", nil).Code != 503 {
			t.Fatal("invalid configuration was ignored")
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(external, []byte(`{"directory":"js_backup"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, file); err != nil {
		t.Fatal(err)
	}
	if libraryRequest(s, "GET", "/__scripts/", "", nil).Code != 503 {
		t.Fatal("symlink configuration was accepted")
	}
}

func TestInjectionProbeMatchesTheCurrentReaderHost(t *testing.T) {
	r := libraryCatalogRequest()
	r.Host = "new-reader.example:8090"
	code, err := scriptProbeSource(r)
	if err != nil || !strings.Contains(string(code), "// @match http://new-reader.example:8090/*") || strings.Contains(string(code), "{{MATCH}}") {
		t.Fatal("probe was tied to an old deployment")
	}
	r.Header.Set("X-Forwarded-Proto", "https")
	code, err = scriptProbeSource(r)
	if err != nil || !strings.Contains(string(code), "// @match https://new-reader.example:8090/*") {
		t.Fatal("HTTPS reader match is missing")
	}
	r.Host = "bad\n// @grant all"
	if _, err := scriptProbeSource(r); err == nil {
		t.Fatal("invalid host changed userscript metadata")
	}
}

func TestScriptMarkersReloadWithoutChangingSources(t *testing.T) {
	s := libraryServer(t)
	file := filepath.Join(s.contentDir, ".script-library.json")
	if err := os.WriteFile(file, []byte(`{"directory":"js_backup","markers":{"reader.js":{"selectors":["#reading-ui"],"attribute":"data-version","value":"2"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil || items[0].Marker == nil || items[0].Marker.Value != "2" {
		t.Fatal("marker missing", err)
	}
	checksum := items[0].SHA256
	if err := os.WriteFile(file, []byte(`{"directory":"js_backup","markers":{"reader.js":{"selectors":["#new-ui"]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	items, err = s.libraryScripts(libraryCatalogRequest())
	if err != nil || items[0].Marker.Selectors[0] != "#new-ui" || items[0].SHA256 != checksum {
		t.Fatal("marker reload changed script source", err)
	}
	for _, marker := range []string{`{"selectors":[]}`, `{"selectors":[""]}`, `{"selectors":["html"],"value":"1"}`, `{"selectors":["html"],"code":"alert(1)"}`} {
		if err := os.WriteFile(file, []byte(`{"directory":"js_backup","markers":{"reader.js":`+marker+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		if libraryRequest(s, "GET", "/__scripts/", "", nil).Code != 503 {
			t.Fatal("invalid marker accepted", marker)
		}
	}
}
