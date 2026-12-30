package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

type syncItem struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Revision  string `json:"revision"`
	Hash      string `json:"hash,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Deleted   bool   `json:"deleted"`
	Updated   string `json:"updatedUtc"`
	Signature string `json:"signature,omitempty"`
	Modified  int64  `json:"modified,omitempty"`
}
type syncJob struct {
	ID            string       `json:"id,omitempty"`
	Status        string       `json:"status"`
	Started       string       `json:"startedUtc,omitempty"`
	Finished      string       `json:"finishedUtc,omitempty"`
	Message       string       `json:"message,omitempty"`
	Changed       int          `json:"changed"`
	Conflicts     []string     `json:"conflicts,omitempty"`
	Preview       []syncAction `json:"preview,omitempty"`
	ConflictPaths []string     `json:"conflictPaths,omitempty"`
	NextRetry     string       `json:"nextRetryUtc,omitempty"`
}
type syncLedger struct {
	LocalSyncRequested uint64                         `json:"localSyncRequested,omitempty"`
	LocalSyncCompleted uint64                         `json:"localSyncCompleted,omitempty"`
	LastPeriodic       string                         `json:"lastPeriodicUtc,omitempty"`
	PeriodicMinutes    *int                           `json:"periodicMinutes,omitempty"`
	InFlight           map[string]syncIntent          `json:"inFlight,omitempty"`
	Requests           map[string]string              `json:"requestHashes,omitempty"`
	Schema             int                            `json:"schema"`
	Node               string                         `json:"node"`
	Role               string                         `json:"role"`
	Storage            string                         `json:"storage"`
	Cursor             int64                          `json:"cursor"`
	Items              map[string]syncItem            `json:"items"`
	Applied            map[string]string              `json:"appliedOperations"`
	Acks               map[string]syncAck             `json:"acknowledgedBatches"`
	Peers              map[string]map[string]syncItem `json:"peers"`
	Schedule           string                         `json:"nightTime,omitempty"`
	MorningSchedule    string                         `json:"morningTime,omitempty"`
	LastMorning        string                         `json:"lastMorning,omitempty"`
	MorningAttemptDay  string                         `json:"morningAttemptDay,omitempty"`
	Timezone           string                         `json:"timezone"`
	Enabled            bool                           `json:"nightEnabled"`
	LastNight          string                         `json:"lastNight,omitempty"`
	NightAttemptDay    string                         `json:"nightAttemptDay,omitempty"`
	RetryNotBefore     string                         `json:"retryNotBeforeUtc,omitempty"`
	RetrySync          bool                           `json:"retrySync,omitempty"`
	RetryEnforced      bool                           `json:"retryEnforced,omitempty"`
	LastJob            syncJob                        `json:"lastJob"`
	LastSuccess        string                         `json:"lastSuccessUtc,omitempty"`
	Pending            *syncBatch                     `json:"pendingBatch,omitempty"`
}
type syncIntent struct {
	Command syncApply `json:"command"`
	Before  syncItem  `json:"before"`
}

func (state syncLedger) PendingActions() []syncAction {
	if state.Pending == nil {
		return nil
	}
	return state.Pending.Actions
}

func readerLocation() *time.Location {
	zone := os.Getenv("READER_TIMEZONE")
	if zone == "" {
		zone = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.UTC
	}
	return loc
}
func syncRole() string {
	if os.Getenv("SYNC_ROLE") == "aws" {
		return "aws"
	}
	return "nas"
}
func utcNow() string               { return time.Now().UTC().Format(time.RFC3339Nano) }
func hashBytes(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func validHash(hash string) bool {
	_, err := hex.DecodeString(hash)
	return err == nil && len(hash) == 64
}
func validSyncID(id string) bool { _, err := hex.DecodeString(id); return err == nil && len(id) == 48 }
func fileSignature(info os.FileInfo) string {
	value := reflect.ValueOf(info.Sys())
	if value.IsValid() && value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if !value.IsValid() || value.Kind() != reflect.Struct {
		return ""
	}
	dev, ino := value.FieldByName("Dev"), value.FieldByName("Ino")
	if dev.IsValid() && ino.IsValid() && dev.CanUint() && ino.CanUint() {
		return fmt.Sprintf("%d:%d", dev.Uint(), ino.Uint())
	}
	return ""
}
func atomicBytes(filename string, data []byte, mode os.FileMode) error {
	temp, err := os.CreateTemp(filepath.Dir(filename), ".sync-write-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if err = temp.Chmod(mode); err == nil {
		_, err = temp.Write(data)
	}
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(name, filename); err != nil {
		return err
	}
	// Make the rename durable on Linux, including metadata and operation receipts.
	if dir, err := os.Open(filepath.Dir(filename)); err == nil {
		defer dir.Close()
		_ = dir.Sync()
	}
	return nil
}
func (s *Server) loadSyncLocked() error {
	for _, name := range []string{".sync-root-id", ".sync-state.json", ".sync-state.json.bak", ".sync-blobs", ".sync-incoming", ".sync-conflicts", ".trash"} {
		if info, err := os.Lstat(filepath.Join(s.contentDir, name)); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("sync storage contains a symbolic link")
		}
	}
	marker := filepath.Join(s.contentDir, ".sync-root-id")
	expected := os.Getenv("SYNC_STORAGE_ID")
	data, err := os.ReadFile(marker)
	createdMarker := false
	if os.IsNotExist(err) && expected == "" {
		id, e := randomID()
		if e != nil {
			return e
		}
		if e = atomicBytes(marker, []byte(id), 0600); e != nil {
			return e
		}
		data = []byte(id)
		err = nil
		createdMarker = true
	}
	if err != nil || len(data) != 48 || (expected != "" && string(data) != expected) {
		return errors.New("document mount identity is unavailable")
	}
	if s.fileSync != nil {
		if s.fileSync.Storage != string(data) {
			return errors.New("document mount changed")
		}
		return nil
	}
	filename := filepath.Join(s.contentDir, ".sync-state.json")
	var state syncLedger
	stateData, readErr := os.ReadFile(filename)
	primaryPresent := readErr == nil
	if readErr != nil || json.Unmarshal(stateData, &state) != nil {
		backup, e := os.ReadFile(filename + ".bak")
		if e == nil {
			readErr = json.Unmarshal(backup, &state)
		} else if primaryPresent {
			return errors.New("sync state is damaged and backup is unavailable")
		} else {
			readErr = e
		}
	}
	if os.IsNotExist(readErr) {
		if !createdMarker && os.Getenv("SYNC_INIT_ONLY") != "1" {
			return errors.New("existing volume lost its sync state; restore backup before syncing")
		}
		id, e := randomID()
		if e != nil {
			return e
		}
		state = syncLedger{Schema: 1, Node: id, Role: syncRole(), Storage: string(data), Items: map[string]syncItem{}, Applied: map[string]string{}, Peers: map[string]map[string]syncItem{}, Timezone: "Asia/Shanghai"}
	}
	if readErr != nil && !os.IsNotExist(readErr) {
		return errors.New("sync state is damaged")
	}
	if state.Schema != 1 || state.Storage != string(data) || state.Role != syncRole() {
		return errors.New("sync state belongs to another replica or volume")
	}
	if _, err := effectiveSyncInterval(&state); err != nil {
		return err
	}
	if state.MorningSchedule != "" {
		if _, err := time.Parse("15:04", state.MorningSchedule); err != nil {
			return errors.New("morning sync time is invalid")
		}
	}
	if state.Items == nil {
		state.Items = map[string]syncItem{}
	}
	if state.Applied == nil {
		state.Applied = map[string]string{}
	}
	if state.Peers == nil {
		state.Peers = map[string]map[string]syncItem{}
	}
	if state.Acks == nil {
		state.Acks = map[string]syncAck{}
	}
	s.fileSync = &state
	if state.InFlight == nil {
		state.InFlight = map[string]syncIntent{}
	}
	if state.Requests == nil {
		state.Requests = map[string]string{}
	}
	return nil
}
func (s *Server) saveSyncLocked() error {
	state := s.fileSync
	if state == nil {
		return errors.New("state unavailable")
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	filename := filepath.Join(s.contentDir, ".sync-state.json")
	if old, err := os.ReadFile(filename); err == nil && json.Valid(old) {
		if err := atomicBytes(filename+".bak", old, 0600); err != nil {
			return err
		}
	}
	return atomicBytes(filename, data, 0600)
}
func (s *Server) blobPath(hash string) string {
	return filepath.Join(s.contentDir, ".sync-blobs", hash)
}
func (s *Server) cacheSyncBlob(data []byte) error {
	hash := hashBytes(data)
	folder := filepath.Join(s.contentDir, ".sync-blobs")
	if stat, err := os.Lstat(folder); err == nil && (!stat.IsDir() || stat.Mode()&os.ModeSymlink != 0) {
		return errors.New("blob folder unavailable")
	}
	if err := os.MkdirAll(folder, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(s.blobPath(hash)); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("blob storage unavailable")
		}
		return nil
	}
	return atomicBytes(s.blobPath(hash), data, 0600)
}
func (s *Server) refreshSyncLocked() error {
	if err := s.loadSyncLocked(); err != nil {
		return err
	}
	if err := s.recoverSyncIntentsLocked(); err != nil {
		return err
	}
	current := map[string]syncItem{}
	err := filepath.WalkDir(s.contentDir, func(filename string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if filename == s.contentDir {
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		relative, e := filepath.Rel(s.contentDir, filename)
		if e != nil {
			return e
		}
		relative = filepath.ToSlash(relative)
		if _, e := cleanContentPath(relative, false); e != nil {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.IsDir() && !supportedFile(filename) {
			return nil
		}
		info, e := entry.Info()
		if e != nil {
			return e
		}
		item := syncItem{Path: relative, Kind: "file", Size: info.Size(), Signature: fileSignature(info), Modified: info.ModTime().UnixNano()}
		if entry.IsDir() {
			item.Kind = "directory"
			item.Size = 0
			item.Modified = 0
		} else {
			data, e := os.ReadFile(filename)
			if e != nil {
				return e
			}
			after, e := os.Stat(filename)
			if e != nil || after.Size() != info.Size() || after.ModTime() != info.ModTime() {
				return errors.New("file is still changing; retry refresh")
			}
			item.Hash = hashBytes(data)
			if e = s.cacheSyncBlob(data); e != nil {
				return e
			}
		}
		current[relative] = item
		return nil
	})
	if err != nil {
		return errors.New("scan did not complete; no deletion applied")
	}
	old := s.fileSync.Items
	next := make(map[string]syncItem, len(old)+len(current))
	used := map[string]bool{}
	changed := false
	for path, item := range current {
		var previous syncItem
		found := false
		for id, p := range old {
			if p.Path == path {
				previous = p
				found = true
				used[id] = true
				break
			}
		}
		if !found && item.Signature != "" {
			var candidates []syncItem
			for id, p := range old {
				if !p.Deleted && !used[id] && p.Signature == item.Signature {
					if _, exists := current[p.Path]; !exists {
						candidates = append(candidates, p)
					}
				}
			}
			if len(candidates) == 1 {
				previous = candidates[0]
				found = true
				used[previous.ID] = true
			}
		}
		if found {
			item.ID = previous.ID
			item.Revision = previous.Revision
			item.Updated = previous.Updated
		} else {
			id, e := randomID()
			if e != nil {
				return e
			}
			item.ID = id
		}
		if !found || previous.Deleted || previous.Path != item.Path || previous.Hash != item.Hash || previous.Kind != item.Kind || (item.Kind != "directory" && (previous.Signature != item.Signature || previous.Modified != item.Modified)) {
			rev, e := randomID()
			if e != nil {
				return e
			}
			item.Revision = rev
			item.Updated = utcNow()
			changed = true
		}
		next[item.ID] = item
	}
	for id, item := range old {
		if _, ok := next[id]; ok {
			continue
		}
		if !item.Deleted {
			rev, e := randomID()
			if e != nil {
				return e
			}
			item.Deleted = true
			item.Revision = rev
			item.Updated = utcNow()
			changed = true
		}
		next[id] = item
	}
	s.fileSync.Items = next
	if changed {
		s.fileSync.Cursor++
	}
	if err := s.saveSyncLocked(); err != nil {
		return err
	}
	// Bind trash only after the corresponding revisions are durable.
	records, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	for _, entry := range records {
		record, e := s.readTrashRecord(entry.Name())
		if e != nil {
			continue
		}
		dirty := false
		for id, rev := range record.SyncVersions {
			if rev == "pending" {
				if item, ok := next[id]; ok {
					record.SyncVersions[id] = item.Revision
					dirty = true
				}
			}
		}
		if dirty {
			data, _ := json.Marshal(record)
			if e = atomicBytes(filepath.Join(s.contentDir, ".trash", record.ID, "record.json"), data, 0600); e != nil {
				return e
			}
		}
	}
	return s.saveSyncLocked()
}
func (s *Server) syncPathItem(path string) (syncItem, bool) {
	if s.fileSync != nil {
		for _, item := range s.fileSync.Items {
			if item.Path == path {
				return item, true
			}
		}
	}
	return syncItem{}, false
}
func (s *Server) setDocumentETag(w http.ResponseWriter, path string) {
	if item, ok := s.syncPathItem(path); ok && !item.Deleted {
		w.Header().Set("ETag", `"`+item.Revision+`"`)
	}
}
func (s *Server) checkDocumentCondition(w http.ResponseWriter, r *http.Request, path string) bool {
	item, ok := s.syncPathItem(path)
	exists := ok && !item.Deleted
	if r.Header.Get("If-None-Match") == "*" && exists {
		http.Error(w, "Document already exists", http.StatusPreconditionFailed)
		return false
	}
	if match := r.Header.Get("If-Match"); match != "" {
		if !exists || (match != "*" && strings.Trim(match, `"`) != item.Revision) {
			http.Error(w, "Document revision changed", http.StatusPreconditionFailed)
			return false
		}
	}
	return true
}
func (s *Server) markTrashReason(id, reason string) {
	record, err := s.readTrashRecord(id)
	if err == nil {
		record.Reason = reason
		data, _ := json.Marshal(record)
		_ = atomicBytes(filepath.Join(s.contentDir, ".trash", id, "record.json"), data, 0600)
	}
}
func (s *Server) syncManifestLocked() syncManifest {
	items := make([]syncItem, 0, len(s.fileSync.Items))
	for _, item := range s.fileSync.Items {
		item.Signature = ""
		item.Modified = 0
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return syncManifest{Protocol: 1, Node: s.fileSync.Node, Role: s.fileSync.Role, Cursor: s.fileSync.Cursor, Items: items}
}
