package main

import (
	"bytes"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"os"
)

const notFoundStylePath = "/assets/not-found.css"

//go:embed web/not-found.html
var notFoundHTML string

//go:embed web/not-found.css
var notFoundStyle []byte

var notFoundTemplate = template.Must(template.New("not-found").Parse(notFoundHTML))

type homeLink struct{ Label, URL string }

func configuredHomeLinks() ([]homeLink, error) {
	links := []homeLink{{"返回当前首页", "/"}}
	for _, setting := range []struct{ Name, Label string }{
		{"READER_PUBLIC_HOME_URL", "公网首页"},
		{"READER_LAN_HOME_URL", "内网首页"},
	} {
		value := os.Getenv(setting.Name)
		if value == "" {
			continue
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New(setting.Name + " must be an HTTP(S) home URL without credentials, query or fragment")
		}
		if u.Path == "" {
			u.Path = "/"
		}
		links = append(links, homeLink{setting.Label, u.String()})
	}
	return links, nil
}

func (s *Server) renderNotFoundPage(w http.ResponseWriter, r *http.Request) {
	links, err := configuredHomeLinks()
	if err != nil {
		http.Error(w, "首页链接配置不可用", http.StatusInternalServerError)
		return
	}
	data := struct {
		Homes []homeLink
		Style string
	}{links, assetURL(notFoundStylePath, notFoundStyle)}
	var output bytes.Buffer
	if err := notFoundTemplate.Execute(&output, data); err != nil {
		http.Error(w, "页面暂时不可用", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write(output.Bytes())
	}
}
