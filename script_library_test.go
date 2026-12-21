package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func libraryServer(t *testing.T) *Server {
	s := managedServer(t)
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	writeContentFile(t, s.contentDir, "js_backup/reader.js", "// ==UserScript==\n// @name English\n// @name:zh-CN 阅读测试\n// @version 2.0\n// @match *://*/*\n// @grant GM_getValue\n// ==/UserScript==\n(function(){window.reader=true;})();")
	return s
}

func libraryDeleteRequest(s *Server, form url.Values, csrf *http.Cookie, remote, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/__scripts/delete", strings.NewReader(form.Encode()))
	r.RemoteAddr, r.Host = remote, "192.168.31.214:8090"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if csrf != nil {
		r.AddCookie(csrf)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestLibraryDeleteRequiresAuthorizationCSRFAndCurrentSource(t *testing.T) {
	s := libraryServer(t)
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil {
		t.Fatal(err)
	}
	item := items[0]
	if !item.Removable || item.StoragePath != "js_backup/reader.js" || items[1].Removable {
		t.Fatal("incorrect source storage metadata")
	}
	page := libraryRequest(s, "GET", "/__scripts/", "", nil)
	var csrf *http.Cookie
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == csrfCookie {
			csrf = cookie
		}
	}
	if csrf == nil {
		t.Fatal("missing CSRF cookie")
	}
	if !strings.Contains(page.Body.String(), "删除库文件") || !strings.Contains(page.Body.String(), "在 Via 中卸载") {
		t.Fatal("missing script management UI")
	}
	form := url.Values{"id": {item.ID}, "sha256": {item.SHA256}, "csrf": {csrf.Value}}
	if libraryDeleteRequest(s, form, csrf, "203.0.113.1:2345", "").Code != 401 {
		t.Fatal("unauthorized deletion accepted")
	}
	if libraryDeleteRequest(s, form, nil, "192.168.31.20:2345", "").Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	if libraryDeleteRequest(s, form, csrf, "192.168.31.20:2345", "https://attacker.example").Code != 403 {
		t.Fatal("cross-origin deletion accepted")
	}
	form.Set("sha256", strings.Repeat("0", 64))
	if libraryDeleteRequest(s, form, csrf, "192.168.31.20:2345", "").Code != 409 {
		t.Fatal("stale source deleted")
	}
	form.Set("id", "reader-probe")
	form.Set("sha256", items[1].SHA256)
	if libraryDeleteRequest(s, form, csrf, "192.168.31.20:2345", "").Code != 400 {
		t.Fatal("built-in probe deletion accepted")
	}
	form.Set("id", "../reader.js")
	if libraryDeleteRequest(s, form, csrf, "192.168.31.20:2345", "").Code != 404 {
		t.Fatal("invalid source ID accepted")
	}
	form.Set("id", item.ID)
	form.Set("sha256", item.SHA256)
	w := libraryDeleteRequest(s, form, csrf, "192.168.31.20:2345", "")
	if w.Code != 303 || w.Header().Get("Location") != "/__scripts/?deleted=1" {
		t.Fatal("source deletion failed", w.Code)
	}
	if _, err := os.Stat(filepath.Join(s.contentDir, item.StoragePath)); !os.IsNotExist(err) {
		t.Fatal("source still exists")
	}
	if libraryRequest(s, "GET", item.SourceURL, "", nil).Code != 404 {
		t.Fatal("deleted source remains served")
	}
	entries, err := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if err != nil || len(entries) != 1 {
		t.Fatal("missing source recovery entry")
	}
	if s.cleanupSyncTrashLocked(map[string]string{}) != 0 {
		t.Fatal("document sync cleared a script recovery entry")
	}
	if err := s.restoreFromTrash(entries[0].Name()); err != nil {
		t.Fatal(err)
	}
	if libraryRequest(s, "GET", item.SourceURL, "", nil).Body.String() != string(item.Code) {
		t.Fatal("source restore did not preserve bytes")
	}
	if libraryRequest(s, "GET", "/__scripts/delete", "", nil).Code != 405 {
		t.Fatal("GET can delete sources")
	}
}

func TestLibraryDeleteRespectsConfiguredDirectory(t *testing.T) {
	s := libraryServer(t)
	writeContentFile(t, s.contentDir, ".script-library.json", `{"directory":"scripts/sub"}`)
	writeContentFile(t, s.contentDir, "scripts/sub/中文.user.js", "// ==UserScript==\n// @name 中文脚本\n// ==/UserScript==\nvoid 0;")
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil || len(items) != 2 {
		t.Fatal("configured catalog unavailable")
	}
	item := items[0]
	if item.StoragePath != "scripts/sub/中文.user.js" || !s.isLibraryScriptPath(item.StoragePath) {
		t.Fatal("configured source path ignored")
	}
	if s.isLibraryScriptPath("js_backup/reader.js") || s.isLibraryScriptPath("scripts/sub/nested/reader.js") || s.isLibraryScriptPath("scripts/sub/../other.js") {
		t.Fatal("source deletion expanded beyond configured directory")
	}
	if _, err = s.moveToTrash("js_backup/reader.js"); err == nil {
		t.Fatal("unconfigured JavaScript can be deleted")
	}
	record, err := s.moveToTrash(item.StoragePath)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.restoreFromTrash(record.ID); err != nil {
		t.Fatal(err)
	}
}

func libraryCatalogRequest() *http.Request {
	r := httptest.NewRequest("GET", "/__scripts/", nil)
	r.Host = "192.168.31.214:8090"
	return r
}

func libraryRequest(s *Server, method, route string, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, route, strings.NewReader(body))
	r.RemoteAddr = "192.168.31.20:2345"
	r.Host = "192.168.31.214:8090"
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestScriptLibraryMetadataAndSafeSource(t *testing.T) {
	s := libraryServer(t)
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil || len(items) != 2 {
		t.Fatalf("catalog: %v, count %d", err, len(items))
	}
	item := items[0]
	if item.Name != "阅读测试" || item.Version != "2.0" || len(item.Grants) != 1 || !strings.HasSuffix(item.SourceURL, ".user.js") {
		t.Fatal("metadata missing")
	}
	page := libraryRequest(s, "GET", "/__scripts/", "", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "阅读测试") || !strings.Contains(page.Body.String(), item.SourceURL) {
		t.Fatal("script library missing")
	}
	source := libraryRequest(s, "GET", item.SourceURL, "", nil)
	if source.Code != 200 || source.Body.String() != string(item.Code) || source.Header().Get("Content-Type") != "text/plain; charset=utf-8" || source.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("script source must be exact, non-executable text")
	}
	head := libraryRequest(s, "HEAD", item.SourceURL, "", nil)
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatal("HEAD source returned a body")
	}
	manifest := libraryRequest(s, "GET", "/__scripts/manifest.json", "", nil)
	if strings.Contains(manifest.Body.String(), "window.reader") {
		t.Fatal("manifest embedded executable source")
	}
	for _, route := range []string{"/__scripts/source/not-found.user.js", "/__scripts/source/%2e%2e/private.user.js", "/__scripts/test?script=unknown"} {
		response := libraryRequest(s, "GET", route, "", nil)
		if response.Code == http.StatusMovedPermanently {
			// ServeMux normalizes dot segments before invoking the route handler.
			response = libraryRequest(s, "GET", response.Header().Get("Location"), "", nil)
		}
		if response.Code != 404 {
			t.Fatalf("invalid script route %s returned %d", route, response.Code)
		}
	}
	for _, route := range []string{"/__scripts/assets/app-v1.js", "/__scripts/assets/style-v1.css", "/__scripts/test?script=" + item.ID} {
		if libraryRequest(s, "GET", route, "", nil).Code != 200 {
			t.Fatal("script assets/test page missing")
		}
	}
}

