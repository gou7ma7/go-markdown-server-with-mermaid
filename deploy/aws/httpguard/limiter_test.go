package httpguard

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func rateTestRequest(handler http.Handler, ip, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "http://site.example"+path, nil)
	r.Header.Set("X-Reader-Client-IP", ip)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestRateLimitPerViewerAndWindowExpiry(t *testing.T) {
	p := defaultRatePolicy()
	p.IPRequests = 2
	p.IPWindow = time.Minute
	l := newRequestLimiter(p)
	l.trustClientIP = true
	now := time.Now()
	l.now = func() time.Time { return now }
	h := l.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for i := 0; i < 2; i++ {
		if w := rateTestRequest(h, "192.0.2.1", "/"); w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	w := rateTestRequest(h, "192.0.2.1", "/")
	if w.Code != 429 || w.Header().Get("Retry-After") != "60" {
		t.Fatal("expected 60-second throttle")
	}
	if w := rateTestRequest(h, "192.0.2.2", "/"); w.Code != 204 {
		t.Fatal("another viewer was throttled")
	}
	now = now.Add(time.Minute)
	if w := rateTestRequest(h, "192.0.2.1", "/"); w.Code != 204 {
		t.Fatal("window did not expire")
	}
}

func TestRateLimitGlobalAcrossDifferentIPs(t *testing.T) {
	p := defaultRatePolicy()
	p.TotalRequests = 2
	l := newRequestLimiter(p)
	l.trustClientIP = true
	h := l.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	rateTestRequest(h, "192.0.2.1", "/")
	rateTestRequest(h, "192.0.2.2", "/")
	if w := rateTestRequest(h, "192.0.2.3", "/"); w.Code != 429 {
		t.Fatal("global limit bypassed")
	}
}

func TestAPIFailureCooldownDoesNotLockNormalBrowsing(t *testing.T) {
	p := defaultRatePolicy()
	p.Failures = 2
	l := newRequestLimiter(p)
	l.trustClientIP = true
	now := time.Now()
	l.now = func() time.Time { return now }
	h := l.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/test" {
			w.WriteHeader(401)
		} else {
			w.WriteHeader(204)
		}
	}))
	rateTestRequest(h, "192.0.2.1", "/api/test")
	rateTestRequest(h, "192.0.2.1", "/api/test")
	if w := rateTestRequest(h, "192.0.2.1", "/api/test"); w.Code != 429 {
		t.Fatal("failed API authentication not throttled")
	}
	if w := rateTestRequest(h, "192.0.2.1", "/"); w.Code != 204 {
		t.Fatal("API failures locked normal browsing")
	}
	now = now.Add(time.Minute)
	if w := rateTestRequest(h, "192.0.2.1", "/api/test"); w.Code != 401 {
		t.Fatal("cooldown did not expire")
	}
}

func TestRequestConcurrencyQueueIsBounded(t *testing.T) {
	p := defaultRatePolicy()
	p.Active = 1
	p.Queued = 1
	p.QueueWait = time.Second
	l := newRequestLimiter(p)
	l.trustClientIP = true
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	h := l.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-release; w.WriteHeader(204) }))
	done := make(chan int, 2)
	go func() { done <- rateTestRequest(h, "192.0.2.1", "/").Code }()
	<-entered
	go func() { done <- rateTestRequest(h, "192.0.2.2", "/").Code }()
	deadline := time.Now().Add(time.Second)
	for len(l.queued) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(l.queued) != 1 {
		close(release)
		t.Fatal("second request did not queue")
	}
	if w := rateTestRequest(h, "192.0.2.3", "/"); w.Code != 429 {
		close(release)
		t.Fatal("queue bound not enforced")
	}
	close(release)
	for i := 0; i < 2; i++ {
		if code := <-done; code != 204 {
			t.Fatal("normal queued request failed", code)
		}
	}
}
