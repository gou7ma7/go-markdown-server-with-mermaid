package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const managerStylePath = "/assets/file-manager-v3.css"
const managerScriptPath = "/assets/file-manager-v3.js"
const managerCookie = "md_management_session"
const csrfCookie = "md_management_csrf"
const maxUploadFile = 20 << 20
const maxTextFile = 2 << 20
const maxUIImageFile = 512 << 10
const maxUploadRequest = 3 << 20

//go:embed web/file-manager.css
var managerStyle []byte

//go:embed web/file-manager.js
var managerScript []byte

//go:embed web/file-manager-page.html
var managerPage string

type managementSession struct {
	User    string
	Expires time.Time
}
type breadcrumb struct{ Label, Href string }
type managerPageData struct {
	ReaderStyle, ManagerStyle, ManagerScript                               string
	Title                                                                  string
	Content                                                                template.HTML
	HasContent, HasMermaid, HasMath, CanManage                             bool
	Navigation                                                             []navigationItem
	Breadcrumbs                                                            []breadcrumb
	CSRF, Directory, Return, Notice                                        string
	MermaidStyle, MermaidProbe, MermaidLoader, MermaidInit                 string
	KatexStyle, KatexReaderStyle, KatexLibrary, KatexAutoRender, KatexInit string
}
type trashRecord struct {
	ID           string            `json:"id"`
	Path         string            `json:"path"`
	DeletedAt    time.Time         `json:"deletedAt"`
	Directory    bool              `json:"directory"`
	SyncVersions map[string]string `json:"syncVersions,omitempty"`
	Reason       string            `json:"reason,omitempty"`
}

func (s *Server) loadManagementUsers(filename string) error {
	if filename == "" {
		return nil
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	var users map[string]string
	if err := json.Unmarshal(data, &users); err != nil {
		return err
	}
	if len(users) == 0 {
		return errors.New("no management users")
	}
	for user, hash := range users {
		if user == "" {
			return errors.New("empty management user")
		}
		if _, err := bcrypt.Cost([]byte(hash)); err != nil {
			return err
		}
	}
	s.managementUsers = users
	return nil
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
func randomID() (string, error) {
	b := make([]byte, 24)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func (s *Server) managementAuthenticated(w http.ResponseWriter, r *http.Request) bool {
	if s.managementNetworks.allows(r) {
		return true
	}
	if len(s.managementUsers) == 0 {
		return false
	}
	s.managementMu.Lock()
	if cookie, err := r.Cookie(managerCookie); err == nil {
		if session, ok := s.managementSessions[cookie.Value]; ok && time.Now().Before(session.Expires) {
			s.managementMu.Unlock()
			return true
		}
	}
	s.managementMu.Unlock()
	user, password, ok := r.BasicAuth()
	if !ok {
		return false
	}
	hash, ok := s.managementUsers[user]
	if !ok || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return false
	}
	id, err := randomID()
	if err != nil {
		return false
	}
	expires := time.Now().Add(12 * time.Hour)
	s.managementMu.Lock()
	if s.managementSessions == nil {
		s.managementSessions = make(map[string]managementSession)
	}
	for key, session := range s.managementSessions {
		if time.Now().After(session.Expires) {
			delete(s.managementSessions, key)
		}
	}
	s.managementSessions[id] = managementSession{user, expires}
	s.managementMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: managerCookie, Value: id, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600})
	return true
}

func csrfForPage(w http.ResponseWriter, r *http.Request) string {
	if cookie, err := r.Cookie(csrfCookie); err == nil && len(cookie.Value) == 48 {
		if _, err := hex.DecodeString(cookie.Value); err == nil {
			return cookie.Value
		}
	}
	id, err := randomID()
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: id, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode})
	return id
}

func validCSRF(r *http.Request, token string) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	cookie, err := r.Cookie(csrfCookie)
	return err == nil && len(token) == 48 && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(token)) == 1
}