func TestScriptLibraryRejectsSymlinkAndEscapesMetadata(t *testing.T) {
	s := libraryServer(t)
	writeContentFile(t, s.contentDir, "js_backup/unsafe.js", "// ==UserScript==\n// @name <img src=x onerror=alert(1)>\n// ==/UserScript==\nvoid 0;")
	outside := filepath.Join(t.TempDir(), "private.js")
	if err := os.WriteFile(outside, []byte("PRIVATE"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.contentDir, "js_backup/link.js")); err != nil {
		t.Fatal(err)
	}
	items, err := s.libraryScripts(libraryCatalogRequest())
	if err != nil || len(items) != 3 {
		t.Fatal("symlink was listed")
	}
	page := libraryRequest(s, "GET", "/__scripts/", "", nil).Body.String()
	if strings.Contains(page, "<img src=x onerror") || !strings.Contains(page, "&lt;img") {
		t.Fatal("metadata injected HTML")
	}
	if strings.Contains(page, "PRIVATE") {
		t.Fatal("symlink leaked content")
	}
}

func TestScriptReportsPersistRequireCSRFAndCurrentVersion(t *testing.T) {
	s := libraryServer(t)
	items, _ := s.libraryScripts(libraryCatalogRequest())
	item := items[0]
	page := libraryRequest(s, "GET", "/__scripts/test?script="+item.ID, "", nil)
	var csrf *http.Cookie
	for _, cookie := range page.Result().Cookies() {
		if cookie.Name == csrfCookie {
			csrf = cookie
		}
	}
	if csrf == nil {
		t.Fatal("missing report CSRF")
	}
	report := scriptTestReport{ScriptID: item.ID, ScriptSHA256: item.SHA256, Device: "电纸书", Role: "reader_via", Status: "passed", Note: "实际翻页正常", Capabilities: map[string]string{"promise": "supported"}}
	input := scriptReportRequest{Report: report}
	data, _ := json.Marshal(input)
	if libraryRequest(s, "POST", "/__scripts/reports", string(data), []*http.Cookie{csrf}).Code != 403 {
		t.Fatal("missing CSRF was accepted")
	}
	input.CSRF = csrf.Value
	input.Report.ScriptSHA256 = strings.Repeat("0", 64)
	data, _ = json.Marshal(input)
	if libraryRequest(s, "POST", "/__scripts/reports", string(data), []*http.Cookie{csrf}).Code != 409 {
		t.Fatal("old script version was accepted")
	}
	input.Report = report
	data, _ = json.Marshal(input)
	r := httptest.NewRequest("POST", "/__scripts/reports", strings.NewReader(string(data)))
	r.RemoteAddr = "192.168.31.20:2345"
	r.Host = "192.168.31.214:8090"
	r.Header.Set("Origin", "https://attacker.example")
	r.AddCookie(csrf)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin report accepted")
	}
	if libraryRequest(s, "POST", "/__scripts/reports", string(data), []*http.Cookie{csrf}).Code != 201 {
		t.Fatal("report save failed")
	}
	restarted := NewServer(s.contentDir, "8080", true)
	result := libraryRequest(restarted, "GET", "/__scripts/reports", "", nil)
	if result.Code != 200 || !strings.Contains(result.Body.String(), "实际翻页正常") || !strings.Contains(result.Body.String(), "2.0") {
		t.Fatal("report did not persist")
	}
	stat, err := os.Stat(filepath.Join(s.contentDir, ".script-tests.json"))
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("report storage permissions incorrect")
	}
	outsideReq := httptest.NewRequest("POST", "/__scripts/reports", strings.NewReader(string(data)))
	outsideReq.RemoteAddr = "203.0.113.1:2345"
	outsideReq.Host = "192.168.31.214:8090"
	outsideReq.AddCookie(csrf)
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, outsideReq)
	if w.Code != 401 {
		t.Fatal("untrusted report write accepted")
	}
	if err := os.WriteFile(filepath.Join(s.contentDir, ".script-tests.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if libraryRequest(s, "POST", "/__scripts/reports", string(data), []*http.Cookie{csrf}).Code != 503 {
		t.Fatal("corrupt history was overwritten")
	}
}
