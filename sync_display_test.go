package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPeriodicGUISettingPersistsAndRejectsInvalidInput(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "2h")
	nas := syncTestServer(t, "nas")
	save := func(value string) error {
		r := httptest.NewRequest("POST", "/manage/sync-settings", nil)
		r.PostForm = url.Values{"timezone": {"Asia/Shanghai"}, "time": {"21:30"}, "enabled": {"on"}, "intervalMinutes": {value}}
		return nas.saveSyncSettingsLocked(r)
	}
	if err := save("90"); err != nil {
		t.Fatal(err)
	}
	if interval, err := effectiveSyncInterval(nas.fileSync); err != nil || interval != 90*time.Minute {
		t.Fatal(interval, err)
	}
	if nas.fileSync.LastPeriodic == "" {
		t.Fatal("changed interval did not restart its timer")
	}
	restarted := NewServerWithWriteToken(nas.contentDir, "8080", true, "sync-test-token")
	if err := restarted.loadSyncLocked(); err != nil {
		t.Fatal(err)
	}
	if interval, err := effectiveSyncInterval(restarted.fileSync); err != nil || interval != 90*time.Minute {
		t.Fatal("restart lost GUI interval", interval, err)
	}
	for _, value := range []string{"-1", "1441", "1.5", "wrong"} {
		if err := save(value); err == nil || *nas.fileSync.PeriodicMinutes != 90 {
			t.Fatal("invalid interval changed settings", value)
		}
	}
	if err := save("0"); err != nil {
		t.Fatal(err)
	}
	if interval, _ := effectiveSyncInterval(nas.fileSync); interval != 0 || !nas.fileSync.Enabled {
		t.Fatal("disabling periodic runs changed nightly setting")
	}
}

func TestNextSyncDisplayHonorsNightlyWindowAndRetry(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "2h")
	t.Setenv("SYNC_AUTO_ON_WRITE", "1")
	t.Setenv("SYNC_REMOTE_OPEN", "08:00")
	t.Setenv("SYNC_REMOTE_CLOSE", "22:00")
	t.Setenv("SYNC_REMOTE_TIMEZONE", "Asia/Shanghai")
	t.Setenv("SYNC_REMOTE_READY_DELAY", "0s")
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 27, 20, 30, 0, 0, loc)
	state := &syncLedger{Role: "nas", Enabled: true, Schedule: "21:30", Timezone: loc.String(), LastPeriodic: now.UTC().Format(time.RFC3339Nano)}
	if next := nextSyncAttempt(state, now); !next.Equal(now.Add(time.Hour)) {
		t.Fatal("nightly job missing from prediction", next)
	}
	state.LastNight = "2026-12-27"
	if next := nextSyncAttempt(state, now); !next.Equal(time.Date(2026, 12, 28, 8, 0, 0, 0, loc)) {
		t.Fatal("periodic estimate ignored online window", next)
	}
	state.LocalSyncRequested = 1
	if next := nextSyncAttempt(state, now); !next.Equal(now) {
		t.Fatal("queued write did not take priority", next)
	}
	state.RetryNotBefore = now.Add(5 * time.Minute).UTC().Format(time.RFC3339Nano)
	if next := nextSyncAttempt(state, now); !next.Equal(now.Add(5 * time.Minute)) {
		t.Fatal("estimate ignored retry delay", next)
	}
	zero := 0
	state.PeriodicMinutes = &zero
	state.LocalSyncCompleted = 1
	state.Enabled = false
	if !nextSyncAttempt(state, now).IsZero() {
		t.Fatal("disabled jobs still have a prediction")
	}
}

func TestSyncPageUsesConfiguredDisplayTimezoneAndChineseStatus(t *testing.T) {
	t.Setenv("SYNC_INTERVAL", "2h")
	nas := syncTestServer(t, "nas")
	nas.fileSync.Timezone = "Asia/Shanghai"
	nas.fileSync.LastSuccess = "2026-12-27T12:00:00Z"
	nas.fileSync.LastJob.Status = "complete"
	if err := nas.saveSyncLocked(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/manage/sync", nil)
	r.SetBasicAuth("test-admin", "test-password")
	page := httptest.NewRecorder()
	nas.Handler().ServeHTTP(page, r)
	for _, text := range []string{"已完成", "2026-12-27 20:00:00", "Asia/Shanghai", `name="intervalMinutes"`, `value="120"`} {
		if page.Code != 200 || !strings.Contains(page.Body.String(), text) {
			t.Fatal("missing sync display", text, page.Code)
		}
	}
	if strings.Contains(page.Body.String(), "最近成功（UTC）") || strings.Contains(page.Body.String(), nas.fileSync.LastSuccess) {
		t.Fatal("raw UTC time still displayed")
	}
}
