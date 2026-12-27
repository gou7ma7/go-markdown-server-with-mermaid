package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const scriptLibraryPrefix = "/__scripts/"
const scriptLibraryMaxBytes = 2 << 20
const scriptReportLimit = 100

//go:embed web/script-library.html
var scriptLibraryHTML string

//go:embed web/script-library.js
var scriptLibraryJS []byte

//go:embed web/script-library.css
var scriptLibraryCSS []byte

//go:embed web/script-injection-probe.user.js
var scriptInjectionProbe []byte

type libraryScript struct {
	ID, Filename, Name, Description, Version, Author, Category, Updated, SHA256, SourceURL, TestURL string
	StoragePath                                                                                     string
	Removable                                                                                       bool
	Marker                                                                                          *scriptMarker `json:"marker,omitempty"`
	Rules, Grants                                                                                   []string
	Bytes                                                                                           int
	Modified                                                                                        int64
	Code                                                                                            []byte `json:"-"`
}

type scriptTestReport struct {
	ID            string            `json:"id"`
	ScriptID      string            `json:"scriptId"`
	ScriptName    string            `json:"scriptName"`
	ScriptVersion string            `json:"scriptVersion"`
	ScriptSHA256  string            `json:"scriptSHA256"`
	Device        string            `json:"device"`
	Role          string            `json:"role"`
	WebView       string            `json:"webView"`
	UserAgent     string            `json:"userAgent"`
	Status        string            `json:"status"`
	Note          string            `json:"note"`
	Capabilities  map[string]string `json:"capabilities"`
	Observed      bool              `json:"observed"`
	ReceivedAt    string            `json:"receivedAt"`
}

type scriptReportRequest struct {
	CSRF   string           `json:"csrf"`
	Report scriptTestReport `json:"report"`
}

func describeLibraryScript(filename string, code []byte, modified time.Time) libraryScript {
	metadata := map[string][]string{}
	text := string(code)
	if begin := strings.Index(text, "==UserScript=="); begin >= 0 {
		text = text[begin:]
		if end := strings.Index(text, "==/UserScript=="); end >= 0 {
			text = text[:end]
		}
		if len(text) > 32768 {
			text = text[:32768]
		}
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "//"))
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.HasPrefix(fields[0], "@") {
				key := strings.TrimPrefix(fields[0], "@")
				value := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
				if len(value) <= 2048 {
					metadata[key] = append(metadata[key], value)
				}
			}
		}
	}
	first := func(keys ...string) string {
		for _, key := range keys {
			if values := metadata[key]; len(values) > 0 {
				return values[0]
			}
		}
		return ""
	}
	id := sha256.Sum256([]byte(filename))
	hash := sha256.Sum256(code)
	entry := libraryScript{ID: hex.EncodeToString(id[:])[:16], Filename: filename, Name: first("name:zh-CN", "name"), Description: first("description:zh-CN", "description"), Version: first("version"), Author: first("author"), Category: first("category:zh-CN", "category"), Rules: append(metadata["match"], metadata["include"]...), Bytes: len(code), Modified: modified.Unix(), Code: code, SHA256: hex.EncodeToString(hash[:])}
	if entry.Category == "" {
		entry.Category = "阅读"
	}
	if entry.Name == "" {
		entry.Name = strings.TrimSuffix(filename, filepath.Ext(filename))
	}
	if entry.Version == "" {
		entry.Version = "未声明"
	}
	if entry.Description == "" {
		entry.Description = "通过 Via 安装后，进入测试页确认实际效果。"
	}
	for _, grant := range metadata["grant"] {
		if grant != "none" {
			entry.Grants = append(entry.Grants, grant)
		}
	}
	if !modified.IsZero() {
		entry.Updated = modified.In(readerLocation()).Format("2006-01-02 15:04")
	}
	entry.SourceURL = scriptLibraryPrefix + "source/" + entry.ID + ".user.js"
	entry.TestURL = scriptLibraryPrefix + "test?script=" + entry.ID
	return entry
}

