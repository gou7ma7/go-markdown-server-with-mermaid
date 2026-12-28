package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMissingArticleOffersConfiguredHomeLinks(t *testing.T) {
	t.Setenv("READER_PUBLIC_HOME_URL", "https://public.example")
	t.Setenv("READER_LAN_HOME_URL", "http://private.example:8090/")
	s := testServer(t, "# Actual homepage", true)
	page := get(t, s.Handler(), "/deleted-article")
	if page.Code != http.StatusNotFound || !strings.Contains(page.Header().Get("Content-Type"), "text/html") || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid 404 response", page.Code)
	}
	for _, text := range []string{"文章未找到", `href="/"`, `href="https://public.example/"`, `href="http://private.example:8090/"`} {
		if !strings.Contains(page.Body.String(), text) {
			t.Fatal("missing 404 navigation", text)
		}
	}
	if page.Header().Get("Location") != "" || strings.Contains(page.Body.String(), "Actual homepage") {
		t.Fatal("404 replaced with unrelated article")
	}
	r := httptest.NewRequest("HEAD", "/deleted-article", nil)
	head := httptest.NewRecorder()
	s.Handler().ServeHTTP(head, r)
	if head.Code != 404 || head.Body.Len() != 0 {
		t.Fatal("HEAD 404 contains a body")
	}
	if raw := get(t, s.Handler(), "/raw/deleted-article.md"); raw.Code != 404 || strings.Contains(raw.Body.String(), "公网首页") {
		t.Fatal("raw error became an HTML page")
	}
}

func TestHomeLinkConfigurationRejectsInvalidTargets(t *testing.T) {
	t.Setenv("READER_LAN_HOME_URL", "")
	for _, value := range []string{"javascript:alert(1)", "//public.example", "https://user:password@public.example", "https://public.example/?token=secret", "https://public.example/#section"} {
		t.Setenv("READER_PUBLIC_HOME_URL", value)
		if _, err := configuredHomeLinks(); err == nil {
			t.Fatal("invalid home target accepted")
		}
	}
	t.Setenv("READER_PUBLIC_HOME_URL", "")
	links, err := configuredHomeLinks()
	if err != nil || len(links) != 1 || links[0].URL != "/" {
		t.Fatal("missing current-site default", err)
	}
}
