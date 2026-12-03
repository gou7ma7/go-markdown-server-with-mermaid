package httpguard

import (
	"golang.org/x/crypto/bcrypt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureKey(t *testing.T) (string, string) {
	t.Helper()
	key := strings.Repeat("ab", 32)
	path := filepath.Join(t.TempDir(), "origin-key")
	if err := os.WriteFile(path, []byte(key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path, key
}

func TestOriginGuardPrecedesAuthenticationRateLimitsAndForwardedTrust(t *testing.T) {
	path, key := fixtureKey(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("fixture-password"), bcrypt.MinCost)
	called := 0
	cfg := Config{Users: map[string]string{"fixture": string(hash)}, RequireOriginKey: true,
		OriginKeyFile: path, RateLimitEnabled: true, PublicHost: "site.cloudfront.net"}
	h, err := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		if r.Header.Get(OriginHeader) != "" {
			t.Fatal("secret reached application")
		}
		if rateClientIP(r, true) != "198.51.100.7" {
			t.Fatal("viewer IP lost")
		}
		if r.Header.Get("X-API-Write-Token") != "fixture-token" {
			t.Fatal("machine token lost")
		}
		w.WriteHeader(204)
	}), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/", "/assets/app.js", "/api/v1/documents/test.md", "/api/v1/sync/info"} {
		for _, supplied := range []string{"", strings.Repeat("0", 64), key + "extra"} {
			r := httptest.NewRequest("PUT", "http://origin"+route, nil)
			r.SetBasicAuth("fixture", "fixture-password")
			r.Header.Set("X-Reader-Client-IP", "198.51.100.7")
			if supplied != "" {
				r.Header.Set(OriginHeader, supplied)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 403 || w.Header().Get("X-Reader-Rate-Limit") != "" || called != 0 {
				t.Fatal("invalid origin entered inner processing", w.Code)
			}
		}
	}
	r := httptest.NewRequest("GET", "http://origin/", nil)
	r.Header.Set(OriginHeader, key)
	r.Header.Add(OriginHeader, key)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("duplicate origin header accepted")
	}
	r = httptest.NewRequest("GET", "http://origin/", nil)
	r.Header.Set(OriginHeader, key)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("origin identity bypassed user authentication")
	}
	r = httptest.NewRequest("POST", "http://origin/api/v1/sync/apply", nil)
	r.SetBasicAuth("fixture", "fixture-password")
	r.Header.Set(OriginHeader, key)
	r.Header.Set("X-Reader-Client-IP", "198.51.100.7")
	r.Header.Set("X-API-Write-Token", "fixture-token")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 || called != 1 {
		t.Fatal("valid origin failed", w.Code)
	}
}

func TestOriginStartupFailsClosedForMissingOrUnsafeKey(t *testing.T) {
	path, _ := fixtureKey(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	cfg := Config{Users: map[string]string{"fixture": string(hash)}, RequireOriginKey: true}
	for _, invalid := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		cfg.OriginKeyFile = invalid
		if _, err := Wrap(http.NotFoundHandler(), cfg); err == nil {
			t.Fatal("missing key started server")
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	cfg.OriginKeyFile = path
	if _, err := Wrap(http.NotFoundHandler(), cfg); err == nil {
		t.Fatal("world-readable key accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Wrap(http.NotFoundHandler(), cfg); err == nil {
		t.Fatal("malformed key accepted")
	}
}

func TestUnprotectedDeploymentDoesNotTrustForwardedIP(t *testing.T) {
	r := httptest.NewRequest("GET", "http://origin/", nil)
	r.RemoteAddr = "192.0.2.9:12345"
	r.Header.Set("X-Reader-Client-IP", "198.51.100.7")
	if rateClientIP(r, false) != "192.0.2.9" {
		t.Fatal("untrusted deployment accepted forwarded IP")
	}
}
