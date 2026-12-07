package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-markdown-server/deploy/aws/httpguard"
)

func TestManagementNetworkConfiguration(t *testing.T) {
	for _, value := range []string{"", "192.168.31.5/24,127.0.0.0/8,::1/128", "10.0.0.0/8,172.16.0.0/12,fc00::/7"} {
		s := &Server{}
		if err := s.configureManagementNetworks(value); err != nil {
			t.Fatalf("valid network configuration rejected: %v", err)
		}
	}
	for _, value := range []string{"192.168.31.1", "192.168.31.0/24,", "0.0.0.0/0", "192.168.0.0/8", "203.0.113.0/24", "::/0", "2001:db8::/32"} {
		s := &Server{}
		if err := s.configureManagementNetworks(value); err == nil {
			t.Fatalf("unsafe or invalid network configuration accepted: %s", value)
		}
	}
}

func TestManagementNetworkMatchesOnlyDirectPeers(t *testing.T) {
	s := managedServer(t)
	if err := s.configureManagementNetworks("192.168.31.0/24,127.0.0.0/8,::1/128"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		peer string
		want int
	}{
		{"192.168.31.20:4321", 200},
		{"127.0.0.1:4321", 200},
		{"[::1]:4321", 200},
		{"[::ffff:192.168.31.20]:4321", 200},
		{"192.168.32.20:4321", 401},
		{"10.0.0.20:4321", 401},
		{"203.0.113.20:4321", 401},
		{"192.168.31.20", 401},
	} {
		r := httptest.NewRequest("GET", "/manage/upload", nil)
		r.RemoteAddr = test.peer
		r.Host = "192.168.31.214:8090"
		r.Header.Set("X-Forwarded-For", "192.168.31.20")
		r.Header.Set("Forwarded", "for=192.168.31.20")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != test.want {
			t.Errorf("peer %s: got %d, want %d", test.peer, w.Code, test.want)
		}
	}
	// Untrusted clients can still use the configured management account.
	r := httptest.NewRequest("GET", "/manage/upload", nil)
	r.RemoteAddr = "203.0.113.20:4321"
	r.Host = "192.168.31.214:8090"
	r.SetBasicAuth("test-admin", "test-password")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("existing management login no longer works: %d", w.Code)
	}
}

func TestManagementNetworkAccessWithoutAccounts(t *testing.T) {
	s := testServer(t, "# Home\n", true)
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		peer string
		want int
	}{{"192.168.31.20:4321", 200}, {"203.0.113.20:4321", 503}} {
		r := httptest.NewRequest("GET", "/manage/upload", nil)
		r.RemoteAddr = test.peer
		r.Host = "192.168.31.214:8090"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != test.want {
			t.Fatalf("account-free management from %s: %d", test.peer, w.Code)
		}
	}
}

func TestTrustedManagementUploadDeleteRestoreAndCSRF(t *testing.T) {
	s := managedServer(t)
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		r.RemoteAddr = "192.168.31.20:4321"
		r.Host = "192.168.31.214:8090"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	page := serve(httptest.NewRequest("GET", "/", nil))
	var cookie *http.Cookie
	for _, item := range page.Result().Cookies() {
		if item.Name == managerCookie {
			t.Fatal("LAN access must not require an identity session")
		}
		if item.Name == csrfCookie {
			cookie = item
		}
	}
	if cookie == nil {
		t.Fatal("LAN pages still need a CSRF cookie")
	}
	post := func(route string, values url.Values, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", route, strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.AddCookie(cookie)
		return serve(r)
	}
	if got := post("/manage/delete", url.Values{"path": {"index.md"}}, "").Code; got != 403 {
		t.Fatalf("missing CSRF accepted: %d", got)
	}
	if got := post("/manage/delete", url.Values{"path": {"index.md"}, "csrf": {cookie.Value}}, "https://attacker.example").Code; got != 403 {
		t.Fatalf("cross-origin delete accepted: %d", got)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("csrf", cookie.Value)
	_ = writer.WriteField("directory", "")
	_ = writer.WriteField("conflict", "keep")
	file, err := writer.CreateFormFile("files", "trusted-lan.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write([]byte("# Trusted LAN\n"))
	_ = writer.Close()
	upload := httptest.NewRequest("POST", "/manage/upload", &body)
	upload.Header.Set("Content-Type", writer.FormDataContentType())
	upload.AddCookie(cookie)
	if got := serve(upload).Code; got != 303 {
		t.Fatalf("LAN upload failed: %d", got)
	}
	filePath := filepath.Join(s.contentDir, "trusted-lan.md")
	if data, err := os.ReadFile(filePath); err != nil || string(data) != "# Trusted LAN\n" {
		t.Fatal("uploaded content was not preserved")
	}
	if got := post("/manage/delete", url.Values{"csrf": {cookie.Value}, "path": {"trusted-lan.md"}, "return": {"/"}}, "").Code; got != 303 {
		t.Fatalf("LAN delete failed: %d", got)
	}
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Fatal("deleted test document is still active")
	}
	entries, err := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if err != nil || len(entries) != 1 {
		t.Fatal("deleted test document did not enter the trash")
	}
	if got := post("/manage/restore", url.Values{"csrf": {cookie.Value}, "id": {entries[0].Name()}}, "").Code; got != 303 {
		t.Fatalf("LAN restore failed: %d", got)
	}
	if data, err := os.ReadFile(filePath); err != nil || string(data) != "# Trusted LAN\n" {
		t.Fatal("restored test content differs")
	}
}

func TestTrustedManagementDoesNotExemptMachineAPIs(t *testing.T) {
	s := managedServer(t)
	s.apiWriteToken = "test-write-token"
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/api/v1/documents/probe.md", "/api/v1/documents/probe.md/append", "/api/v1/sync/info", "/api/v1/sync/manifest", "/api/v1/sync/blobs/test", "/api/v1/sync/apply", "/api/v1/sync/ack", "/api/v1/sync/gc"} {
		r := httptest.NewRequest("POST", route, strings.NewReader("{}"))
		r.RemoteAddr = "192.168.31.20:4321"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 401 {
			t.Errorf("machine API %s exempted: %d", route, w.Code)
		}
	}
}

func TestTrustedManagementDoesNotExemptOuterBasicAuth(t *testing.T) {
	s := managedServer(t)
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	handler, err := httpguard.Wrap(s.Handler(), httpguard.Config{Users: s.managementUsers})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/manage/upload", nil)
	r.RemoteAddr = "192.168.31.20:4321"
	r.Host = "192.168.31.214:8090"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("outer deployment login was bypassed: %d", w.Code)
	}
}

func TestTrustedManagementRejectsForeignHosts(t *testing.T) {
	s := managedServer(t)
	if err := s.configureManagementNetworks("192.168.31.0/24"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		host string
		want int
	}{
		{"192.168.31.214:8090", 200},
		{"localhost:8090", 200},
		{"[::1]:8090", 200},
		{"attacker.example", 401},
		{"203.0.113.10:8090", 401},
	} {
		r := httptest.NewRequest("GET", "/manage/upload", nil)
		r.RemoteAddr = "192.168.31.20:4321"
		r.Host = test.host
		r.Header.Set("X-Forwarded-Host", "192.168.31.214:8090")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != test.want {
			t.Errorf("host %s: got %d, want %d", test.host, w.Code, test.want)
		}
	}
}