func (s *Server) libraryScripts(r *http.Request) ([]libraryScript, error) {
	items := []libraryScript{}
	config, err := s.loadScriptLibraryConfig()
	if err != nil {
		return nil, err
	}
	dir, err := s.resolveContentPath(config.Directory, false)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		if len(items) >= 100 {
			break
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || strings.HasPrefix(entry.Name(), ".") || !strings.EqualFold(filepath.Ext(entry.Name()), ".js") {
			continue
		}
		file, err := s.resolveContentPath(config.Directory+"/"+entry.Name(), false)
		if err != nil {
			continue
		}
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > scriptLibraryMaxBytes {
			continue
		}
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		code, readErr := io.ReadAll(io.LimitReader(f, scriptLibraryMaxBytes+1))
		_ = f.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(code) == 0 || len(code) > scriptLibraryMaxBytes || !utf8.Valid(code) {
			continue
		}
		item := describeLibraryScript(entry.Name(), code, info.ModTime())
		item.StoragePath, item.Removable = config.Directory+"/"+entry.Name(), true
		if category, ok := config.Categories[entry.Name()]; ok {
			item.Category = category
		}
		if marker, ok := config.Markers[entry.Name()]; ok {
			item.Marker = &marker
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Modified == items[j].Modified {
			return items[i].Filename < items[j].Filename
		}
		return items[i].Modified > items[j].Modified
	})
	code, err := scriptProbeSource(r)
	if err != nil {
		return nil, err
	}
	probe := describeLibraryScript("script-injection-probe.user.js", code, time.Time{})
	probe.ID, probe.Category = "reader-probe", "调试"
	probe.Marker = &scriptMarker{Selectors: []string{"html"}, Attribute: "data-reader-script-probe", Value: "1.0.0"}
	probe.StoragePath = "内置于服务程序"
	probe.SourceURL = scriptLibraryPrefix + "source/reader-probe.user.js"
	probe.TestURL = scriptLibraryPrefix + "test?script=reader-probe"
	items = append(items, probe)
	return items, nil
}

func (s *Server) isLibraryScriptPath(relative string) bool {
	config, err := s.loadScriptLibraryConfig()
	if err != nil || !strings.HasPrefix(relative, config.Directory+"/") {
		return false
	}
	name := strings.TrimPrefix(relative, config.Directory+"/")
	return name != "" && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "/\\") && strings.EqualFold(filepath.Ext(name), ".js")
}

func findLibraryScript(items []libraryScript, id string) (libraryScript, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return libraryScript{}, false
}

