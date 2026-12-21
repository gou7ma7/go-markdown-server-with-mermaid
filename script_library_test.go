package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
