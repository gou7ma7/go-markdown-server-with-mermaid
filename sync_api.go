package main

import (
	"bytes"
	"encoding/json"
	"errors"
	stdhtml "html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type syncManifest struct {
	Protocol int        `json:"protocol"`
	Node     string     `json:"node"`
	Role     string     `json:"role"`
	Cursor   int64      `json:"cursor"`
	Items    []syncItem `json:"items"`
}
type syncApply struct {
	RequestHash string   `json:"requestHash,omitempty"`
	Operation   string   `json:"operation"`
	Expected    string   `json:"expectedRevision"`
	OldID       string   `json:"oldId,omitempty"`
	Item        syncItem `json:"item"`
}
type syncAck struct {
	Batch string     `json:"batch"`
	Peer  string     `json:"peer"`
	Items []syncItem `json:"items"`
}

func syncJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func readSyncJSON(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(&struct{}{}) != io.EOF {
		syncJSON(w, 400, map[string]string{"error": "invalid request"})
		return false
	}
	return true
}
func (s *Server) handleSyncAPI(w http.ResponseWriter, r *http.Request) {
	if s.apiWriteToken == "" || !s.authorizeWriteAPI(r) {
		syncJSON(w, 401, map[string]string{"error": "machine authentication required"})
		return
	}
	route := strings.TrimPrefix(r.URL.Path, "/api/v1/sync/")
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	if err := s.loadSyncLocked(); err != nil {
		syncJSON(w, 503, map[string]string{"error": "document storage/state unavailable"})
		return
	}
	if r.Method == "GET" && (route == "info" || route == "manifest") {
		if route == "manifest" && s.fileSync.Cursor == 0 {
			if err := s.refreshSyncLocked(); err != nil {
				syncJSON(w, 503, map[string]string{"error": "scan failed"})
				return
			}
		}
		syncJSON(w, 200, s.syncManifestLocked())
		return
	}
	if strings.HasPrefix(route, "blobs/") {
		s.handleSyncBlob(w, r, strings.TrimPrefix(route, "blobs/"))
		return
	}
	if r.Method == "POST" && route == "apply" {
		var cmd syncApply
		if !readSyncJSON(w, r, &cmd) {
			return
		}
		item, err := s.applySyncLocked(cmd)
		if err != nil {
			status := 409
			message := err.Error()
			if strings.Contains(message, "failed") || strings.Contains(message, "unavailable") || strings.Contains(message, "state") || strings.Contains(message, "scan") {
				status = 503
			}
			syncJSON(w, status, map[string]string{"error": message})
			return
		}
		syncJSON(w, 200, item)
		return
	}
	if r.Method == "POST" && route == "ack" {
		var ack syncAck
		if !readSyncJSON(w, r, &ack) {
			return
		}
		if !validSyncID(ack.Peer) || ack.Peer == s.fileSync.Node || !validSyncID(ack.Batch) {
			syncJSON(w, 400, map[string]string{"error": "invalid peer or batch"})
			return
		}
		for _, item := range ack.Items {
			if !validSyncID(item.ID) || !validSyncID(item.Revision) {
				syncJSON(w, 400, map[string]string{"error": "invalid acknowledged revision"})
				return
			}
		}
		if prior, exists := s.fileSync.Acks[ack.Batch]; exists {
			a, _ := json.Marshal(prior)
			b, _ := json.Marshal(ack)
			if !bytes.Equal(a, b) {
				syncJSON(w, 409, map[string]string{"error": "batch acknowledgment differs from prior retry"})
				return
			}
		}
		if s.fileSync.Peers[ack.Peer] == nil {
			s.fileSync.Peers[ack.Peer] = map[string]syncItem{}
		}
		if _, done := s.fileSync.Applied["ack:"+ack.Batch]; !done {
			for _, item := range ack.Items {
				s.fileSync.Peers[ack.Peer][item.ID] = item
			}
			s.fileSync.Applied["ack:"+ack.Batch] = "done"
			s.fileSync.Acks[ack.Batch] = ack
			if err := s.saveSyncLocked(); err != nil {
				syncJSON(w, 503, map[string]string{"error": "state save failed"})
				return
			}
		}
		if err := s.saveSyncLocked(); err != nil {
			syncJSON(w, 503, map[string]string{"error": "acknowledgment is not durable"})
			return
		}
		syncJSON(w, 200, map[string]bool{"acknowledged": true})
		return
	}
	if r.Method == "POST" && route == "cleanup" {
		var ack syncAck
		if !readSyncJSON(w, r, &ack) {
			return
		}
		prior, exists := s.fileSync.Acks[ack.Batch]
		if s.fileSync.Applied["ack:"+ack.Batch] != "done" || !exists || prior.Peer != ack.Peer {
			syncJSON(w, 409, map[string]string{"error": "batch has not been acknowledged"})
			return
		}
		versions := map[string]string{}
		if err := s.saveSyncLocked(); err != nil {
			syncJSON(w, 503, map[string]string{"error": "acknowledgment is not durable"})
			return
		}
		for _, item := range ack.Items {
			for _, confirmed := range prior.Items {
				if item.ID == confirmed.ID && item.Revision == confirmed.Revision {
					versions[item.ID] = item.Revision
				}
			}
		}
		count := s.cleanupSyncTrashLocked(versions)
		collected := s.pruneSyncBlobsLocked(time.Now().Add(-7 * 24 * time.Hour))
		syncJSON(w, 200, map[string]int{"removed": count, "snapshotsRemoved": collected})
		return
	}
	syncJSON(w, 405, map[string]string{"error": "unsupported sync method"})
}
func (s *Server) handleSyncBlob(w http.ResponseWriter, r *http.Request, hash string) {
	if !validHash(hash) {
		syncJSON(w, 400, map[string]string{"error": "invalid hash"})
		return
	}
	complete := s.blobPath(hash)
	if info, err := os.Lstat(complete); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		syncJSON(w, 503, map[string]string{"error": "blob storage unavailable"})
		return
	}
	if r.Method == "GET" {
		file, err := os.Open(complete)
		if err != nil {
			syncJSON(w, 404, map[string]string{"error": "blob unavailable"})
			return
		}
		defer file.Close()
		info, _ := file.Stat()
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		limit, _ := strconv.ParseInt(r.URL.Query().Get("limit"), 10, 64)
		if limit <= 0 || limit > 1<<20 {
			limit = 1 << 20
		}
		if offset < 0 || offset > info.Size() {
			syncJSON(w, 400, map[string]string{"error": "invalid offset"})
			return
		}
		_, _ = file.Seek(offset, io.SeekStart)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Blob-Size", strconv.FormatInt(info.Size(), 10))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.CopyN(w, file, limit)
		return
	}
	if r.Method != "PUT" {
		syncJSON(w, 405, map[string]string{"error": "unsupported blob method"})
		return
	}
	size, err := strconv.ParseInt(r.URL.Query().Get("size"), 10, 64)
	offset, e := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || e != nil || size < 0 || size > maxUploadFile || offset < 0 || offset > size {
		syncJSON(w, 400, map[string]string{"error": "invalid blob size/offset"})
		return
	}
	if _, err := os.Stat(complete); err == nil {
		syncJSON(w, 200, map[string]int64{"received": size})
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || offset+int64(len(data)) > size {
		syncJSON(w, 400, map[string]string{"error": "invalid chunk"})
		return
	}
	folder := filepath.Join(s.contentDir, ".sync-incoming")
	if err := os.MkdirAll(folder, 0700); err != nil {
		syncJSON(w, 500, map[string]string{"error": "staging unavailable"})
		return
	}
	if info, err := os.Lstat(filepath.Join(folder, hash)); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		syncJSON(w, 503, map[string]string{"error": "staging unavailable"})
		return
	}
	file, err := os.OpenFile(filepath.Join(folder, hash), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		syncJSON(w, 500, map[string]string{"error": "staging unavailable"})
		return
	}
	defer file.Close()
	info, _ := file.Stat()
	if offset > info.Size() {
		syncJSON(w, 409, map[string]int64{"received": info.Size()})
		return
	}
	if offset < info.Size() {
		overlap := info.Size() - offset
		if overlap > int64(len(data)) {
			overlap = int64(len(data))
		}
		old := make([]byte, int(overlap))
		_, err := file.ReadAt(old, offset)
		if err != nil || !bytes.Equal(old, data[:int(overlap)]) {
			syncJSON(w, 409, map[string]string{"error": "chunk differs from prior retry"})
			return
		}
	}
	if _, err := file.WriteAt(data, offset); err != nil {
		syncJSON(w, 500, map[string]string{"error": "chunk write failed"})
		return
	}
	_ = file.Sync()
	received := offset + int64(len(data))
	if info.Size() > received {
		received = info.Size()
	}
	if received == size {
		all, err := os.ReadFile(filepath.Join(folder, hash))
		if err != nil || hashBytes(all) != hash {
			syncJSON(w, 400, map[string]string{"error": "blob checksum differs"})
			return
		}
		if err := s.cacheSyncBlob(all); err != nil {
			syncJSON(w, 500, map[string]string{"error": "blob commit failed"})
			return
		}
		_ = os.Remove(filepath.Join(folder, hash))
	}
	syncJSON(w, 200, map[string]int64{"received": received})
}
func sameSyncValue(a, b syncItem) bool {
	return a.Path == b.Path && a.Kind == b.Kind && a.Hash == b.Hash && a.Deleted == b.Deleted
}
func (s *Server) applySyncLocked(cmd syncApply) (syncItem, error) {
	if cmd.Operation == "" || len(cmd.Operation) > 180 || !validSyncID(cmd.Item.ID) || !validSyncID(cmd.Item.Revision) || (cmd.Expected != "" && !validSyncID(cmd.Expected)) || (cmd.OldID != "" && !validSyncID(cmd.OldID)) {
		return syncItem{}, errors.New("invalid operation identity")
	}
	if cmd.Item.Kind != "directory" && cmd.Item.Kind != "file" {
		return syncItem{}, errors.New("invalid item kind")
	}
	if cmd.RequestHash == "" {
		data, _ := json.Marshal(cmd)
		cmd.RequestHash = hashBytes(data)
	}
	if !validHash(cmd.RequestHash) {
		return syncItem{}, errors.New("invalid request hash")
	}
	if err := s.refreshSyncLocked(); err != nil {
		return syncItem{}, err
	}
	if previous, ok := s.fileSync.Applied[cmd.Operation]; ok {
		if hash, exists := s.fileSync.Requests[cmd.Operation]; exists && hash != cmd.RequestHash {
			return syncItem{}, errors.New("operation ID reused with a different request")
		}
		if err := s.saveSyncLocked(); err != nil {
			return syncItem{}, err
		}
		return syncItem{ID: cmd.Item.ID, Revision: previous}, nil
	}
	item := cmd.Item
	current, exists := s.fileSync.Items[item.ID]
	if cmd.OldID != "" {
		current, exists = s.fileSync.Items[cmd.OldID]
	}
	if (exists && current.Revision != cmd.Expected) || (!exists && cmd.Expected != "") {
		return syncItem{}, errors.New("revision changed; preserve conflict")
	}
	target, err := s.resolveContentPath(item.Path, false)
	if err != nil {
		return syncItem{}, errors.New("invalid document path")
	}
	for id, other := range s.fileSync.Items {
		if !other.Deleted && other.Path == item.Path && id != item.ID && id != cmd.OldID && !(item.Kind == "directory" && other.Kind == "directory") {
			return syncItem{}, errors.New("path belongs to another document")
		}
	}
	if cmd.OldID != "" && (!exists || !sameSyncValue(current, item)) {
		return syncItem{}, errors.New("only identical initial copies may share an ID")
	}
	var data []byte
	if !item.Deleted && item.Kind == "file" {
		if !supportedFile(item.Path) || !validHash(item.Hash) {
			return syncItem{}, errors.New("unsupported file")
		}
		data, err = os.ReadFile(s.blobPath(item.Hash))
		if err != nil || hashBytes(data) != item.Hash {
			return syncItem{}, errors.New("required resource has not been staged")
		}
		if int64(len(data)) != item.Size || item.Size > maxUploadFile {
			return syncItem{}, errors.New("invalid resource size")
		}
		if kind := imageType(item.Path); kind != "" {
			if http.DetectContentType(data) != kind {
				return syncItem{}, errors.New("invalid image")
			}
		} else if !utf8.Valid(data) {
			return syncItem{}, errors.New("text is not UTF-8")
		}
	}
	if item.Deleted && exists && !current.Deleted && imageType(current.Path) != "" && s.imageReferencedLocked(current.Path) {
		return syncItem{}, errors.New("image remains referenced by another article")
	}
	if exists && !current.Deleted && current.Kind == "directory" && (item.Deleted || current.Path != item.Path) {
		old, err := s.resolveContentPath(current.Path, false)
		if err != nil {
			return syncItem{}, err
		}
		entries, err := os.ReadDir(old)
		if err != nil {
			return syncItem{}, errors.New("folder scan failed")
		}
		if len(entries) != 0 {
			return syncItem{}, errors.New("folder contains changes outside this batch; preserve conflict")
		}
	}
	// Persist intent before moving the old file. Recovery can finish or restore it.
	s.fileSync.InFlight[cmd.Operation] = syncIntent{Command: cmd, Before: current}
	if err := s.saveSyncLocked(); err != nil {
		delete(s.fileSync.InFlight, cmd.Operation)
		return syncItem{}, err
	}
	if item.Deleted {
		if exists && !current.Deleted {
			record, err := s.moveToTrash(current.Path)
			if err != nil {
				return syncItem{}, errors.New("trash move failed")
			}
			record.SyncVersions = map[string]string{item.ID: item.Revision}
			recordData, _ := json.Marshal(record)
			if err := atomicBytes(filepath.Join(s.contentDir, ".trash", record.ID, "record.json"), recordData, 0600); err != nil {
				return syncItem{}, errors.New("trash state save failed")
			}
		}
	} else if item.Kind == "directory" {
		if err := os.MkdirAll(target, 0755); err != nil {
			return syncItem{}, errors.New("folder creation failed")
		}
		if exists && !current.Deleted && current.Path != item.Path {
			old, _ := s.resolveContentPath(current.Path, false)
			if err := os.Remove(old); err != nil {
				return syncItem{}, errors.New("folder rename failed")
			}
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return syncItem{}, errors.New("parent folder unavailable")
		}
		if exists && !current.Deleted && !sameSyncValue(current, item) {
			record, err := s.moveToTrash(current.Path)
			if err != nil {
				return syncItem{}, errors.New("trash move failed")
			}
			record.Reason = "replace"
			record.SyncVersions = map[string]string{item.ID: item.Revision}
			recordData, _ := json.Marshal(record)
			if err := atomicBytes(filepath.Join(s.contentDir, ".trash", record.ID, "record.json"), recordData, 0600); err != nil {
				return syncItem{}, errors.New("trash state save failed")
			}
		}
		if err := atomicBytes(target, data, 0644); err != nil {
			return syncItem{}, errors.New("atomic file update failed")
		}
	}
	if !item.Deleted {
		if info, err := os.Stat(target); err == nil {
			item.Signature = fileSignature(info)
			item.Modified = info.ModTime().UnixNano()
			if info.IsDir() {
				item.Modified = 0
			}
		}
	}
	s.commitSyncIntentLocked(cmd, current, item)
	if err := s.remapSyncTrashIdentityLocked(cmd); err != nil {
		s.fileSync.InFlight[cmd.Operation] = syncIntent{Command: cmd, Before: current}
		return syncItem{}, err
	}
	if err := s.saveSyncLocked(); err != nil {
		return syncItem{}, err
	}
	return item, nil
}

