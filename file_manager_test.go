package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func managedServer(t *testing.T) *Server {
	s := testServer(t, "# Home\n", true)
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	s.managementUsers = map[string]string{"test-admin": string(hash)}
	return s
}
func managementCookies(t *testing.T, s *Server) ([]*http.Cookie, string) {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetBasicAuth("test-admin", "test-password")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("login page status %d", w.Code)
	}
	cookies := w.Result().Cookies()
	token := ""
	for _, c := range cookies {
		if c.Name == csrfCookie {
			token = c.Value
		}
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
			t.Fatal("cookies must be HttpOnly and SameSite Strict")
		}
	}
	if token == "" {
		t.Fatal("missing CSRF cookie")
	}
	return cookies, token
}
func managedPost(s *Server, route string, values url.Values, cookies []*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", route, strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func pngFixture(t *testing.T) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func uploadRequest(t *testing.T, s *Server, directory, conflict string, names []string, bodies [][]byte, cookies []*http.Cookie, token string) *httptest.ResponseRecorder {
	var b bytes.Buffer
	writer := multipart.NewWriter(&b)
	for key, value := range map[string]string{"csrf": token, "directory": directory, "return": folderRoute(directory), "conflict": conflict} {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range names {
		p, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Write(bodies[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/manage/upload", &b)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestCurrentFolderListingAndStandaloneFileLinks(t *testing.T) {
	s := managedServer(t)
	writeContentFile(t, s.contentDir, "数学/notes.txt", "<script>bad()</script>\n中文笔记")
	writeContentFile(t, s.contentDir, "数学/sub/deep.md", "# Hidden child")
	imageBytes := pngFixture(t)
	if err := os.WriteFile(filepath.Join(s.contentDir, "数学", "图片.png"), imageBytes, 0600); err != nil {
		t.Fatal(err)
	}
	root := get(t, s.Handler(), "/").Body.String()
	if strings.Contains(root, `href="/数学/notes.txt"`) || strings.Contains(root, "Hidden child") {
		t.Fatal("root listed descendants")
	}
	folder := get(t, s.Handler(), "/数学/")
	if folder.Code != 200 || strings.Contains(folder.Body.String(), "Hidden child") {
		t.Fatal("folder page must show immediate children only")
	}
	body := folder.Body.String()
	firstFolder := strings.Index(body, `href="/%E6%95%B0%E5%AD%A6/sub/"`)
	lastFile := strings.Index(body, `href="/%E6%95%B0%E5%AD%A6/notes.txt"`)
	if firstFolder < lastFile {
		t.Fatal("folders must follow files")
	}
	text := get(t, s.Handler(), "/数学/notes.txt")
	if text.Code != 200 || !strings.Contains(text.Body.String(), "&lt;script&gt;") || strings.Contains(text.Body.String(), "<script>bad()") {
		t.Fatal("text preview must escape HTML")
	}
	preview := get(t, s.Handler(), "/数学/图片.png")
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "standalone-image") || !strings.Contains(preview.Body.String(), "/raw/%E6%95%B0%E5%AD%A6/%E5%9B%BE%E7%89%87.png") {
		t.Fatal("image must have its own rendered share page")
	}
	raw := get(t, s.Handler(), "/raw/数学/图片.png")
	if raw.Code != 200 || raw.Header().Get("Content-Type") != "image/png" || !bytes.Equal(raw.Body.Bytes(), imageBytes) {
		t.Fatal("original image must remain directly usable")
	}
	if raw.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("raw images need a fixed content type")
	}
	if get(t, s.Handler(), "/missing-picture.png").Code != 404 {
		t.Fatal("missing file must not silently show Home")
	}
}

func TestMarkdownImageReferencesResolveFromTheirOwnFolder(t *testing.T) {
	s := managedServer(t)
	writeContentFile(t, s.contentDir, "数学/notes.md", "# Notes\n\n![图](图片/a.png)\n\n![共用](../shared.png)\n\n![外部](https://example.org/img.png)")
	body := get(t, s.Handler(), "/数学/notes").Body.String()
	for _, want := range []string{`src="/raw/%E6%95%B0%E5%AD%A6/%E5%9B%BE%E7%89%87/a.png"`, `src="/raw/shared.png"`, `src="https://example.org/img.png"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing resolved image %s", want)
		}
	}
	if strings.Contains(body, `src="/raw/https:`) {
		t.Fatal("external image must remain external")
	}
}

func TestManagementRequiresLoginAndCSRF(t *testing.T) {
	s := managedServer(t)
	values := url.Values{"path": {"index.md"}, "return": {"/"}}
	if got := managedPost(s, "/manage/delete", values, nil).Code; got != 401 {
		t.Fatalf("unauthorized delete status %d", got)
	}
	cookies, token := managementCookies(t, s)
	if got := managedPost(s, "/manage/delete", values, cookies).Code; got != 403 {
		t.Fatalf("delete without CSRF status %d", got)
	}
	values.Set("csrf", token)
	r := httptest.NewRequest("POST", "/manage/delete", strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://attacker.example")
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin delete must fail")
	}
	values.Set("path", "../outside.md")
	if managedPost(s, "/manage/delete", values, cookies).Code != 400 {
		t.Fatal("traversal delete must fail")
	}
	values.Set("path", "style.css")
	if managedPost(s, "/manage/delete", values, cookies).Code != 400 {
		t.Fatal("site stylesheet must not be deletable")
	}
	if _, err := os.Stat(filepath.Join(s.contentDir, "index.md")); err != nil {
		t.Fatal("blocked requests changed content")
	}
	if safeReturn("https://attacker.example") != "/" || safeReturn("//attacker.example") != "/" {
		t.Fatal("redirect must remain same-origin")
	}
}

func TestUploadFilesDuplicateNamesAndReplaceRecovery(t *testing.T) {
	s := managedServer(t)
	cookies, token := managementCookies(t, s)
	if response := managedPost(s, "/manage/folder", url.Values{"csrf": {token}, "directory": {""}, "name": {"图片"}, "return": {"/"}}, cookies); response.Code != 303 {
		t.Fatalf("new folder status %d", response.Code)
	}
	response := uploadRequest(t, s, "图片", "keep", []string{"照片.png", "记录.txt"}, [][]byte{pngFixture(t), []byte("中文文本")}, cookies, token)
	if response.Code != 303 {
		t.Fatalf("upload status %d: %s", response.Code, response.Body.String())
	}
	if get(t, s.Handler(), "/图片/照片.png").Code != 200 || get(t, s.Handler(), "/图片/记录.txt").Code != 200 {
		t.Fatal("uploaded files need standalone routes")
	}
	if response := uploadRequest(t, s, "图片", "keep", []string{"记录.txt"}, [][]byte{[]byte("第二份")}, cookies, token); response.Code != 303 {
		t.Fatal("duplicate upload failed")
	}
	if data, err := os.ReadFile(filepath.Join(s.contentDir, "图片", "记录 (2).txt")); err != nil || string(data) != "第二份" {
		t.Fatal("duplicate must preserve both files")
	}
	if response := uploadRequest(t, s, "图片", "replace", []string{"记录.txt"}, [][]byte{[]byte("替换内容")}, cookies, token); response.Code != 303 {
		t.Fatal("replace upload failed")
	}
	trashEntries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if len(trashEntries) != 1 {
		t.Fatal("replacement must preserve original in trash")
	}
	record, err := s.readTrashRecord(trashEntries[0].Name())
	if err != nil || record.Path != "图片/记录.txt" {
		t.Fatal("trash must retain original path")
	}
	if err := s.restoreFromTrash(record.ID); err == nil {
		t.Fatal("restore must not overwrite replacement")
	}
	if _, err := s.moveToTrash("图片/记录.txt"); err != nil {
		t.Fatal(err)
	}
	if err := s.restoreFromTrash(record.ID); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(s.contentDir, "图片", "记录.txt")); string(data) != "中文文本" {
		t.Fatal("restore did not preserve original bytes")
	}
}

func TestUploadRejectsInvalidImageAndCleansStagedFiles(t *testing.T) {
	s := managedServer(t)
	cookies, token := managementCookies(t, s)
	response := uploadRequest(t, s, "", "keep", []string{"good.txt", "fake.png"}, [][]byte{[]byte("valid text"), []byte("<svg onload=evil()>")}, cookies, token)
	if response.Code != 400 {
		t.Fatal("invalid image accepted")
	}
	if _, err := os.Stat(filepath.Join(s.contentDir, "good.txt")); !os.IsNotExist(err) {
		t.Fatal("failed batch must not commit staged files")
	}
	temps, _ := filepath.Glob(filepath.Join(s.contentDir, ".upload-*"))
	if len(temps) > 0 {
		t.Fatal("failed upload left staging files")
	}
	if uploadRequest(t, s, "", "keep", []string{"bad.html"}, [][]byte{[]byte("<script>bad()</script>")}, cookies, token).Code != 400 {
		t.Fatal("active HTML upload accepted")
	}
	if uploadRequest(t, s, "", "keep", []string{"wrong.txt"}, [][]byte{[]byte{0xff, 0, 1}}, cookies, token).Code != 400 {
		t.Fatal("binary text upload accepted")
	}
}

func TestTrashAndRestoreNonEmptyFolder(t *testing.T) {
	s := managedServer(t)
	cookies, token := managementCookies(t, s)
	writeContentFile(t, s.contentDir, "notes/child.md", "# Retained child")
	response := managedPost(s, "/manage/delete", url.Values{"csrf": {token}, "path": {"notes"}, "return": {"/"}}, cookies)
	if response.Code != 303 || get(t, s.Handler(), "/notes/child").Code != 404 {
		t.Fatal("folder was not moved out of current listing")
	}
	if get(t, s.Handler(), "/.trash/").Code != 400 {
		t.Fatal("trash must not be publicly readable")
	}
	entries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if len(entries) != 1 {
		t.Fatal("missing trash record")
	}
	response = managedPost(s, "/manage/restore", url.Values{"csrf": {token}, "id": {entries[0].Name()}, "return": {"/"}}, cookies)
	if response.Code != 303 || get(t, s.Handler(), "/notes/child").Code != 200 {
		t.Fatal("folder restoration lost child")
	}
}

func TestSymlinksAreNeitherListedNorReadable(t *testing.T) {
	s := managedServer(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.contentDir, "linked")); err != nil {
		t.Skip("symlink unavailable")
	}
	if strings.Contains(get(t, s.Handler(), "/").Body.String(), "linked") {
		t.Fatal("symlink listed")
	}
	if get(t, s.Handler(), "/linked/secret").Code != 400 || get(t, s.Handler(), "/raw/linked/secret.md").Code != 404 {
		t.Fatal("symlink read escaped root")
	}
}

func TestManagementPagesUseLocalScriptAndNoInlineExecution(t *testing.T) {
	s := managedServer(t)
	response := get(t, s.Handler(), "/")
	if !strings.Contains(response.Header().Get("Content-Security-Policy"), "script-src 'self'") || !strings.Contains(response.Header().Get("Content-Security-Policy"), "base-uri 'none'") {
		t.Fatal("management-enabled pages must block inline execution")
	}
	if strings.Contains(response.Body.String(), "test-password") || strings.Contains(response.Body.String(), "$2a$") {
		t.Fatal("management credentials leaked into HTML")
	}
	asset := get(t, s.Handler(), managerScriptPath)
	if asset.Code != 200 || !strings.Contains(asset.Body.String(), "data-copy-link") {
		t.Fatal("missing management script")
	}
	var reader io.Reader = strings.NewReader(strings.Repeat("x", maxTextFile+1))
	data, _ := io.ReadAll(reader)
	cookies, token := managementCookies(t, s)
	if uploadRequest(t, s, "", "keep", []string{"big.txt"}, [][]byte{data}, cookies, token).Code != 400 {
		t.Fatal("oversized text accepted")
	}
}
