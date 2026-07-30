package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T, markdown string, securityHeaders bool) *Server {
	t.Helper()

	contentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(contentDir, "index.md"), []byte(markdown), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contentDir, "style.css"), []byte("body {}"), 0o600); err != nil {
		t.Fatal(err)
	}

	return NewServer(contentDir, "0", securityHeaders)
}

func get(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

func writeContentFile(t *testing.T, contentDir, name, markdown string) {
	t.Helper()

	filePath := filepath.Join(contentDir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte(markdown), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNavigationUsesFileNamesAndFirstHeadings(t *testing.T) {
	server := testServer(t, "# Start here\n", true)
	writeContentFile(t, server.contentDir, "1.md", "# ChipDocs MCP – Onboarding\n")
	writeContentFile(t, server.contentDir, "docs/index.md", "# Documentation\n")
	writeContentFile(t, server.contentDir, "docs/setup guide.md", "# Setup\n")

	response := get(t, server.Handler(), "/1")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	body := response.Body.String()
	for _, expected := range []string{
		`<nav aria-label="Markdown navigation">`,
		`href="/"><span class="nav-label">Home · Start here</span><span class="nav-updated">刚刚</span></a>`,
		`href="/1" class="active" aria-current="page"><span class="nav-label">1 · ChipDocs MCP – Onboarding</span><span class="nav-updated">刚刚</span></a>`,
		`href="/docs/"><span class="nav-label">docs · Documentation</span><span class="nav-updated">刚刚</span></a>`,
		`href="/docs/setup%20guide"><span class="nav-label">docs/setup guide · Setup</span><span class="nav-updated">刚刚</span></a>`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("page does not contain %q", expected)
		}
	}
	if strings.Contains(body, ".md") {
		t.Fatal("navigation should not expose Markdown filename extensions")
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Date(2026, time.July, 30, 12, 0, 0, 0, time.Local)
	tests := []struct {
		updatedAt time.Time
		want      string
	}{
		{now.Add(-30 * time.Second), "刚刚"},
		{now.Add(-25 * time.Minute), "25m 前"},
		{now.Add(-3 * time.Hour), "3h 前"},
		{now.Add(-7 * 24 * time.Hour), "7d 前"},
		{now.Add(-31 * 24 * time.Hour), "2026-06-29"},
	}
	for _, test := range tests {
		if got := relativeTime(test.updatedAt, now); got != test.want {
			t.Errorf("relativeTime(%v) = %q, want %q", test.updatedAt, got, test.want)
		}
	}
}

func TestMarkdownRoute(t *testing.T) {
	tests := map[string]string{
		"index.md":            "/",
		"1.md":                "/1",
		"docs/index.md":       "/docs/",
		"docs/setup guide.md": "/docs/setup%20guide",
	}
	for input, want := range tests {
		if got := markdownRoute(input); got != want {
			t.Errorf("markdownRoute(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDocumentTitleUsesHeadingThenFileNameFallback(t *testing.T) {
	contentDir := t.TempDir()
	tests := []struct {
		filePath string
		markdown string
		want     string
	}{
		{filepath.Join(contentDir, "ChipDocs MCP.md"), "# ChipDocs MCP – Onboarding\n", "ChipDocs MCP – Onboarding"},
		{filepath.Join(contentDir, "index.md"), "# -\n", "Home"},
		{filepath.Join(contentDir, "meeting_notes.md"), "No top-level heading\n", "meeting_notes"},
	}
	for _, test := range tests {
		if got := documentTitle(test.filePath, contentDir, test.markdown); got != test.want {
			t.Errorf("documentTitle(%q) = %q, want %q", test.filePath, got, test.want)
		}
	}
}

func TestMarkdownPathsAllowReadableFileNames(t *testing.T) {
	server := testServer(t, "# Home\n", true)
	writeContentFile(t, server.contentDir, "ChipDocs MCP.md", "# ChipDocs MCP\n")
	writeContentFile(t, server.contentDir, "会议记录.md", "# 会议记录\n")

	for _, path := range []string{"/ChipDocs%20MCP", "/%E4%BC%9A%E8%AE%AE%E8%AE%B0%E5%BD%95"} {
		response := get(t, server.Handler(), path)
		if response.Code != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, response.Code)
		}
	}
	for _, path := range []string{"../secret", "docs/../secret", "docs\\secret", "docs//secret"} {
		if err := server.validatePath(path); err == nil {
			t.Errorf("validatePath(%q) unexpectedly succeeded", path)
		}
	}
}

func TestMermaidAssetsAreOnlyLoadedWhenNeeded(t *testing.T) {
	plain := testServer(t, "# Plain\n\n```go\nfmt.Println(\"hello\")\n```\n", true)
	plainPage := get(t, plain.Handler(), "/")
	if plainPage.Code != http.StatusOK {
		t.Fatalf("plain page status = %d", plainPage.Code)
	}
	if strings.Contains(plainPage.Body.String(), "/assets/mermaid") {
		t.Fatal("plain Markdown page unexpectedly loads Mermaid assets")
	}

	withMermaid := testServer(t, "# Diagram\n\n```mermaid\nflowchart LR\n  A --> B\n```\n", true)
	mermaidPage := get(t, withMermaid.Handler(), "/")
	body := mermaidPage.Body.String()
	for _, expected := range []string{
		`<code class="language-mermaid">`,
		mermaidModernSyntaxProbePath,
		mermaidLoaderPath,
		mermaidInitPath,
		mermaidStylePath,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("Mermaid page does not contain %q", expected)
		}
	}
	for _, unexpected := range []string{
		`src="` + mermaidLibraryPath + `"`,
		`src="` + mermaidLegacyLibraryPath + `"`,
	} {
		if strings.Contains(body, unexpected) {
			t.Errorf("Mermaid page should let the loader select a bundle, found %q", unexpected)
		}
	}
	if strings.Contains(body, "cdn.") {
		t.Fatal("Mermaid page should only load self-hosted assets")
	}
}

func TestEmbeddedMermaidAssets(t *testing.T) {
	server := testServer(t, "# Test\n", true)
	tests := []struct {
		path        string
		contentType string
		contains    string
	}{
		{mermaidLibraryPath, "text/javascript", "mermaid"},
		{mermaidLegacyLibraryPath, "text/javascript", "mermaid"},
		{mermaidModernSyntaxProbePath, "text/javascript", "||="},
		{mermaidLoaderPath, "text/javascript", "mermaid-10.9.6.min.js"},
		{mermaidInitPath, "text/javascript", `securityLevel: "strict"`},
		{mermaidStylePath, "text/css", ".mermaid"},
	}

	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			response := get(t, server.Handler(), test.path)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d", response.Code)
			}
			if !strings.HasPrefix(response.Header().Get("Content-Type"), test.contentType) {
				t.Errorf("Content-Type = %q", response.Header().Get("Content-Type"))
			}
			if response.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
				t.Errorf("Cache-Control = %q", response.Header().Get("Cache-Control"))
			}
			if !strings.Contains(response.Body.String(), test.contains) {
				t.Errorf("asset does not contain %q", test.contains)
			}
		})
	}

	missing := get(t, server.Handler(), "/assets/not-found.js")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", missing.Code)
	}
}