func cleanContentPath(value string, rootOK bool) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsAny(value, "\\\x00") {
		return "", errors.New("invalid path")
	}
	value = strings.TrimSuffix(value, "/")
	if value == "" && rootOK {
		return "", nil
	}
	if value == "" || strings.HasPrefix(value, "/") {
		return "", errors.New("invalid path")
	}
	for _, component := range strings.Split(value, "/") {
		if component == "" || strings.HasPrefix(component, ".") {
			return "", errors.New("invalid path")
		}
	}
	first := strings.Split(value, "/")[0]
	if first == "api" || first == "assets" || first == "manage" || first == "raw" || first == "__diag" || first == "__scripts" {
		return "", errors.New("reserved path")
	}
	return value, nil
}

// Verify every existing component with Lstat: never traverse symlinks.
func (s *Server) resolveContentPath(relative string, rootOK bool) (string, error) {
	relative, err := cleanContentPath(relative, rootOK)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(s.contentDir)
	if err != nil {
		return "", err
	}
	current := root
	if relative != "" {
		for _, component := range strings.Split(relative, "/") {
			current = filepath.Join(current, component)
			info, err := os.Lstat(current)
			if err != nil && !os.IsNotExist(err) {
				return "", err
			}
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				return "", errors.New("symlink paths are unavailable")
			}
		}
	}
	if !s.isPathSafe(current) {
		return "", errors.New("invalid path")
	}
	return current, nil
}

func imageType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	}
	return ""
}
func isTextFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".csv", ".log", ".json", ".yaml", ".yml":
		return true
	}
	return false
}
func supportedFile(name string) bool      { return isTextFile(name) || imageType(name) != "" }
func escapedRoute(relative string) string { return (&url.URL{Path: "/" + relative}).EscapedPath() }
func folderRoute(relative string) string {
	if relative == "" {
		return "/"
	}
	return escapedRoute(relative) + "/"
}
func fileRoute(relative string) string {
	if strings.EqualFold(filepath.Ext(relative), ".md") {
		return markdownRoute(relative)
	}
	return escapedRoute(relative)
}

func (s *Server) directoryItems(directory, activeFile string) ([]navigationItem, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	items := make([]navigationItem, 0, len(entries))
	now := time.Now()
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || (entry.IsDir() && s.folderFilter.hidesDirectory(entry.Name())) || entry.Type()&os.ModeSymlink != 0 || (!entry.IsDir() && !supportedFile(entry.Name())) {
			continue
		}
		file := filepath.Join(directory, entry.Name())
		relative, err := filepath.Rel(s.contentDir, file)
		if err != nil {
			return nil, err
		}
		relative = filepath.ToSlash(relative)
		if _, err := cleanContentPath(relative, false); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		item := navigationItem{Href: fileRoute(relative), Label: entry.Name(), Updated: relativeTime(info.ModTime(), now), UpdatedAt: info.ModTime(), Active: file == activeFile, IsDirectory: entry.IsDir(), Path: relative}
		if entry.IsDir() {
			item.Href = folderRoute(relative)
		} else if strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			content, _ := os.ReadFile(file)
			item.Label = navigationLabel(relative, extractHeading(string(content)))
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDirectory != items[j].IsDirectory {
			return !items[i].IsDirectory
		}
		if !items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return items[i].Href < items[j].Href
	})
	return items, nil
}

