package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func retryAPI(s *Server, method, path, body, operation, condition string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-API-Write-Token", s.apiWriteToken)
	r.Header.Set("X-Operation-ID", operation)
	if condition != "" {
		r.Header.Set("If-Match", condition)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}
func TestDocumentOperationRetriesAcrossRestart(t *testing.T) {
	s := syncTestServer(t, "nas")
	syncPut(t, s, "retry.md", "# Start")
	item, _ := s.syncPathItem("retry.md")
	body := `{"title":"追加","content":"Only once"}`
	first := retryAPI(s, "POST", "/api/v1/documents/retry.md/append", body, "append-once", `"`+item.Revision+`"`)
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	restarted := NewServer(s.contentDir, "0", true)
	restarted.apiWriteToken = s.apiWriteToken
	again := retryAPI(restarted, "POST", "/api/v1/documents/retry.md/append", body, "append-once", `"`+item.Revision+`"`)
	if again.Code != 200 || again.Header().Get("ETag") != first.Header().Get("ETag") {
		t.Fatal("retry did not replay committed operation", again.Code)
	}
	data, _ := os.ReadFile(filepath.Join(s.contentDir, "retry.md"))
	if strings.Count(string(data), "Only once") != 1 {
		t.Fatal("append was duplicated")
	}
	changed := retryAPI(restarted, "POST", "/api/v1/documents/retry.md/append", `{"title":"追加","content":"Different"}`, "append-once", "")
	if changed.Code != 409 {
		t.Fatal("operation ID reuse accepted different body")
	}
	stale := retryAPI(restarted, "PUT", "/api/v1/documents/retry.md", "# stale", "put-stale", `"`+item.Revision+`"`)
	if stale.Code != 412 {
		t.Fatal("stale If-Match overwrite accepted")
	}
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest("PUT", "/api/v1/documents/new.md", strings.NewReader("# New"))
		r.Header.Set("X-API-Write-Token", s.apiWriteToken)
		r.Header.Set("If-None-Match", "*")
		r.Header.Set("X-Operation-ID", "create-once")
		w := httptest.NewRecorder()
		restarted.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("create retry failed", w.Code)
		}
	}
	// An independent create-only request must still reject an existing document.
	r := httptest.NewRequest("PUT", "/api/v1/documents/new.md", strings.NewReader("# Different"))
	r.Header.Set("X-API-Write-Token", s.apiWriteToken)
	r.Header.Set("If-None-Match", "*")
	w := httptest.NewRecorder()
	restarted.Handler().ServeHTTP(w, r)
	if w.Code != 412 {
		t.Fatal("create-only overwrite accepted")
	}
}
func TestRecoverInterruptedRenameCommitAndRestore(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(map[bool]string{false: "before-replace", true: "after-replace"}[complete], func(t *testing.T) {
			s := syncTestServer(t, "nas")
			syncPut(t, s, "before.md", "# Old")
			before, _ := s.syncPathItem("before.md")
			next := before
			next.Path = "after.md"
			next.Revision, _ = randomID()
			next.Hash = hashBytes([]byte("# New"))
			next.Size = 5
			if err := s.cacheSyncBlob([]byte("# New")); err != nil {
				t.Fatal(err)
			}
			cmd := syncApply{Operation: "interrupted-rename", Expected: before.Revision, Item: next, RequestHash: hashBytes([]byte("test command"))}
			s.fileSync.InFlight[cmd.Operation] = syncIntent{Command: cmd, Before: before}
			if err := s.saveSyncLocked(); err != nil {
				t.Fatal(err)
			}
			if _, err := s.moveToTrash(before.Path); err != nil {
				t.Fatal(err)
			}
			if complete {
				if err := atomicBytes(filepath.Join(s.contentDir, next.Path), []byte("# New"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			restarted := NewServer(s.contentDir, "0", true)
			refreshTest(t, restarted)
			if complete {
				assertFile(t, restarted, "after.md", []byte("# New"))
				item, _ := restarted.syncPathItem("after.md")
				if item.ID != before.ID || item.Revision != next.Revision {
					t.Fatal("completed intent lost identity")
				}
				if restarted.fileSync.Applied[cmd.Operation] != next.Revision {
					t.Fatal("completed intent receipt missing")
				}
			} else {
				assertFile(t, restarted, "before.md", []byte("# Old"))
				if restarted.fileSync.Applied[cmd.Operation] != "" {
					t.Fatal("unwritten version was acknowledged")
				}
			}
		})
	}
}
func TestCleanupCannotExpandAcknowledgedBatch(t *testing.T) {
	s := syncTestServer(t, "nas")
	syncPut(t, s, "a.md", "# A")
	syncPut(t, s, "b.md", "# B")
	cookies, token := managementCookies(t, s)
	for _, name := range []string{"a.md", "b.md"} {
		_ = managedPost(s, "/manage/delete", mapValues("csrf", token, "path", name), cookies)
	}
	a, _ := s.syncPathItem("a.md")
	b, _ := s.syncPathItem("b.md")
	batch, _ := randomID()
	peer, _ := randomID()
	ack := syncAck{Batch: batch, Peer: peer, Items: []syncItem{a}}
	request := func(route string, ack syncAck) *httptest.ResponseRecorder {
		data, _ := json.Marshal(ack)
		return retryAPI(s, "POST", "/api/v1/sync/"+route, string(data), "", "")
	}
	if w := request("ack", ack); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	ack.Items = append(ack.Items, b)
	if w := request("cleanup", ack); w.Code != 200 {
		t.Fatal(w.Code)
	}
	records, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if len(records) != 1 {
		t.Fatal("cleanup expanded past acknowledged entries")
	}
	record, err := s.readTrashRecord(records[0].Name())
	if err != nil || record.Path != "b.md" {
		t.Fatal("later deletion removed")
	}
}
func TestDirectoryDeletionCannotDeleteNewChild(t *testing.T) {
	s := syncTestServer(t, "nas")
	writeContentFile(t, s.contentDir, "folder/a.md", "# A")
	refreshTest(t, s)
	dir, _ := s.syncPathItem("folder")
	del := dir
	del.Deleted = true
	del.Revision, _ = randomID()
	if _, err := s.applySyncLocked(syncApply{Operation: "delete-folder", Expected: dir.Revision, Item: del}); err == nil {
		t.Fatal("nonempty folder removed during sync")
	}
	assertFile(t, s, "folder/a.md", []byte("# A"))
	if len(s.fileSync.InFlight) != 0 {
		t.Fatal("validation failure left a false operation intent")
	}
}

func TestSyncChunksAndStagingSymlink(t *testing.T) {
	s := syncTestServer(t, "nas")
	peer := testPeer(t, s, nil)
	data := []byte(strings.Repeat("content\n", 180000))
	hash := hashBytes(data)
	for _, offset := range []int{0, 0, 1 << 20} {
		end := offset + (1 << 20)
		if end > len(data) {
			end = len(data)
		}
		if _, _, err := peer.request("PUT", "blobs/"+hash+"?offset="+strconv.Itoa(offset)+"&size="+strconv.Itoa(len(data)), data[offset:end], "application/octet-stream"); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := os.ReadFile(s.blobPath(hash))
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatal("chunked resource or retry corrupted bytes")
	}
	other := hashBytes([]byte("unsafe"))
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.contentDir, ".sync-incoming", other)); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, _, err := peer.request("PUT", "blobs/"+other+"?offset=0&size=6", []byte("unsafe"), "application/octet-stream"); err == nil {
		t.Fatal("staging symlink accepted")
	}
	unchanged, _ := os.ReadFile(outside)
	if string(unchanged) != "safe" {
		t.Fatal("write escaped content volume")
	}
}
func TestDeletionDuringPendingBatchWaitsForNextBatch(t *testing.T) {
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
	syncPut(t, nas, "first.md", "# First")
	syncPut(t, cloud, "later.md", "# Later")
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	cookies, token := managementCookies(t, nas)
	_ = managedPost(nas, "/manage/delete", mapValues("csrf", token, "path", "first.md"), cookies)
	fail.Store(true)
	if err := nas.runFileSync(peer, false); err == nil {
		t.Fatal("expected interruption")
	}
	cookies, token = managementCookies(t, cloud)
	_ = managedPost(cloud, "/manage/delete", mapValues("csrf", token, "path", "later.md"), cookies)
	fail.Store(false)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, nas, "later.md", []byte("# Later"))
	records, _ := os.ReadDir(filepath.Join(cloud.contentDir, ".trash"))
	if len(records) != 1 {
		t.Fatal("new deletion was cleared by previous batch")
	}
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nas.contentDir, "later.md")); !os.IsNotExist(err) {
		t.Fatal("new deletion was not propagated")
	}
}
