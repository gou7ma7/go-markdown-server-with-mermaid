package httpguard

import (
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

const OriginHeader = "X-Reader-Origin-Key"

// Config contains deployment configuration. OriginKeyFile is a restricted local
// file; plaintext keys must never be passed through CLI arguments or logs.
type Config struct {
	Users            map[string]string
	PublicHost       string
	RateLimitEnabled bool
	RequireOriginKey bool
	OriginKeyFile    string
}

// Wrap uses one server process. The origin check runs before rate accounting,
// forwarded-IP trust, bcrypt authentication, and application handlers.
func Wrap(next http.Handler, cfg Config) (http.Handler, error) {
	var key string
	if cfg.RequireOriginKey {
		var err error
		key, err = readOriginKey(cfg.OriginKeyFile)
		if err != nil {
			return nil, err
		}
	}
	handler, err := basicAuthHandler(next, cfg.Users, cfg.PublicHost)
	if err != nil {
		return nil, err
	}
	if cfg.RateLimitEnabled {
		limiter := newRequestLimiter(defaultRatePolicy())
		limiter.trustClientIP = cfg.RequireOriginKey
		handler = limiter.handler(handler)
	}
	if cfg.RequireOriginKey {
		handler = originGuard(handler, key)
	}
	return handler, nil
}

func readOriginKey(path string) (string, error) {
	if path == "" {
		return "", errors.New("origin validation requires an origin key file")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("origin key file unavailable: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0027 != 0 {
		return "", errors.New("origin key file must be regular, private, and not group-writable")
	}
	if info.Size() > 256 {
		return "", errors.New("invalid origin key file size")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("origin key file unreadable: %w", err)
	}
	key := strings.TrimSpace(string(data))
	decoded, err := hex.DecodeString(key)
	if err != nil || len(key) != 64 || len(decoded) != 32 {
		return "", errors.New("origin key file must contain a 256-bit hexadecimal key")
	}
	return key, nil
}

func originGuard(next http.Handler, key string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.Header.Values(OriginHeader)
		supplied := r.Header.Get(OriginHeader)
		// Reject duplicate headers and wrong lengths; compare fixed-length secrets.
		accepted := len(values) == 1 && len(supplied) == len(key) &&
			subtle.ConstantTimeCompare([]byte(supplied), []byte(key)) == 1
		// Never allow the origin secret to reach business handlers or diagnostics.
		r.Header.Del(OriginHeader)
		if !accepted {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
