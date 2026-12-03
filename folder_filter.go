package main

import "strings"

// folderFilter controls directory entries in navigation, not filesystem access
// or sync eligibility. Image folders can be hidden while their assets still work.
type folderFilter struct {
	additional map[string]struct{}
}

func newFolderFilter(extra string) folderFilter {
	filter := folderFilter{additional: make(map[string]struct{})}
	for _, name := range strings.Split(extra, ",") {
		if name = strings.TrimSpace(name); name != "" {
			filter.additional[name] = struct{}{}
		}
	}
	return filter
}

func (f folderFilter) hidesDirectory(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "js_backup", "images", "lost+found":
		return true
	}
	_, hidden := f.additional[name]
	return hidden
}
