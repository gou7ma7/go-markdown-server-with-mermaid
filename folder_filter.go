package main

import (
	_ "embed"
	"os"
	"strings"
)

//go:embed config/folder-filter-default.txt
var defaultFolderFilter string

// folderFilter controls directory entries in navigation, not filesystem access
// or sync eligibility. Image folders can be hidden while their assets still work.
type folderFilter struct {
	hidden map[string]struct{}
}

func configuredFolderFilter() folderFilter {
	value, configured := os.LookupEnv("FOLDER_FILTER")
	if !configured {
		value = defaultFolderFilter
	}
	return newFolderFilter(value)
}

func newFolderFilter(value string) folderFilter {
	filter := folderFilter{hidden: make(map[string]struct{})}
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			filter.hidden[name] = struct{}{}
		}
	}
	return filter
}

func (f folderFilter) hidesDirectory(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	_, hidden := f.hidden[name]
	return hidden
}
