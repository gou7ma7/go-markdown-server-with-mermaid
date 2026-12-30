package main

import (
	"context"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFixedSyncTimesAndAPIEffectsRespectOnlineWindow(t *testing.T) {
	t.Setenv("SYNC_AUTO_ON_WRITE", "1")
	t.Setenv("SYNC_REMOTE_OPEN", "07:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "23:00")
	t.Setenv("SYNC_REMOTE_READY_DELAY", "10m")
	t.Setenv("SYNC_REMOTE_TIMEZONE", "Asia/Shanghai")
	loc, _ := time.LoadLocation("Asia/Shanghai")
	zero := 0
	state := &syncLedger{Role: "nas", Timezone: loc.String(), MorningSchedule: "07:10", Schedule: "22:45", Enabled: true, PeriodicMinutes: &zero}
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 30, hour, minute, 0, 0, loc) }
	if due, _ := syncJobDue(state, at(7, 9)); due {
		t.Fatal("sync started before cloud was ready")
	}
	if due, _ := syncJobDue(state, at(7, 10)); !due {
		t.Fatal("opening job missing")
	}
	state.LastMorning = "2026-12-30"
	if due, _ := syncJobDue(state, at(7, 11)); due {
		t.Fatal("opening job repeated")
	}
	state.LocalSyncRequested = 1
	if due, _ := syncJobDue(state, at(14, 0)); !due {
		t.Fatal("API event waited until the fixed evening time")
	}
	state.LocalSyncCompleted = 1
	if due, _ := syncJobDue(state, at(22, 44)); due {
		t.Fatal("closing job started early")
	}
	if due, day := syncJobDue(state, at(22, 45)); !due || day != "2026-12-30" {
		t.Fatal("closing job missing")
	}
	state.LastNight = "2026-12-30"
	if due, _ := syncJobDue(state, at(22, 46)); due {
		t.Fatal("closing job repeated")
	}
	state.LocalSyncRequested = 2
	if due, _ := syncJobDue(state, at(23, 0)); due {
		t.Fatal("API event ignored the offline window")
	}
	state.RetryNotBefore = at(22, 55).UTC().Format(time.RFC3339Nano)
	if due, _ := syncJobDue(state, at(22, 50)); due {
		t.Fatal("event ignored the retry delay")
	}
}

func TestOpeningJobKeepsTrashAndPersistsDailyReceipt(t *testing.T) {
	t.Setenv("SYNC_AUTO_ON_WRITE", "0")
	t.Setenv("SYNC_INTERVAL", "0")
	t.Setenv("SYNC_REMOTE_OPEN", "")
	t.Setenv("SYNC_REMOTE_CLOSE", "")
	nas, cloud := syncTestServer(t, "nas"), syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	syncPut(t, nas, "opening-test.md", "# Opening test\n")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if _, err := nas.moveToTrash("opening-test.md"); err != nil {
		t.Fatal(err)
	}
	refreshTest(t, nas)
	zero := 0
	nas.fileSync.MorningSchedule = "00:00"
	nas.fileSync.PeriodicMinutes = &zero
	if err := nas.saveSyncLocked(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); nas.runSyncWorker(ctx, func() (*syncPeer, error) { return peer, nil }) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})
	nas.syncWake <- struct{}{}
	waitSync(t, func() bool {
		nas.apiWriteMu.Lock()
		defer nas.apiWriteMu.Unlock()
		return nas.fileSync.LastMorning != ""
	})
	cancel()
	<-done
	if _, err := os.Stat(filepath.Join(cloud.contentDir, "opening-test.md")); !os.IsNotExist(err) {
		t.Fatal("opening job did not propagate deletion")
	}
	trash, err := os.ReadDir(filepath.Join(cloud.contentDir, ".trash"))
	if err != nil || len(trash) == 0 {
		t.Fatal("opening job prematurely cleaned trash", err)
	}
	restarted := NewServerWithWriteToken(nas.contentDir, "8080", true, "sync-test-token")
	if err := restarted.loadSyncLocked(); err != nil {
		t.Fatal(err)
	}
	if restarted.fileSync.LastMorning != nas.fileSync.LastMorning || restarted.fileSync.MorningSchedule != "00:00" {
		t.Fatal("restart lost opening receipt")
	}
	if due, _ := syncJobDue(restarted.fileSync, time.Now()); due {
		t.Fatal("completed opening job repeated after restart")
	}
}

func TestMorningSettingsAndNextRunUseConfiguredTimezone(t *testing.T) {
	t.Setenv("SYNC_REMOTE_OPEN", "07:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "23:00")
	t.Setenv("SYNC_REMOTE_READY_DELAY", "10m")
	t.Setenv("SYNC_REMOTE_TIMEZONE", "Asia/Shanghai")
	nas := syncTestServer(t, "nas")
	r := httptest.NewRequest("POST", "/manage/sync-settings", nil)
	r.PostForm = url.Values{"timezone": {"Asia/Shanghai"}, "morningTime": {"07:10"}, "time": {"22:45"}, "enabled": {"on"}, "intervalMinutes": {"0"}}
	if err := nas.saveSyncSettingsLocked(r); err != nil {
		t.Fatal(err)
	}
	if nas.fileSync.MorningSchedule != "07:10" || nas.fileSync.Schedule != "22:45" || *nas.fileSync.PeriodicMinutes != 0 {
		t.Fatal("fixed times were not persisted")
	}
	r.PostForm.Set("morningTime", "25:00")
	if err := nas.saveSyncSettingsLocked(r); err == nil || nas.fileSync.MorningSchedule != "07:10" {
		t.Fatal("invalid opening time changed settings")
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	state := *nas.fileSync
	state.LastMorning = "2026-12-30"
	state.LastNight = ""
	now := time.Date(2026, 12, 30, 21, 0, 0, 0, loc)
	if next := nextSyncAttempt(&state, now); !next.Equal(time.Date(2026, 12, 30, 22, 45, 0, 0, loc)) {
		t.Fatal("closing prediction is wrong", next)
	}
	state.LastNight = "2026-12-30"
	if next := nextSyncAttempt(&state, now); !next.Equal(time.Date(2026, 12, 31, 7, 10, 0, 0, loc)) {
		t.Fatal("opening prediction is wrong", next)
	}
}
