package httpguard

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ratePolicy struct {
	IPRequests, TotalRequests, Failures, Active, Queued       int
	IPWindow, TotalWindow, FailureWindow, Cooldown, QueueWait time.Duration
}

func defaultRatePolicy() ratePolicy {
	return ratePolicy{IPRequests: 1000, IPWindow: 300 * time.Second,
		TotalRequests: 600, TotalWindow: time.Minute, Failures: 5,
		FailureWindow: time.Minute, Cooldown: time.Minute,
		Active: 4, Queued: 64, QueueWait: 5 * time.Second}
}

type rateClient struct {
	requests []time.Time
	failures map[string][]time.Time
	blocked  map[string]time.Time
	seen     time.Time
}

type requestLimiter struct {
	mu             sync.Mutex
	policy         ratePolicy
	clients        map[string]*rateClient
	all            []time.Time
	lastSweep      time.Time
	now            func() time.Time
	active, queued chan struct{}
	trustClientIP  bool
}

func newRequestLimiter(policy ratePolicy) *requestLimiter {
	return &requestLimiter{policy: policy, clients: map[string]*rateClient{}, now: time.Now,
		active: make(chan struct{}, policy.Active), queued: make(chan struct{}, policy.Queued)}
}

// A forwarding header is trusted only after the outer origin-key guard succeeds.
// Without that guard, use the connection peer even if a viewer supplies this header.
func rateClientIP(r *http.Request, trusted bool) string {
	if ip := net.ParseIP(r.Header.Get("X-Reader-Client-IP")); trusted && ip != nil {
		return ip.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return "unknown"
}

func rateAuthScope(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return "api"
	}
	return "reader"
}

func recentRequests(values []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(values) && !values[i].After(cutoff) {
		i++
	}
	if i == len(values) {
		return nil
	}
	if i > 0 {
		return append([]time.Time(nil), values[i:]...)
	}
	return values
}

func (l *requestLimiter) admit(ip, scope string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) >= time.Minute {
		for key, client := range l.clients {
			if now.Sub(client.seen) > 10*time.Minute {
				delete(l.clients, key)
			}
		}
		l.lastSweep = now
	}
	l.all = recentRequests(l.all, now.Add(-l.policy.TotalWindow))
	if len(l.all) >= l.policy.TotalRequests {
		return l.all[0].Add(l.policy.TotalWindow).Sub(now)
	}
	c := l.clients[ip]
	if c == nil {
		// Bound memory even if authenticated traffic cycles through many addresses.
		if len(l.clients) >= 10000 {
			return time.Minute
		}
		c = &rateClient{failures: map[string][]time.Time{}, blocked: map[string]time.Time{}}
		l.clients[ip] = c
	}
	c.seen = now
	if until := c.blocked[scope]; until.After(now) {
		return until.Sub(now)
	}
	c.requests = recentRequests(c.requests, now.Add(-l.policy.IPWindow))
	if len(c.requests) >= l.policy.IPRequests {
		return c.requests[0].Add(l.policy.IPWindow).Sub(now)
	}
	c.requests = append(c.requests, now)
	l.all = append(l.all, now)
	return 0
}

func (l *requestLimiter) failedAuthentication(ip, scope string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.clients[ip]
	if c == nil {
		return
	}
	now := l.now()
	c.failures[scope] = recentRequests(c.failures[scope], now.Add(-l.policy.FailureWindow))
	c.failures[scope] = append(c.failures[scope], now)
	if len(c.failures[scope]) >= l.policy.Failures {
		c.blocked[scope] = now.Add(l.policy.Cooldown)
		c.failures[scope] = nil
	}
}

func tooManyRequests(w http.ResponseWriter, retry time.Duration) {
	seconds := int((retry + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "Too many requests; please retry later", http.StatusTooManyRequests)
}

func (l *requestLimiter) acquire(ctx context.Context) bool {
	select {
	case l.active <- struct{}{}:
		return true
	default:
	}
	select {
	case l.queued <- struct{}{}:
	default:
		return false
	}
	defer func() { <-l.queued }()
	timer := time.NewTimer(l.policy.QueueWait)
	defer timer.Stop()
	select {
	case l.active <- struct{}{}:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

type rateResponse struct {
	http.ResponseWriter
	status int
}

func (w *rateResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *rateResponse) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}
func (w *rateResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *rateResponse) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (l *requestLimiter) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, scope := rateClientIP(r, l.trustClientIP), rateAuthScope(r)
		w.Header().Set("X-Reader-Rate-Limit", "ip="+strconv.Itoa(l.policy.IPRequests)+"/"+strconv.Itoa(int(l.policy.IPWindow/time.Second))+"s")
		if retry := l.admit(ip, scope); retry > 0 {
			tooManyRequests(w, retry)
			return
		}
		if !l.acquire(r.Context()) {
			tooManyRequests(w, 2*time.Second)
			return
		}
		defer func() { <-l.active }()
		observed := &rateResponse{ResponseWriter: w}
		next.ServeHTTP(observed, r)
		if observed.status == http.StatusUnauthorized {
			l.failedAuthentication(ip, scope)
		}
	})
}
