package httpguard

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestProtectedOriginAuthenticationAndForwarding(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	users := map[string]string{"test-user": string(hash)}
	h, err := basicAuthHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "site.cloudfront.net" || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("public host and HTTPS were not restored")
		}
		if r.Header.Get("X-API-Write-Token") != "test-token" || r.Header.Get("Origin") != "https://site.cloudfront.net" {
			t.Error("application headers were not preserved")
		}
		w.WriteHeader(204)
	}), users, "site.cloudfront.net")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/assets/test.js", "/api/v1/sync/info"} {
		for _, password := range []string{"", "wrong", "test-password"} {
			r := httptest.NewRequest("GET", "http://private.internal"+path, nil)
			if password != "" {
				r.SetBasicAuth("test-user", password)
			}
			r.Header.Set("X-API-Write-Token", "test-token")
			r.Header.Set("Origin", "https://site.cloudfront.net")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			want := 401
			if password == "test-password" {
				want = 204
			}
			if w.Code != want {
				t.Fatalf("%s: got %d want %d", path, w.Code, want)
			}
		}
	}
}

func TestProtectedOriginFailsClosedWithoutAccounts(t *testing.T) {
	if _, err := basicAuthHandler(http.NotFoundHandler(), nil, "site.cloudfront.net"); err == nil {
		t.Fatal("missing accounts must prevent origin startup")
	}
}
