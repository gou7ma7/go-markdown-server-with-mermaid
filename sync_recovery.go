package main

import (
	"errors"
	"net/http"
	"os"
)

func (s *Server) recoverSyncIntentsLocked() error {
	changed := false
	for operation, intent := range s.fileSync.InFlight {
		item := intent.Command.Item
		target, err := s.resolveContentPath(item.Path, false)
		if err != nil {
			return err
		}
		info, statErr := os.Stat(target)
		old := target
		if intent.Before.ID != "" {
			old, err = s.resolveContentPath(intent.Before.Path, false)
			if err != nil {
				return err
			}
		}
		complete := false
		if item.Deleted {
			_, err := os.Stat(old)
			complete = os.IsNotExist(err)
		} else if item.Kind == "directory" {
			complete = statErr == nil && info.IsDir()
		} else if statErr == nil {
			data, err := os.ReadFile(target)
			complete = err == nil && hashBytes(data) == item.Hash
		}
		// An old path reappearing during an interrupted rename is a new local change.
		// Leave both files for the scanner to record instead of deleting either one.
		if complete && !item.Deleted && old != target {
			if _, err := os.Stat(old); !os.IsNotExist(err) {
				complete = false
			}
		}
		if complete {
			if !item.Deleted {
				item.Signature = fileSignature(info)
				item.Modified = info.ModTime().UnixNano()
				if item.Kind == "directory" {
					item.Modified = 0
				}
			}
			s.commitSyncIntentLocked(intent.Command, intent.Before, item)
			if err := s.remapSyncTrashIdentityLocked(intent.Command); err != nil {
				s.fileSync.InFlight[operation] = intent
				return err
			}
		} else if intent.Before.ID != "" && !intent.Before.Deleted {
			if _, err := os.Stat(old); os.IsNotExist(err) {
				if intent.Before.Kind == "directory" {
					err = os.MkdirAll(old, 0755)
				} else {
					data, e := os.ReadFile(s.blobPath(intent.Before.Hash))
					if e != nil || hashBytes(data) != intent.Before.Hash {
						return errors.New("interrupted update snapshot unavailable")
					}
					err = atomicBytes(old, data, 0644)
				}
				if err != nil {
					return err
				}
			}
		}
		delete(s.fileSync.InFlight, operation)
		changed = true
	}
	if changed {
		return s.saveSyncLocked()
	}
	return nil
}
func apiOperation(r *http.Request, fileName string) string {
	if id := r.Header.Get("X-Operation-ID"); id != "" && len(id) <= 128 {
		return "api:" + r.Method + ":" + fileName + ":" + id
	}
	return ""
}
func (s *Server) replayDocumentOperation(w http.ResponseWriter, r *http.Request, fileName string, body []byte) bool {
	operation := apiOperation(r, fileName)
	if operation == "" {
		return false
	}
	revision, done := s.fileSync.Applied[operation]
	if !done {
		return false
	}
	if s.fileSync.Requests[operation] != hashBytes(body) {
		http.Error(w, "Operation ID reused with different content", 409)
		return true
	}
	if s.saveSyncLocked() != nil {
		http.Error(w, "Operation state unavailable", 503)
		return true
	}
	w.Header().Set("ETag", `"`+revision+`"`)
	writeDocumentAPIJSON(w, 200, map[string]string{"file": fileName, "message": "Operation already applied"})
	return true
}
func (s *Server) writeTrackedDocumentLocked(r *http.Request, fileName string, input, content []byte) error {
	item, exists := s.syncPathItem(fileName)
	expected := ""
	if exists {
		expected = item.Revision
	} else {
		id, err := randomID()
		if err != nil {
			return err
		}
		item.ID = id
	}
	revision, err := randomID()
	if err != nil {
		return err
	}
	item.Path = fileName
	item.Kind = "file"
	item.Hash = hashBytes(content)
	item.Size = int64(len(content))
	item.Deleted = false
	item.Revision = revision
	item.Updated = utcNow()
	if err := s.cacheSyncBlob(content); err != nil {
		return err
	}
	operation := apiOperation(r, fileName)
	if operation == "" {
		id, err := randomID()
		if err != nil {
			return err
		}
		operation = "api:" + id
	}
	_, err = s.applySyncLocked(syncApply{Operation: operation, Expected: expected, Item: item, RequestHash: hashBytes(input)})
	return err
}
