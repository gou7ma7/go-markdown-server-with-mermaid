package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

//go:embed web/reader-default.css
var readerDefaultStyle []byte

const browserCapabilitiesPath = "/assets/browser-capabilities.js"

//go:embed web/browser-capabilities.js
var browserCapabilities []byte

func assetURL(path string, content []byte) string {
	sum := sha256.Sum256(content)
	return fmt.Sprintf("%s?v=%x", path, sum[:6])
}

func staticAssetHandler(contentType string, content []byte, immutable bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		if immutable {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		sum := sha256.Sum256(content)
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sum))
		http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(content))
	}
}

func (s *Server) embeddedAssetHandler(contentType string, content []byte) http.HandlerFunc {
	return staticAssetHandler(contentType, content, false)
}

func (s *Server) immutableAssetHandler(contentType string, content []byte) http.HandlerFunc {
	return staticAssetHandler(contentType, content, true)
}

func (s *Server) readerStyle() ([]byte, error) {
	file := filepath.Join(s.contentDir, "style.css")
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return readerDefaultStyle, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("style is not a regular file")
	}
	return os.ReadFile(file)
}

func (s *Server) readerStyleURL() string {
	content, _ := s.readerStyle()
	return assetURL("/style.css", content)
}

func diagnosticAssetRevision() string {
	sum := sha256.Sum256(bytes.Join([][]byte{diagnosticHTML, diagnosticStyle, diagnosticBootstrap, browserCapabilities,
		diagnosticProbeES2015, diagnosticProbeES2017, diagnosticProbeES2018,
		diagnosticProbeES2020, diagnosticProbeModule}, nil))
	return fmt.Sprintf("%x", sum[:6])
}

func renderDiagnosticHTML(w http.ResponseWriter) {
	revision := diagnosticAssetRevision()
	data := struct{ Style, Bootstrap, Revision, Capabilities string }{
		"/__diag/assets/style-v1.css?v=" + revision,
		diagnosticBootstrapPath + "?v=" + revision, revision,
		assetURL(browserCapabilitiesPath, browserCapabilities),
	}
	t, err := template.New("diagnostic").Parse(string(diagnosticHTML))
	if err != nil {
		http.Error(w, "Template error", 500)
		return
	}
	_ = t.Execute(w, data)
}
