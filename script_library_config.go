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
	Directory  string                  `json:"directory"`
	Categories map[string]string       `json:"categories,omitempty"`
	Markers    map[string]scriptMarker `json:"markers,omitempty"`
}

type scriptMarker struct {
	Selectors []string `json:"selectors"`
	Attribute string   `json:"attribute,omitempty"`
	Value     string   `json:"value,omitempty"`
}

func validLibraryFilename(filename string) bool {
	return filename != "" && !strings.HasPrefix(filename, ".") && filepath.Base(filename) == filename && !strings.ContainsAny(filename, "\\/") && strings.EqualFold(filepath.Ext(filename), ".js")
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
	if _, err := cleanContentPath(config.Directory, false); err != nil || len(config.Categories) > 100 || len(config.Markers) > 100 {
		return config, errors.New("invalid script library directory or categories")
	}
	for filename, category := range config.Categories {
		if !validLibraryFilename(filename) || strings.TrimSpace(category) == "" || !utf8.ValidString(category) || utf8.RuneCountInString(category) > 40 {
			return config, errors.New("invalid script category")
		}
	}
	for filename, marker := range config.Markers {
		if !validLibraryFilename(filename) || len(marker.Selectors) == 0 || len(marker.Selectors) > 8 || len(marker.Attribute) > 80 || len(marker.Value) > 256 || (marker.Attribute == "" && marker.Value != "") {
			return config, errors.New("invalid script marker")
		}
		for _, selector := range marker.Selectors {
			if strings.TrimSpace(selector) == "" || len(selector) > 256 || !utf8.ValidString(selector) || strings.ContainsRune(selector, 0) {
				return config, errors.New("invalid script marker selector")
			}
		}
		if !utf8.ValidString(marker.Attribute) || !utf8.ValidString(marker.Value) || strings.ContainsAny(marker.Attribute, "\x00\r\n\t ") {
			return config, errors.New("invalid script marker attribute")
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