// Initial identity adoption also associates the exact current trash revision.
// Older or unrelated trash versions remain untouched.
func (s *Server) remapSyncTrashIdentityLocked(cmd syncApply) error {
	if cmd.OldID == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.New("trash state unavailable")
	}
	for _, entry := range entries {
		record, err := s.readTrashRecord(entry.Name())
		if err != nil {
			continue
		}
		if record.SyncVersions[cmd.OldID] != cmd.Expected {
			continue
		}
		delete(record.SyncVersions, cmd.OldID)
		record.SyncVersions[cmd.Item.ID] = cmd.Item.Revision
		data, _ := json.Marshal(record)
		if err := atomicBytes(filepath.Join(s.contentDir, ".trash", record.ID, "record.json"), data, 0600); err != nil {
			return errors.New("trash identity state save failed")
		}
	}
	return nil
}
func (s *Server) commitSyncIntentLocked(cmd syncApply, before, item syncItem) {
	if cmd.OldID != "" {
		delete(s.fileSync.Items, cmd.OldID)
	}
	if item.Kind == "directory" && !item.Deleted {
		for id, other := range s.fileSync.Items {
			if id != item.ID && !other.Deleted && other.Kind == "directory" && other.Path == item.Path {
				delete(s.fileSync.Items, id)
			}
		}
	}
	s.fileSync.Items[item.ID] = item
	s.fileSync.Cursor++
	s.fileSync.Applied[cmd.Operation] = item.Revision
	s.fileSync.Requests[cmd.Operation] = cmd.RequestHash
	delete(s.fileSync.InFlight, cmd.Operation)
}
func (s *Server) cleanupSyncTrashLocked(versions map[string]string) int {
	records, _ := os.ReadDir(filepath.Join(s.contentDir, ".trash"))
	count := 0
	for _, entry := range records {
		record, err := s.readTrashRecord(entry.Name())
		if err != nil || len(record.SyncVersions) == 0 {
			continue
		}
		safe := true
		for id, rev := range record.SyncVersions {
			item, ok := s.fileSync.Items[id]
			if !ok || item.Revision != rev || versions[id] != rev {
				safe = false
				break
			}
		}
		if safe {
			if os.RemoveAll(filepath.Join(s.contentDir, ".trash", record.ID)) == nil {
				count++
			}
		}
	}
	return count
}
func (s *Server) imageReferencedLocked(resourcePath string) bool {
	for _, item := range s.fileSync.Items {
		if item.Deleted || !strings.EqualFold(filepath.Ext(item.Path), ".md") {
			continue
		}
		data, _ := os.ReadFile(s.blobPath(item.Hash))
		text := s.markdownToHTML(data)
		for _, parts := range imageSourcePattern.FindAllStringSubmatch(text, -1) {
			u, err := url.Parse(stdhtml.UnescapeString(parts[3]))
			if err != nil || u.Scheme != "" || u.Host != "" {
				continue
			}
			resolved := u.Path
			if strings.HasPrefix(resolved, "/raw/") {
				resolved = strings.TrimPrefix(resolved, "/raw/")
			} else if strings.HasPrefix(resolved, "/") {
				resolved = strings.TrimPrefix(resolved, "/")
			} else {
				resolved = path.Join(path.Dir(item.Path), resolved)
			}
			if path.Clean(resolved) == resourcePath {
				return true
			}
		}
	}
	return false
}
