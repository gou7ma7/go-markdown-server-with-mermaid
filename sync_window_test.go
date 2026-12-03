package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testSyncWindow(t *testing.T) {
	t.Helper()
	t.Setenv("SYNC_REMOTE_OPEN", "08:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "22:00")
	t.Setenv("SYNC_REMOTE_TIMEZONE", "Asia/Shanghai")
	t.Setenv("SYNC_REMOTE_READY_DELAY", "10m")
}
func TestSyncWindowBoundariesAndOvernight(t *testing.T) {
	testSyncWindow(t)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, c := range []struct{ input, want string }{
		{"2026-12-03 07:59", "2026-12-03 08:10"}, {"2026-12-03 08:00", "2026-12-03 08:10"}, {"2026-12-03 08:10", "2026-12-03 08:10"}, {"2026-12-03 21:59", "2026-12-03 21:59"}, {"2026-12-03 22:00", "2026-12-04 08:10"}, {"2026-12-31 23:00", "2027-01-01 08:10"},
	} {
		now, _ := time.ParseInLocation("2006-01-02 15:04", c.input, loc)
		next, err := syncNextAvailability(now.UTC())
		if err != nil || next.In(loc).Format("2006-01-02 15:04") != c.want {
			t.Fatalf("availability %s: %v %v", c.input, next, err)
		}
	}
	t.Setenv("SYNC_REMOTE_OPEN", "22:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "08:00")
	now := time.Date(2026, 12, 3, 23, 0, 0, 0, loc)
	next, err := syncNextAvailability(now)
	if err != nil || !next.Equal(now) {
		t.Fatal("overnight window unavailable")
	}
	t.Setenv("SYNC_REMOTE_READY_DELAY", "11h")
	if _, err := syncNextAvailability(now); err == nil {
		t.Fatal("invalid startup delay accepted")
	}
}
func TestSyncRetryHeadersAndMorningContinuation(t *testing.T) {
	testSyncWindow(t)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 3, 22, 0, 0, 0, loc)
	if date := parseSyncRetryAfter("36000", now); !date.Equal(now.Add(10 * time.Hour)) {
		t.Fatal("numeric Retry-After ignored")
	}
	tomorrow := now.Add(10 * time.Hour)
	if date := parseSyncRetryAfter(tomorrow.UTC().Format(http.TimeFormat), now); !date.Equal(tomorrow) {
		t.Fatal("HTTP-date Retry-After ignored")
	}
	if !parseSyncRetryAfter("-7", now).IsZero() {
		t.Fatal("negative Retry-After accepted")
	}
	state := &syncLedger{Role: "nas", Enabled: true, Schedule: "21:30", Timezone: "Asia/Shanghai", NightAttemptDay: "2026-12-03", RetryNotBefore: tomorrow.Add(10 * time.Minute).UTC().Format(time.RFC3339Nano), RetrySync: true}
	if run, _ := syncScheduleDue(state, tomorrow); run {
		t.Fatal("retry before service startup delay")
	}
	if run, day := syncScheduleDue(state, tomorrow.Add(10*time.Minute)); !run || day != "" {
		t.Fatal("previous-night continuation did not run in morning")
	}
	state.LastNight = state.NightAttemptDay
	state.NightAttemptDay = ""
	state.RetryNotBefore = ""
	state.RetrySync = false
	evening := time.Date(2026, 12, 4, 21, 30, 0, 0, loc)
	if run, day := syncScheduleDue(state, evening); !run || day != "2026-12-04" {
		t.Fatal("morning completion skipped the next evening")
	}
	state.RetryNotBefore = tomorrow.UTC().Format(time.RFC3339Nano)
	state.RetrySync = false
	if run, _ := syncScheduleDue(state, tomorrow.Add(20*time.Minute)); run {
		t.Fatal("preview failure started publishing in the morning")
	}
}
func TestScheduledShutdownKeepsFrozenBatchAndDefersRequests(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	var closed atomic.Bool
	var requests atomic.Int32
	peer := testPeer(t, cloud, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if closed.Load() && strings.HasSuffix(r.URL.Path, "/ack") {
				w.Header().Set("Retry-After", "36000")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(503)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "scheduled_shutdown"})
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	syncPut(t, nas, "queued.md", "# First")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	syncPut(t, nas, "queued.md", "# Pending")
	closed.Store(true)
	if err := nas.runFileSync(peer, false); err == nil {
		t.Fatal("expected shutdown response")
	}
	if nas.fileSync.Pending == nil || nas.fileSync.LastJob.Status != "deferred" {
		t.Fatal("shutdown lost pending batch")
	}
	batch := nas.fileSync.Pending.ID
	count := requests.Load()
	retry, err := time.Parse(time.RFC3339Nano, nas.fileSync.RetryNotBefore)
	if err != nil || retry.Before(time.Now().Add(9*time.Hour)) {
		t.Fatal("Retry-After was not persisted")
	}
	if err := nas.runFileSync(peer, false); err == nil {
		t.Fatal("retry should remain deferred")
	}
	if requests.Load() != count || nas.fileSync.Pending.ID != batch {
		t.Fatal("early retry sent requests or rebuilt the batch")
	}
	restarted := NewServer(nas.contentDir, "0", true)
	refreshTest(t, restarted)
	if restarted.fileSync.Pending.ID != batch || restarted.fileSync.RetryNotBefore == "" {
		t.Fatal("restart lost deferred progress")
	}
	closed.Store(false)
	nas.fileSync.RetryNotBefore = ""
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if nas.fileSync.Pending != nil {
		t.Fatal("resumed batch not acknowledged")
	}
	assertFile(t, cloud, "queued.md", []byte("# Pending"))
}
func TestInitialDeletionDoesNotResurrectAcrossDifferentIDs(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	syncPut(t, nas, "removed.md", "# Original")
	syncPut(t, cloud, "removed.md", "# Original")
	cookies, csrf := managementCookies(t, cloud)
	_ = managedPost(cloud, "/manage/delete", mapValues("csrf", csrf, "path", "removed.md"), cookies)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cloud.contentDir, "removed.md")); !os.IsNotExist(err) {
		t.Fatal("initial merge resurrected a cloud tombstone")
	}
	assertFile(t, nas, "removed.md", []byte("# Original"))
	if nas.fileSync.LastJob.Status != "partial" {
		t.Fatal("ambiguous initial deletion did not report conflict")
	}
	// Explicit user resolution: delete the old local copy, then merge identities.
	cookies, csrf = managementCookies(t, nas)
	_ = managedPost(nas, "/manage/delete", mapValues("csrf", csrf, "path", "removed.md"), cookies)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Server{nas, cloud} {
		item, _ := s.syncPathItem("removed.md")
		if !item.Deleted {
			t.Fatal("resolved tombstone was lost")
		}
		entries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
		if len(entries) != 0 {
			t.Fatal("adopted identity did not acknowledge its exact trash revision")
		}
	}
}
