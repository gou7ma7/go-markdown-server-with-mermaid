package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type scriptLibraryConfig struct {
	Directory  string            `json:"directory"`
	Categories map[string]string `json:"categories,omitempty"`
}

func (s *Server) loadScriptLibraryConfig() (scriptLibraryConfig, error) {
	config := scriptLibraryConfig{Directory: "js_backup"}
	file := filepath.Join(s.contentDir, ".script-library.json")
	info, err := os.Lstat(file)
	if os.IsNotExist(err) {
		return config, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<10 {
		return config, errors.New("invalid script library configuration")
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) > 32<<10 {
		return config, errors.New("script library configuration is unavailable")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&config) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return config, errors.New("invalid script library configuration")
	}
	if _, err := cleanContentPath(config.Directory, false); err != nil || len(config.Categories) > 100 {
		return config, errors.New("invalid script library directory or categories")
	}
	for filename, category := range config.Categories {
		if filepath.Base(filename) != filename || strings.ContainsAny(filename, "\\/") || !strings.EqualFold(filepath.Ext(filename), ".js") || strings.TrimSpace(category) == "" || utf8.RuneCountInString(category) > 40 {
			return config, errors.New("invalid script category")
		}
	}
	return config, nil
}

func scriptProbeSource(r *http.Request) ([]byte, error) {
	if r == nil {
		return nil, errors.New("missing script request")
	}
	host, err := url.Parse("//" + r.Host)
	if err != nil || host.Hostname() == "" || host.User != nil || host.Path != "" || host.RawQuery != "" || host.Fragment != "" || strings.ContainsAny(r.Host, "*\\\r\n") {
		return nil, errors.New("invalid script host")
	}
	scheme := "http"
	if secureRequest(r) {
		scheme = "https"
	}
	match := scheme + "://" + r.Host + "/*"
	return bytes.ReplaceAll(scriptInjectionProbe, []byte("{{MATCH}}"), []byte(match)), nil
}