func TestMermaidLoaderUsesES5CompatibleSyntax(t *testing.T) {
	forbidden := regexp.MustCompile("(?m)\\b(?:async|await|const|let|class)\\b|=>|\\?\\.|\\?\\?|`|\\.replaceWith\\(|Array\\.from\\(")
	if match := forbidden.Find(mermaidLoader); match != nil {
		t.Fatalf("mermaid loader contains syntax or APIs unavailable to legacy WebViews: %q", match)
	}
	for _, expected := range []string{
		"structuredClone",
		"Object.hasOwn",
		"String.prototype.replaceAll",
		mermaidLibraryPath,
		mermaidLegacyLibraryPath,
	} {
		if !bytes.Contains(mermaidLoader, []byte(expected)) {
			t.Errorf("mermaid loader does not contain %q", expected)
		}
	}
	if !bytes.Contains(mermaidModernSyntaxProbe, []byte("||=")) {
		t.Fatal("modern syntax probe must test logical assignment used by Mermaid 11")
	}
}

func TestMermaidWorksWithDefaultContentSecurityPolicy(t *testing.T) {
	server := testServer(t, "# Diagram\n\n```mermaid\nflowchart LR\n  A --> B\n```\n", true)
	response := get(t, server.Handler(), "/")
	csp := response.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("CSP does not allow self-hosted scripts: %q", csp)
	}
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP unnecessarily allows inline scripts: %q", csp)
	}
}

func TestMermaidInitSupportsLegacyVerticalLayouts(t *testing.T) {
	for _, expected := range []string{
		"compatibilityMode === true",
		"reader-keep-horizontal",
		"(?:flowchart|graph)",
		"classDiagram",
		"stateDiagram",
		"renderSource",
	} {
		if !bytes.Contains(mermaidInit, []byte(expected)) {
			t.Errorf("Mermaid initializer does not contain %q", expected)
		}
	}
}