func (s *Server) handleFilePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	relative := strings.TrimPrefix(r.URL.Path, "/")
	if relative == "style.css" {
		content, err := s.readerStyle()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s.embeddedAssetHandler("text/css; charset=utf-8", content)(w, r)
		return
	}
	file, err := s.resolveContentPath(relative, true)
	if err != nil {
		http.Error(w, "Invalid path", 400)
		return
	}
	info, err := os.Stat(file)
	if os.IsNotExist(err) && relative != "" && !strings.HasSuffix(relative, "/") {
		relative += ".md"
		file, err = s.resolveContentPath(relative, false)
		if err == nil {
			info, err = os.Stat(file)
		}
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	directory := filepath.Dir(file)
	active := file
	title := "Home"
	content := ""
	hasContent := false
	if info.IsDir() {
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
			return
		}
		directory = file
		active = ""
		if relative != "" {
			title = filepath.Base(file)
		}
		index := filepath.Join(directory, "index.md")
		if indexInfo, indexErr := os.Lstat(index); indexErr == nil && indexInfo.Mode().IsRegular() {
			file = index
			active = index
			info = indexInfo
			hasContent = true
		}
	} else {
		hasContent = true
	}
	if hasContent {
		rel, _ := filepath.Rel(s.contentDir, file)
		rel = filepath.ToSlash(rel)
		if !supportedFile(file) {
			http.NotFound(w, r)
			return
		}
		if imageType(file) != "" {
			title = filepath.Base(file)
			content = `<h1>` + stdhtml.EscapeString(title) + `</h1><div class="file-sharing"><button type="button" class="manager-button" data-copy-link>复制链接</button><a href="` + stdhtml.EscapeString("/raw/"+strings.TrimPrefix(escapedRoute(rel), "/")) + `">打开原图</a><input class="share-link" aria-label="分享链接" readonly hidden></div><img class="standalone-image" src="` + stdhtml.EscapeString("/raw/"+strings.TrimPrefix(escapedRoute(rel), "/")) + `" alt="` + stdhtml.EscapeString(title) + `">`
		} else {
			data, readErr := os.ReadFile(file)
			if readErr != nil {
				http.Error(w, "Error reading file", 500)
				return
			}
			if strings.EqualFold(filepath.Ext(file), ".md") {
				title = documentTitle(file, s.contentDir, string(data))
				content = rewriteImageSources(s.markdownToHTML(data), path.Dir(rel))
			} else {
				title = filepath.Base(file)
				content = "<h1>" + stdhtml.EscapeString(title) + "</h1><pre class=\"plain-text\">" + stdhtml.EscapeString(strings.TrimPrefix(string(data), "\ufeff")) + "</pre>"
			}
		}
	}
	navigation, err := s.directoryItems(directory, active)
	if err != nil {
		http.Error(w, "Error reading folder", 500)
		return
	}
	dir, _ := filepath.Rel(s.contentDir, directory)
	dir = filepath.ToSlash(dir)
	if dir == "." {
		dir = ""
	}
	data := managerPageData{Title: title, Content: template.HTML(content), HasContent: hasContent, HasMermaid: strings.Contains(content, `class="language-mermaid"`), HasMath: containsMathMarkup(content), Navigation: navigation, CSRF: csrfForPage(w, r), CanManage: s.managementAuthenticated(w, r), Directory: dir, Return: folderRoute(dir)}
	data.Breadcrumbs = append(data.Breadcrumbs, breadcrumb{"Home", "/"})
	if dir != "" {
		components := strings.Split(dir, "/")
		for i, label := range components {
			data.Breadcrumbs = append(data.Breadcrumbs, breadcrumb{label, folderRoute(strings.Join(components[:i+1], "/"))})
		}
	}
	s.renderFilePage(w, r, data)
}

var imageSourcePattern = regexp.MustCompile(`(?i)(<img\b[^>]*\ssrc\s*=\s*)(["'])([^"'<>]*)(["'])`)

func rewriteImageSources(content, directory string) string {
	return imageSourcePattern.ReplaceAllStringFunc(content, func(match string) string {
		parts := imageSourcePattern.FindStringSubmatch(match)
		if parts[2] != parts[4] {
			return match
		}
		u, err := url.Parse(stdhtml.UnescapeString(parts[3]))
		if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.HasPrefix(u.Path, "/raw/") || imageType(u.Path) == "" {
			return match
		}
		resolved := u.Path
		if !strings.HasPrefix(resolved, "/") {
			resolved = path.Join("/", directory, resolved)
		}
		resolved = path.Clean(resolved)
		u.Path = "/raw" + resolved
		u.RawPath = ""
		return parts[1] + parts[2] + stdhtml.EscapeString(u.String()) + parts[4]
	})
}

