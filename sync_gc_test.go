package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotGCProtectsCurrentBaselineBackupAndPending(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, ".sync-blobs"), 0700)
	s := &Server{contentDir: dir, fileSync: &syncLedger{Items: map[string]syncItem{}, Peers: map[string]map[string]syncItem{}}}
	old := time.Now().Add(-8 * 24 * time.Hour)
	put := func(text string, expired bool) string {
		hash := hashBytes([]byte(text))
		file := filepath.Join(dir, ".sync-blobs", hash)
		os.WriteFile(file, []byte(text), 0600)
		if expired {
			os.Chtimes(file, old, old)
		}
		return hash
	}
	current := put("current", true)
	baseline := put("baseline", true)
	backupHash := put("backup", true)
	garbage := put("garbage", true)
	recent := put("recent", false)
	s.fileSync.Items["one"] = syncItem{Hash: current}
	s.fileSync.Peers["peer"] = map[string]syncItem{"one": {Hash: baseline}}
	b, _ := json.Marshal(syncLedger{Items: map[string]syncItem{"one": {Hash: backupHash}}})
	os.WriteFile(filepath.Join(dir, ".sync-state.json.bak"), b, 0600)
	s.fileSync.Pending = &syncBatch{}
	if n := s.pruneSyncBlobsLocked(time.Now().Add(-7 * 24 * time.Hour)); n != 0 {
		t.Fatal("pending batch was collected")
	}
	s.fileSync.Pending = nil
	if n := s.pruneSyncBlobsLocked(time.Now().Add(-7 * 24 * time.Hour)); n != 1 {
		t.Fatalf("removed %d instead of one orphan", n)
	}
	if _, err := os.Stat(filepath.Join(dir, ".sync-blobs", garbage)); !os.IsNotExist(err) {
		t.Fatal("orphan remains")
	}
	for _, h := range []string{current, baseline, backupHash, recent} {
		if _, err := os.Stat(filepath.Join(dir, ".sync-blobs", h)); err != nil {
			t.Fatal("required snapshot removed")
		}
	}
	put("trash-protected", true)
	os.Mkdir(filepath.Join(dir, ".trash"), 0700)
	os.WriteFile(filepath.Join(dir, ".trash", "record"), []byte("pending"), 0600)
	if n := s.pruneSyncBlobsLocked(time.Now().Add(-7 * 24 * time.Hour)); n != 0 {
		t.Fatal("unresolved trash was collected")
	}
}

func TestSuccessfulSyncCollectsOldOrphanAfterPendingRecoveryStateClears(t *testing.T) {
	nas := syncTestServer(t, "nas")
	cloud := syncTestServer(t, "aws")
	hash := hashBytes([]byte("expired unreferenced snapshot"))
	file := filepath.Join(nas.contentDir, ".sync-blobs", hash)
	if err := os.WriteFile(file, []byte("expired unreferenced snapshot"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(file, old, old)
	if err := nas.runFileSync(testPeer(t, cloud, nil), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("successful nightly cleanup retained an expired orphan")
	}
}
