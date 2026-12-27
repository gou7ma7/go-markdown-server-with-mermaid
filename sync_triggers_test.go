package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func waitSync(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("automatic sync did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAutomaticWritesPreserveChangesArrivingDuringSync(t *testing.T) {
	t.Setenv("SYNC_AUTO_ON_WRITE", "1")
	t.Setenv("SYNC_INTERVAL", "")
	nas, cloud := syncTestServer(t, "nas"), syncTestServer(t, "aws")
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	peer := testPeer(t, cloud, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/sync/manifest" {
				once.Do(func() { close(started); <-release })
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); nas.runSyncWorker(ctx, func() (*syncPeer, error) { return peer, nil }) }()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("sync worker did not stop")
		}
	})
	syncPut(t, nas, "first.md", "# First")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("write did not wake worker")
	}
	syncPut(t, nas, "second.md", "# Second")
	close(release)
	waitSync(t, func() bool {
		nas.apiWriteMu.Lock()
		defer nas.apiWriteMu.Unlock()
		return nas.fileSync.LocalSyncCompleted == nas.fileSync.LocalSyncRequested && nas.fileSync.LocalSyncCompleted >= 2
	})
	assertFile(t, cloud, "first.md", []byte("# First"))
	assertFile(t, cloud, "second.md", []byte("# Second"))
	cookies, token := managementCookies(t, nas)
	if managedPost(nas, "/manage/delete", mapValues("csrf", token, "path", "first.md", "return", "/"), cookies).Code != 303 {
		t.Fatal("delete failed")
	}
	waitSync(t, func() bool { _, err := os.Stat(filepath.Join(cloud.contentDir, "first.md")); return os.IsNotExist(err) })
	waitSync(t, func() bool {
		nas.apiWriteMu.Lock()
		defer nas.apiWriteMu.Unlock()
		return nas.fileSync.LocalSyncCompleted == nas.fileSync.LocalSyncRequested
	})
	for _, server := range []*Server{nas, cloud} {
		entries, _ := os.ReadDir(filepath.Join(server.contentDir, ".trash"))
		found := false
		for _, entry := range entries {
			record, err := server.readTrashRecord(entry.Name())
			if err == nil && record.Path == "first.md" {
				found = true
			}
		}
		if !found {
			t.Fatal("daytime automatic deletion cleared the recycle bin")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("automatic worker did not finish before manual alignment")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	for _, server := range []*Server{nas, cloud} {
		entries, _ := os.ReadDir(filepath.Join(server.contentDir, ".trash"))
		for _, entry := range entries {
			record, err := server.readTrashRecord(entry.Name())
			if err == nil && record.Path == "first.md" {
				t.Fatal("confirmed manual alignment did not clean the test trash")
			}
		}
	}
}

func TestFnOSChangesQueueOnlyAfterRefreshAndUploadsQueue(t *testing.T) {
	t.Setenv("SYNC_AUTO_ON_WRITE", "1")
	nas := syncTestServer(t, "nas")
	before := nas.fileSync.LocalSyncRequested
	writeContentFile(t, nas.contentDir, "external.md", "# External")
	if nas.fileSync.LocalSyncRequested != before || len(nas.syncWake) != 0 {
		t.Fatal("direct file edit created an automatic watcher event")
	}
	cookies, token := managementCookies(t, nas)
	if managedPost(nas, "/manage/refresh", mapValues("csrf", token, "return", "/"), cookies).Code != 303 {
		t.Fatal("refresh failed")
	}
	if nas.fileSync.LocalSyncRequested <= before {
		t.Fatal("refresh did not queue detected change")
	}
	before = nas.fileSync.LocalSyncRequested
	if managedPost(nas, "/manage/refresh", mapValues("csrf", token, "return", "/"), cookies).Code != 303 || nas.fileSync.LocalSyncRequested <= before {
		t.Fatal("explicit refresh did not request alignment of already recorded changes")
	}
	before = nas.fileSync.LocalSyncRequested
	if uploadRequest(t, nas, "", "keep", []string{"uploaded.md"}, [][]byte{[]byte("# Upload")}, cookies, token).Code != 303 {
		t.Fatal("upload failed")
	}
	if nas.fileSync.LocalSyncRequested <= before {
		t.Fatal("upload did not queue sync")
	}
	restarted := NewServerWithWriteToken(nas.contentDir, "8080", true, "sync-test-token")
	refreshTest(t, restarted)
	if err := restarted.initializeSyncTriggersLocked(time.Now()); err != nil {
		t.Fatal(err)
	}
	if restarted.fileSync.LocalSyncRequested != nas.fileSync.LocalSyncRequested || len(restarted.syncWake) != 1 {
		t.Fatal("pending triggers did not survive restart")
	}
}

func TestPeriodicAndQueuedSyncRespectTwoHoursWindowAndBackoff(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "2h")
	t.Setenv("SYNC_AUTO_ON_WRITE", "1")
	t.Setenv("SYNC_REMOTE_OPEN", "08:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "22:00")
	t.Setenv("SYNC_REMOTE_TIMEZONE", "Asia/Shanghai")
	loc, _ := time.LoadLocation("Asia/Shanghai")
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, loc)
	state := &syncLedger{Role: "nas", LastPeriodic: start.UTC().Format(time.RFC3339Nano)}
	if due, _ := syncJobDue(state, start.Add(119*time.Minute)); due {
		t.Fatal("periodic job started early")
	}
	if due, _ := syncJobDue(state, start.Add(2*time.Hour)); !due {
		t.Fatal("two-hour job not due")
	}
	state.LocalSyncRequested = 1
	if due, _ := syncJobDue(state, time.Date(2026, 12, 27, 23, 0, 0, 0, loc)); due {
		t.Fatal("offline window triggered remote access")
	}
	if due, _ := syncJobDue(state, start); !due {
		t.Fatal("queued change waited for periodic timer")
	}
	state.RetryNotBefore = start.Add(5 * time.Minute).UTC().Format(time.RFC3339Nano)
	if due, _ := syncJobDue(state, start); due {
		t.Fatal("Retry-After was ignored")
	}
	state.LocalSyncCompleted = state.LocalSyncRequested
	state.RetrySync = true
	if due, _ := syncJobDue(state, start.Add(5*time.Minute)); !due {
		t.Fatal("failed automatic job was not retried without nightly scheduling")
	}
}

func TestUnchangedDaytimeChecksDoNotAccumulateAcknowledgments(t *testing.T) {
	nas, cloud := syncTestServer(t, "nas"), syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	before := len(cloud.fileSync.Acks)
	for i := 0; i < 2; i++ {
		if err := nas.runFileSyncMode(peer, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if len(cloud.fileSync.Acks) != before {
		t.Fatal("unchanged periodic checks created redundant acknowledgment records")
	}
}
