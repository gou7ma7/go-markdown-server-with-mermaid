package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mapValues(values ...string) url.Values {
	result := url.Values{}
	for i := 0; i+1 < len(values); i += 2 {
		result.Set(values[i], values[i+1])
	}
	return result
}

func syncTestServer(t *testing.T, role string) *Server {
	s := managedServer(t)
	s.apiWriteToken = "sync-test-token"
	s.apiWriteMu.Lock()
	if err := s.refreshSyncLocked(); err != nil {
		t.Fatal(err)
	}
	s.fileSync.Role = role
	if err := s.saveSyncLocked(); err != nil {
		t.Fatal(err)
	}
	s.apiWriteMu.Unlock()
	return s
}
func refreshTest(t *testing.T, s *Server) {
	t.Helper()
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	if err := s.refreshSyncLocked(); err != nil {
		t.Fatal(err)
	}
}
func testPeer(t *testing.T, s *Server, wrapper func(http.Handler) http.Handler) *syncPeer {
	t.Helper()
	handler := s.Handler()
	if wrapper != nil {
		handler = wrapper(handler)
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return &syncPeer{base: server.URL, token: "sync-test-token", user: "test-admin", password: "test-password", client: server.Client()}
}
func assertFile(t *testing.T, s *Server, path string, want []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.contentDir, filepath.FromSlash(path)))
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("file %s content differs or missing", path)
	}
}
func syncPut(t *testing.T, s *Server, name, body string) {
	t.Helper()
	response := writeAPIRequest(t, s, http.MethodPut, "/api/v1/documents/"+name, "sync-test-token", body)
	if response.Code != 200 {
		t.Fatalf("PUT status=%d %s", response.Code, response.Body.String())
	}
}

func TestSyncBidirectionalCreateUpdateAndImages(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	writeContentFile(t, nas.contentDir, "nas.md", "# NAS\n")
	refreshTest(t, nas)
	writeContentFile(t, cloud.contentDir, "images/pic.png", string(pngFixture(t)))
	refreshTest(t, cloud)
	syncPut(t, cloud, "cloud.md", "# Cloud\n\n![图](images/pic.png)\n")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "cloud.md", []byte("# Cloud\n\n![图](images/pic.png)\n"))
	assertFile(t, nas, "images/pic.png", pngFixture(t))
	assertFile(t, cloud, "nas.md", []byte("# NAS\n"))
	syncPut(t, cloud, "cloud.md", "# Updated on AWS\n")
	syncPut(t, nas, "nas.md", "# Updated on NAS\n")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "cloud.md", []byte("# Updated on AWS\n"))
	assertFile(t, cloud, "nas.md", []byte("# Updated on NAS\n"))
	before := nas.fileSync.Cursor
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if len(nas.fileSync.LastJob.Conflicts) != 0 {
		t.Fatal("repeat run invented conflicts")
	}
	if nas.fileSync.Cursor != before {
		t.Fatal("repeat run changed document revisions")
	}
}

