package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Called only after acknowledged cleanup. Current, baseline and recovery
// snapshots are retained. Unfinished work suspends collection. Tombstones and
// idempotency receipts stay intact to prevent deleted files from reappearing.
func (s *Server) pruneSyncBlobsLocked(cutoff time.Time) int {
	if s.fileSync == nil || s.fileSync.Pending != nil || len(s.fileSync.InFlight) != 0 {
		return 0
	}
	for _, name := range []string{".trash", ".sync-conflicts", ".sync-incoming"} {
		entries, err := os.ReadDir(filepath.Join(s.contentDir, name))
		if (err != nil && !os.IsNotExist(err)) || len(entries) != 0 {
			return 0
		}
	}
	keep := map[string]bool{}
	mark := func(state *syncLedger) {
		for _, item := range state.Items {
			if !item.Deleted {
				keep[item.Hash] = true
			}
		}
		for _, items := range state.Peers {
			for _, item := range items {
				if !item.Deleted {
					keep[item.Hash] = true
				}
			}
		}
	}
	mark(s.fileSync)
	if data, err := os.ReadFile(filepath.Join(s.contentDir, ".sync-state.json.bak")); err == nil {
		var backup syncLedger
		if json.Unmarshal(data, &backup) != nil || backup.Pending != nil || len(backup.InFlight) != 0 {
			return 0
		}
		mark(&backup)
	} else if !os.IsNotExist(err) {
		return 0
	}
	entries, err := os.ReadDir(filepath.Join(s.contentDir, ".sync-blobs"))
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !validHash(entry.Name()) || keep[entry.Name()] {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(s.contentDir, ".sync-blobs", entry.Name())) == nil {
			removed++
		}
	}
	return removed
}