func (s *Server) renderFilePage(w http.ResponseWriter, r *http.Request, data managerPageData) {
	data.ReaderStyle = s.readerStyleURL()
	data.ManagerStyle = assetURL(managerStylePath, managerStyle)
	data.ManagerScript = assetURL(managerScriptPath, managerScript)
	data.MermaidStyle = assetURL(mermaidStylePath, mermaidStyle)
	data.MermaidProbe = assetURL(mermaidModernSyntaxProbePath, mermaidModernSyntaxProbe)
	data.MermaidLoader = assetURL(mermaidLoaderPath, mermaidLoader)
	data.MermaidInit = assetURL(mermaidInitPath, mermaidInit)
	data.KatexStyle = katexStylePath
	data.KatexReaderStyle = assetURL(katexReaderStylePath, katexReaderStyle)
	data.KatexLibrary = katexLibraryPath
	data.KatexAutoRender = katexAutoRenderPath
	data.KatexInit = assetURL(katexInitPath, katexInit)
	t, err := template.New("files").Parse(managerPage)
	if err != nil {
		http.Error(w, "Template error", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// Reading untrusted Markdown must not execute scripts with management rights.
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https: http:; font-src 'self'; connect-src 'self'; frame-src https: http:; frame-ancestors *; base-uri 'none'; form-action 'self'; object-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = t.Execute(w, data)
}

func (s *Server) handleRawFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", 405)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/raw/")
	file, err := s.resolveContentPath(rel, false)
	if err != nil || !supportedFile(file) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	contentType := "text/plain; charset=utf-8"
	if kind := imageType(file); kind != "" {
		prefix := make([]byte, 512)
		n, _ := f.Read(prefix)
		if http.DetectContentType(prefix[:n]) != kind {
			http.Error(w, "Invalid image", 415)
			return
		}
		contentType = kind
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(file)}))
	http.ServeContent(w, r, filepath.Base(file), info.ModTime(), f)
}