func TestSyncDeletionBothDirectionsAndTombstones(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	syncPut(t, nas, "a.md", "# A")
	syncPut(t, cloud, "b.md", "# B")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	cookies, token := managementCookies(t, nas)
	response := managedPost(nas, "/manage/delete", mapValues("csrf", token, "path", "a.md", "return", "/"), cookies)
	if response.Code != 303 {
		t.Fatal("NAS delete failed")
	}
	cookies, token = managementCookies(t, cloud)
	response = managedPost(cloud, "/manage/delete", mapValues("csrf", token, "path", "b.md", "return", "/"), cookies)
	if response.Code != 303 {
		t.Fatal("cloud delete failed")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Server{nas, cloud} {
		for _, name := range []string{"a.md", "b.md"} {
			if _, err := os.Stat(filepath.Join(s.contentDir, name)); !os.IsNotExist(err) {
				t.Fatal("deleted document resurrected")
			}
			item, ok := s.syncPathItem(name)
			if !ok || !item.Deleted {
				t.Fatal("deletion metadata disappeared")
			}
		}
		entries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
		if len(entries) != 0 {
			t.Fatal("acknowledged test trash not cleaned")
		}
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
}

func TestSyncConcurrentEditsAndDeleteVersusEditPreserveBoth(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	syncPut(t, nas, "shared.md", "# Base")
	syncPut(t, nas, "deleted.md", "# Base")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	syncPut(t, nas, "shared.md", "# NAS version")
	syncPut(t, cloud, "shared.md", "# AWS version")
	syncPut(t, nas, "deleted.md", "# Edited after baseline")
	cookies, token := managementCookies(t, cloud)
	_ = managedPost(cloud, "/manage/delete", mapValues("csrf", token, "path", "deleted.md"), cookies)
	syncPut(t, cloud, "new.md", "# Independent new article")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "shared.md", []byte("# NAS version"))
	assertFile(t, cloud, "shared.md", []byte("# AWS version"))
	assertFile(t, nas, "deleted.md", []byte("# Edited after baseline"))
	assertFile(t, nas, "new.md", []byte("# Independent new article"))
	if nas.fileSync.LastJob.Status != "partial" || len(nas.fileSync.LastJob.Conflicts) < 2 {
		t.Fatal("conflicting batch falsely reported complete")
	}
	copies, _ := filepath.Glob(filepath.Join(nas.contentDir, ".sync-conflicts", "*", "shared.md"))
	if len(copies) != 1 {
		t.Fatal("remote conflict content not preserved")
	}
	entries, _ := os.ReadDir(filepath.Join(cloud.contentDir, ".trash"))
	if len(entries) == 0 {
		t.Fatal("unresolved deletion trash prematurely cleaned")
	}
}

func TestSyncRetryKeepsNewChangesForNextBatch(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	var fail atomic.Bool
	peer := testPeer(t, cloud, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if fail.Load() && strings.HasSuffix(r.URL.Path, "/ack") {
				w.WriteHeader(503)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	syncPut(t, nas, "a.md", "# A")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	cookies, token := managementCookies(t, nas)
	_ = managedPost(nas, "/manage/delete", mapValues("csrf", token, "path", "a.md"), cookies)
	fail.Store(true)
	if err := nas.runFileSync(peer, false); err == nil {
		t.Fatal("expected interrupted acknowledgment")
	}
	if nas.fileSync.Pending == nil {
		t.Fatal("interrupted batch progress missing")
	}
	for _, s := range []*Server{nas, cloud} {
		entries, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
		if len(entries) == 0 {
			t.Fatal("unacknowledged trash cleared")
		}
	}
	syncPut(t, cloud, "later.md", "# Next batch")
	fail.Store(false)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nas.contentDir, "later.md")); !os.IsNotExist(err) {
		t.Fatal("new article improperly joined frozen retry")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "later.md", []byte("# Next batch"))
}

func TestSyncRenamesKeepIDAndRelativeImagePaths(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	writeContentFile(t, nas.contentDir, "旧文件夹/文章.md", "# 文档\n\n![图](图.png)")
	writeContentFile(t, nas.contentDir, "旧文件夹/图.png", string(pngFixture(t)))
	refreshTest(t, nas)
	old, _ := nas.syncPathItem("旧文件夹/文章.md")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(nas.contentDir, "旧文件夹"), filepath.Join(nas.contentDir, "新文件夹")); err != nil {
		t.Fatal(err)
	}
	refreshTest(t, nas)
	now, _ := nas.syncPathItem("新文件夹/文章.md")
	if now.ID != old.ID {
		t.Fatal("rename became a different article")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, cloud, "新文件夹/文章.md", []byte("# 文档\n\n![图](图.png)"))
	assertFile(t, cloud, "新文件夹/图.png", pngFixture(t))
	if _, err := os.Stat(filepath.Join(cloud.contentDir, "旧文件夹/文章.md")); !os.IsNotExist(err) {
		t.Fatal("old pathname remained active")
	}
}