func (s *Server) handleScriptLibrary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path == "/__scripts" {
		http.Redirect(w, r, scriptLibraryPrefix, http.StatusTemporaryRedirect)
		return
	}
	route := strings.TrimPrefix(r.URL.Path, scriptLibraryPrefix)
	if route == "assets/app-v1.js" {
		s.embeddedAssetHandler("text/javascript; charset=utf-8", scriptLibraryJS)(w, r)
		return
	}
	if route == "assets/style-v1.css" {
		s.embeddedAssetHandler("text/css; charset=utf-8", scriptLibraryCSS)(w, r)
		return
	}
	if route == "reports" {
		s.handleScriptTestReports(w, r)
		return
	}
	if route == "delete" {
		s.handleScriptLibraryDelete(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	items, err := s.libraryScripts(r)
	if err != nil {
		http.Error(w, "脚本目录不可用，请检查 NAS 挂载", 503)
		return
	}
	if route == "manifest.json" {
		if r.Method == http.MethodHead {
			writeDiagnosticJSONHead(w, 200)
		} else {
			writeDiagnosticJSON(w, 200, map[string]interface{}{"scripts": items})
		}
		return
	}
	if strings.HasPrefix(route, "source/") {
		id := strings.TrimSuffix(strings.TrimPrefix(route, "source/"), ".user.js")
		item, ok := findLibraryScript(items, id)
		if !ok || route != "source/"+id+".user.js" {
			http.NotFound(w, r)
			return
		}
		// Native installers read the source; nosniff prevents use as a page script.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `inline; filename="`+id+`.user.js"`)
		if r.Method == http.MethodGet {
			_, _ = w.Write(item.Code)
		}
		return
	}
	if route != "" && route != "test" {
		http.NotFound(w, r)
		return
	}
	selected, found := findLibraryScript(items, r.URL.Query().Get("script"))
	if route == "test" && !found {
		http.NotFound(w, r)
		return
	}
	paragraphs := make([]int, 18)
	for i := range paragraphs {
		paragraphs[i] = i + 1
	}
	categories := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		if !seen[item.Category] {
			categories = append(categories, item.Category)
			seen[item.Category] = true
		}
	}
	sort.Strings(categories)
	data := struct {
		Scripts                                                []libraryScript
		Selected                                               libraryScript
		Test                                                   bool
		CSRF                                                   string
		CanReport                                              bool
		Paragraphs                                             []int
		Categories                                             []string
		ReaderStyle, LibraryStyle, LibraryScript, Capabilities string
	}{items, selected, route == "test", csrfForPage(w, r), s.managementAuthenticated(w, r), paragraphs, categories,
		s.readerStyleURL(), assetURL(scriptLibraryPrefix+"assets/style-v1.css", scriptLibraryCSS), assetURL(scriptLibraryPrefix+"assets/app-v1.js", scriptLibraryJS), assetURL(browserCapabilitiesPath, browserCapabilities)}
	t, err := template.New("script-library").Parse(scriptLibraryHTML)
	if err != nil {
		http.Error(w, "Template error", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	if r.Method == http.MethodGet {
		_ = t.Execute(w, data)
	}
}

func (s *Server) handleScriptLibraryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "Method not allowed", 405)
		return
	}
	if !s.managementAuthenticated(w, r) {
		http.Error(w, "请使用内网入口或管理账号删除库文件", 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if !validCSRF(r, r.PostForm.Get("csrf")) {
		http.Error(w, "请刷新页面后重试", 403)
		return
	}
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	items, err := s.libraryScripts(r)
	if err != nil {
		http.Error(w, "脚本目录不可用，未删除文件", 503)
		return
	}
	item, ok := findLibraryScript(items, r.PostForm.Get("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !item.Removable || !s.isLibraryScriptPath(item.StoragePath) {
		http.Error(w, "内置测试脚本不能从库中删除；可在 Via 中卸载", 400)
		return
	}
	if r.PostForm.Get("sha256") != item.SHA256 {
		http.Error(w, "脚本文件已改变，请刷新后再删除", 409)
		return
	}
	if _, err = s.moveToTrash(item.StoragePath); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	http.Redirect(w, r, scriptLibraryPrefix+"?deleted=1", 303)
}

func (s *Server) loadScriptTestReports() ([]scriptTestReport, error) {
	file := filepath.Join(s.contentDir, ".script-tests.json")
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return []scriptTestReport{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, errors.New("invalid report store")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var reports []scriptTestReport
	if err = json.Unmarshal(data, &reports); err != nil || len(reports) > scriptReportLimit {
		return nil, errors.New("invalid report store")
	}
	return reports, nil
}

func (s *Server) handleScriptTestReports(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "Method not allowed", 405)
		return
	}
	if r.Method == http.MethodGet {
		s.scriptReportMu.Lock()
		reports, err := s.loadScriptTestReports()
		s.scriptReportMu.Unlock()
		if err != nil {
			http.Error(w, "测试记录不可用", 503)
			return
		}
		writeDiagnosticJSON(w, 200, map[string]interface{}{"reports": reports})
		return
	}
	if !s.managementAuthenticated(w, r) {
		http.Error(w, "请使用内网入口或管理账号保存记录", 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var input scriptReportRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(&struct{}{}) != io.EOF {
		http.Error(w, "Invalid report", 400)
		return
	}
	if !validCSRF(r, input.CSRF) {
		http.Error(w, "请刷新页面后重试", 403)
		return
	}
	items, err := s.libraryScripts(r)
	if err != nil {
		http.Error(w, "脚本目录不可用", 503)
		return
	}
	item, ok := findLibraryScript(items, input.Report.ScriptID)
	if !ok {
		http.Error(w, "Unknown script", 400)
		return
	}
	report := input.Report
	if report.ScriptSHA256 != item.SHA256 {
		http.Error(w, "脚本版本已改变，请刷新后重新测试", 409)
		return
	}
	if report.Status != "passed" && report.Status != "failed" && report.Status != "limited" && report.Status != "untested" {
		http.Error(w, "请选择测试结论", 400)
		return
	}
	if strings.TrimSpace(report.Device) == "" || utf8.RuneCountInString(report.Device) > 80 || utf8.RuneCountInString(report.WebView) > 100 || len(report.UserAgent) > 1024 || utf8.RuneCountInString(report.Note) > 500 || len(report.Capabilities) > 20 {
		http.Error(w, "Invalid report fields", 400)
		return
	}
	for key, value := range report.Capabilities {
		if len(key) > 40 || len(value) > 40 {
			http.Error(w, "Invalid capability", 400)
			return
		}
	}
	report.ID, err = randomID()
	if err != nil {
		http.Error(w, "Could not save report", 500)
		return
	}
	report.ScriptName = item.Name
	report.ScriptVersion = item.Version
	report.Role = normalizeDiagnosticRole(report.Role)
	report.ReceivedAt = time.Now().UTC().Format(time.RFC3339)
	s.scriptReportMu.Lock()
	defer s.scriptReportMu.Unlock()
	reports, err := s.loadScriptTestReports()
	if err != nil {
		http.Error(w, "测试记录损坏，未覆盖原记录", 503)
		return
	}
	reports = append([]scriptTestReport{report}, reports...)
	if len(reports) > scriptReportLimit {
		reports = reports[:scriptReportLimit]
	}
	data, err := json.MarshalIndent(reports, "", "  ")
	if err == nil {
		err = atomicBytes(filepath.Join(s.contentDir, ".script-tests.json"), data, 0600)
	}
	if err != nil {
		http.Error(w, "Could not save report", 500)
		return
	}
	writeDiagnosticJSON(w, 201, map[string]string{"id": report.ID, "message": "测试记录已保存"})
}