func (s *Server) handleManagement(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if len(s.managementUsers) == 0 && !s.managementNetworks.allows(r) {
		http.Error(w, "Management login is not configured", 503)
		return
	}
	if !s.managementAuthenticated(w, r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="Markdown management", charset="UTF-8"`)
		http.Error(w, "请使用阅读站点的管理账号登录", 401)
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/manage/")
	if r.Method == http.MethodGet {
		if action == "sync" {
			s.renderSyncSettings(w, r)
			return
		}
		if action == "login" {
			http.Redirect(w, r, safeReturn(r.URL.Query().Get("return")), 303)
			return
		}
		if action == "trash" {
			s.renderTrash(w, r)
			return
		}
		if action == "upload" || action == "folder" {
			s.renderManagementForm(w, r, action)
			return
		}
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}
	if action == "upload" {
		s.handleUpload(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if !validCSRF(r, r.PostForm.Get("csrf")) {
		http.Error(w, "请刷新页面后重试", 403)
		return
	}
	if action == "sync-run" || action == "sync-preview" {
		peer, err := configuredPeer()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		go func() { _ = s.runFileSync(peer, action == "sync-preview") }()
		http.Redirect(w, r, "/manage/sync", 303)
		return
	}
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	if err := s.refreshSyncLocked(); err != nil {
		http.Error(w, "文件记录不可用，请先检查挂载", 503)
		return
	}
	var err error
	switch action {
	case "refresh":
	case "sync-settings":
		err = s.saveSyncSettingsLocked(r)
	case "delete":
		_, err = s.moveToTrash(r.PostForm.Get("path"))
	case "folder":
		err = s.createFolder(r.PostForm.Get("directory"), r.PostForm.Get("name"))
	case "restore":
		err = s.restoreFromTrash(r.PostForm.Get("id"))
	default:
		http.NotFound(w, r)
		return
	}
	if err == nil {
		err = s.refreshSyncLocked()
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	http.Redirect(w, r, safeReturn(r.PostForm.Get("return")), 303)
}

func safeReturn(value string) string {
	u, err := url.Parse(value)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "\\\r\n") {
		return "/"
	}
	return value
}

func (s *Server) createFolder(directory, name string) error {
	if name == "" || strings.ContainsAny(name, "/\\") {
		return errors.New("请输入有效的文件夹名称")
	}
	parent, err := s.resolveContentPath(directory, true)
	if err != nil {
		return errors.New("目录无效")
	}
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		return errors.New("目录不存在")
	}
	rel := path.Join(directory, name)
	target, err := s.resolveContentPath(rel, false)
	if err != nil {
		return errors.New("文件夹名称无效")
	}
	if err := os.Mkdir(target, 0755); err != nil {
		return errors.New("同名项目已存在，或目录无法写入")
	}
	return nil
}

func (s *Server) moveToTrash(relative string) (trashRecord, error) {
	var record trashRecord
	file, err := s.resolveContentPath(relative, false)
	if err != nil {
		return record, errors.New("文件路径无效")
	}
	info, err := os.Lstat(file)
	if err != nil {
		return record, errors.New("文件已不存在")
	}
	if !info.IsDir() && !supportedFile(file) && !(info.Mode().IsRegular() && s.isLibraryScriptPath(relative)) {
		return record, errors.New("此文件不允许删除")
	}
	id, err := randomID()
	if err != nil {
		return record, err
	}
	trashRoot := filepath.Join(s.contentDir, ".trash")
	if stat, err := os.Lstat(trashRoot); err == nil && (!stat.IsDir() || stat.Mode()&os.ModeSymlink != 0) {
		return record, errors.New("回收站不可用")
	}
	itemDir := filepath.Join(trashRoot, id)
	if err := os.MkdirAll(itemDir, 0700); err != nil {
		return record, errors.New("无法写入回收站")
	}
	record = trashRecord{ID: id, Path: relative, DeletedAt: time.Now().UTC(), Directory: info.IsDir(), Reason: "delete"}
	if s.fileSync != nil {
		record.SyncVersions = make(map[string]string)
		for id, item := range s.fileSync.Items {
			if !item.Deleted && (item.Path == relative || strings.HasPrefix(item.Path, relative+"/")) {
				record.SyncVersions[id] = "pending"
			}
		}
	}
	metadata, _ := json.Marshal(record)
	if err := os.WriteFile(filepath.Join(itemDir, "record.json"), metadata, 0600); err != nil {
		_ = os.Remove(itemDir)
		return record, err
	}
	if err := os.Rename(file, filepath.Join(itemDir, "content")); err != nil {
		_ = os.Remove(filepath.Join(itemDir, "record.json"))
		_ = os.Remove(itemDir)
		return record, errors.New("无法移入回收站")
	}
	return record, nil
}

func (s *Server) readTrashRecord(id string) (trashRecord, error) {
	var record trashRecord
	if len(id) != 48 {
		return record, errors.New("无效的回收站项目")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return record, errors.New("无效的回收站项目")
	}
	file := filepath.Join(s.contentDir, ".trash", id, "record.json")
	data, err := os.ReadFile(file)
	if err != nil {
		return record, errors.New("回收站项目不存在")
	}
	if json.Unmarshal(data, &record) != nil || record.ID != id {
		return record, errors.New("回收站记录无效")
	}
	return record, nil
}

func (s *Server) restoreFromTrash(id string) error {
	record, err := s.readTrashRecord(id)
	if err != nil {
		return err
	}
	target, err := s.resolveContentPath(record.Path, false)
	if err != nil {
		return errors.New("原目录不可用")
	}
	if _, err := os.Lstat(target); err == nil {
		return errors.New("原位置已有同名项目，请先重命名或移走后再恢复")
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := os.Stat(filepath.Dir(target)); err != nil {
		return errors.New("请先恢复父文件夹")
	}
	itemDir := filepath.Join(s.contentDir, ".trash", id)
	if err := os.Rename(filepath.Join(itemDir, "content"), target); err != nil {
		return errors.New("无法恢复文件")
	}
	_ = os.Remove(filepath.Join(itemDir, "record.json"))
	_ = os.Remove(itemDir)
	return nil
}

type stagedUpload struct{ name, temp string }

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadRequest)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "请选择要上传的文件", 400)
		return
	}
	var uploads []stagedUpload
	maxFiles := 32
	if os.Getenv("SINGLE_FILE_UPLOAD") == "1" {
		maxFiles = 1
	}
	fields := make(map[string]string)
	targetDir := ""
	defer func() {
		for _, u := range uploads {
			_ = os.Remove(u.temp)
		}
	}()
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			http.Error(w, "上传失败或请求超过 3 MB", 400)
			return
		}
		if part.FileName() == "" {
			data, err := io.ReadAll(io.LimitReader(part, 4097))
			part.Close()
			if err != nil || len(data) > 4096 {
				http.Error(w, "表单字段过长", 400)
				return
			}
			fields[part.FormName()] = string(data)
			continue
		}
		if !validCSRF(r, fields["csrf"]) {
			http.Error(w, "请刷新页面后重试", 403)
			return
		}
		if targetDir == "" {
			targetDir, err = s.resolveContentPath(fields["directory"], true)
			info, statErr := os.Stat(targetDir)
			if err != nil || statErr != nil || !info.IsDir() {
				http.Error(w, "上传目录不存在", 400)
				return
			}
		}
		name := part.FileName()
		if strings.ContainsAny(name, "/\\") || !supportedFile(name) || len(uploads) >= maxFiles {
			http.Error(w, "请选择一个支持类型的文件", 400)
			return
		}
		if _, err := s.resolveContentPath(path.Join(fields["directory"], name), false); err != nil {
			http.Error(w, "文件名无效", 400)
			return
		}
		data, err := io.ReadAll(io.LimitReader(part, maxUploadFile+1))
		part.Close()
		if err != nil || len(data) > maxUploadFile {
			http.Error(w, "单个文件不能超过 20 MB", 400)
			return
		}
		if kind := imageType(name); kind != "" {
			if len(data) > maxUIImageFile {
				http.Error(w, "图片请压缩至 512 KB 以内", 400)
				return
			}
			if http.DetectContentType(data) != kind {
				http.Error(w, "图片内容与文件格式不符", 400)
				return
			}
		} else if len(data) > maxTextFile || !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
			http.Error(w, "文本文件请使用 UTF-8 编码，且不超过 2 MB", 400)
			return
		}
		f, err := os.CreateTemp(targetDir, ".upload-*")
		if err != nil {
			http.Error(w, "无法写入目录", 500)
			return
		}
		uploads = append(uploads, stagedUpload{name, f.Name()})
		_, err = f.Write(data)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			http.Error(w, "无法保存上传文件", 500)
			return
		}
	}
	if !validCSRF(r, fields["csrf"]) || len(uploads) == 0 {
		http.Error(w, "请选择文件并刷新页面后重试", 400)
		return
	}
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	if err := s.refreshSyncLocked(); err != nil {
		http.Error(w, "文件记录不可用", 503)
		return
	}
	for _, upload := range uploads {
		name := upload.name
		target := filepath.Join(targetDir, name)
		var replacedID string
		if existing, err := os.Lstat(target); err == nil {
			if existing.IsDir() {
				http.Error(w, "同名项目是文件夹，请先为上传文件改名", 409)
				return
			}
			if fields["conflict"] == "replace" {
				record, err := s.moveToTrash(path.Join(fields["directory"], name))
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				replacedID = record.ID
				s.markTrashReason(record.ID, "replace")
			} else {
				extension := filepath.Ext(name)
				stem := strings.TrimSuffix(name, extension)
				for n := 2; ; n++ {
					name = fmt.Sprintf("%s (%d)%s", stem, n, extension)
					target = filepath.Join(targetDir, name)
					if _, err := os.Lstat(target); os.IsNotExist(err) {
						break
					} else if err != nil {
						http.Error(w, "无法访问上传目录", 500)
						return
					}
				}
			}
		}
		// Resolve again immediately before moving; directory paths may have changed.
		checked, err := s.resolveContentPath(path.Join(fields["directory"], name), false)
		if err != nil || checked != target {
			if replacedID != "" {
				_ = s.restoreFromTrash(replacedID)
			}
			http.Error(w, "目录已改变，请重新上传", 409)
			return
		}
		if err := os.Chmod(upload.temp, 0644); err != nil {
			if replacedID != "" {
				_ = s.restoreFromTrash(replacedID)
			}
			http.Error(w, "保存文件失败", 500)
			return
		}
		if err := os.Rename(upload.temp, target); err != nil {
			if replacedID != "" {
				_ = s.restoreFromTrash(replacedID)
			}
			http.Error(w, "保存文件失败", 500)
			return
		}
	}
	if err := s.refreshSyncLocked(); err != nil {
		http.Error(w, "文件已保存，请先刷新记录", 503)
		return
	}
	http.Redirect(w, r, safeReturn(fields["return"]), 303)
}

func (s *Server) renderManagementForm(w http.ResponseWriter, r *http.Request, action string) {
	directory := r.URL.Query().Get("directory")
	if _, err := s.resolveContentPath(directory, true); err != nil {
		http.Error(w, "Invalid folder", 400)
		return
	}
	data := managerPageData{Title: "上传文件", Directory: directory, Return: folderRoute(directory), CSRF: csrfForPage(w, r), CanManage: true}
	if action == "folder" {
		data.Title = "新建文件夹"
		data.Content = template.HTML(`<h1>新建文件夹</h1><form method="post" action="/manage/folder"><input type="hidden" name="csrf" value="` + stdhtml.EscapeString(data.CSRF) + `"><input type="hidden" name="directory" value="` + stdhtml.EscapeString(directory) + `"><input type="hidden" name="return" value="` + stdhtml.EscapeString(data.Return) + `"><label>文件夹名称<input name="name" required maxlength="150"></label><button class="manager-button" type="submit">创建</button></form>`)
		data.HasContent = true
	}
	if action == "upload" {
		data.Notice = "上传到当前文件夹"
	}
	s.renderFilePage(w, r, data)
}

func (s *Server) renderTrash(w http.ResponseWriter, r *http.Request) {
	csrf := csrfForPage(w, r)
	var records []trashRecord
	entries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	for _, entry := range entries {
		if entry.IsDir() {
			if record, err := s.readTrashRecord(entry.Name()); err == nil {
				records = append(records, record)
			}
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].DeletedAt.After(records[j].DeletedAt) })
	var content strings.Builder
	content.WriteString("<h1>回收站</h1>")
	if len(records) == 0 {
		content.WriteString("<p>回收站为空</p>")
	}
	for _, record := range records {
		content.WriteString(`<div class="trash-entry"><span>` + stdhtml.EscapeString(record.Path) + `</span><form method="post" action="/manage/restore"><input type="hidden" name="csrf" value="` + stdhtml.EscapeString(csrf) + `"><input type="hidden" name="id" value="` + record.ID + `"><input type="hidden" name="return" value="/manage/trash"><button class="manager-button" type="submit">恢复</button></form></div>`)
	}
	s.renderFilePage(w, r, managerPageData{Title: "回收站", Content: template.HTML(content.String()), HasContent: true, CanManage: true, CSRF: csrf, Return: "/"})
}
