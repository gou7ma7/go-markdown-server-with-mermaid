package httpguard

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// basicAuthHandler protects all origin routes. publicHost is deployment configuration
// used to keep same-origin CSRF checks and Secure cookies correct behind CloudFront.
func basicAuthHandler(next http.Handler, users map[string]string, publicHost string) (http.Handler, error) {
	if len(users) == 0 {
		return nil, errors.New("protected origin requires management accounts")
	}
	if strings.ContainsAny(publicHost, "/\\:\r\n \t") {
		return nil, errors.New("invalid public origin host")
	}
	var mu sync.Mutex
	verified := make(map[[32]byte]bool)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		digest := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		mu.Lock()
		ok := verified[digest]
		mu.Unlock()
		if !ok {
			user, password, basic := r.BasicAuth()
			hash, found := users[user]
			ok = basic && found && bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
			if ok {
				mu.Lock()
				// Cache only verified credentials, never attacker-supplied failures.
				if len(verified) < 64 {
					verified[digest] = true
				}
				mu.Unlock()
			}
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Markdown Reader", charset="UTF-8"`)
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		if publicHost != "" {
			r.Host = publicHost
			r.Header.Set("X-Forwarded-Proto", "https")
		}
		next.ServeHTTP(w, r)
	}), nil
}