func TestSyncDryRunAuthenticationAndWrongRevision(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	peer := testPeer(t, cloud, nil)
	syncPut(t, nas, "new.md", "# New")
	if err := nas.runFileSync(peer, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cloud.contentDir, "new.md")); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote cloud content")
	}
	if response := get(t, cloud.Handler(), "/api/v1/sync/manifest"); response.Code != 401 {
		t.Fatal("manifest is unprotected")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	item, _ := cloud.syncPathItem("new.md")
	wrong := item
	wrong.Revision = strings.Repeat("a", 48)
	if _, err := cloud.applySyncLocked(syncApply{Operation: "bad-version", Expected: strings.Repeat("b", 48), Item: wrong}); err == nil {
		t.Fatal("wrong revision overwrite succeeded")
	}
	wrong.Path = "../outside.md"
	if _, err := cloud.applySyncLocked(syncApply{Operation: "bad-path", Expected: item.Revision, Item: wrong}); err == nil {
		t.Fatal("unsafe path accepted")
	}
	self := testPeer(t, nas, nil)
	if err := nas.runFileSync(self, false); err == nil {
		t.Fatal("proxy back to NAS accepted as AWS")
	}
}

func TestSyncStateRestartRecoveryAndMissingMount(t *testing.T) {
	s := syncTestServer(t, "nas")
	syncPut(t, s, "saved.md", "# Saved")
	before, _ := s.syncPathItem("saved.md")
	copy := NewServer(s.contentDir, "0", true)
	copy.apiWriteToken = s.apiWriteToken
	refreshTest(t, copy)
	after, _ := copy.syncPathItem("saved.md")
	if before.ID != after.ID || before.Revision != after.Revision {
		t.Fatal("restart lost stable identity")
	}
	stateFile := filepath.Join(s.contentDir, ".sync-state.json")
	if err := os.WriteFile(stateFile, []byte("broken JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	copy = NewServer(s.contentDir, "0", true)
	refreshTest(t, copy)
	if err := os.Remove(filepath.Join(s.contentDir, ".sync-root-id")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNC_STORAGE_ID", s.fileSync.Storage)
	copy.apiWriteMu.Lock()
	err := copy.refreshSyncLocked()
	copy.apiWriteMu.Unlock()
	if err == nil {
		t.Fatal("missing storage marker accepted as empty source")
	}
	assertFile(t, s, "saved.md", []byte("# Saved"))
}

func TestSyncSharedImageDeletionAndTimezone(t *testing.T) {
	s := syncTestServer(t, "nas")
	writeContentFile(t, s.contentDir, "images/shared.png", string(pngFixture(t)))
	writeContentFile(t, s.contentDir, "one.md", "![图](images/shared.png)")
	writeContentFile(t, s.contentDir, "two.md", "![图](images/shared.png)")
	refreshTest(t, s)
	image, _ := s.syncPathItem("images/shared.png")
	deleted := image
	deleted.Deleted = true
	deleted.Revision = strings.Repeat("a", 48)
	if _, err := s.applySyncLocked(syncApply{Operation: "delete-shared", Expected: image.Revision, Item: deleted}); err == nil {
		t.Fatal("shared image was deleted")
	}
	t.Setenv("READER_TIMEZONE", "Asia/Shanghai")
	utc := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	if utc.In(readerLocation()).Format("2006-01-02 15:04") != "2026-12-01 01:00" {
		t.Fatal("display depends on host timezone")
	}
	if s.fileSync.Enabled || s.fileSync.Schedule != "" {
		t.Fatal("night time was silently fixed or enabled")
	}
	data, err := os.ReadFile(filepath.Join(s.contentDir, ".sync-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ledger syncLedger
	if json.Unmarshal(data, &ledger) != nil {
		t.Fatal("persistent JSON not valid")
	}
}
