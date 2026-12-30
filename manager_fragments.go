package main

import (
	"bytes"
	_ "embed"
	"html/template"
)

//go:embed web/file-manager-fragments.html
var managerFragments string

func renderManagerFragment(name string, data interface{}) (template.HTML, error) {
	t, err := template.New("manager-fragments").Parse(managerFragments)
	if err != nil {
		return "", err
	}
	var output bytes.Buffer
	if err := t.ExecuteTemplate(&output, name, data); err != nil {
		return "", err
	}
	return template.HTML(output.String()), nil
}

type syncPageView struct {
	Role, Status, Message, NextRetry, LastSuccess, NextRun, CSRF, Schedule, Timezone string
	MorningSchedule                                                                  string
	PendingCount, ConflictCount, PeriodicMinutes                                     int
	Enabled, Queued, CanSchedule                                                     bool
	Preview                                                                          []syncPreviewView
	ConflictPaths                                                                    []string
}

type syncPreviewView struct{ Direction, Operation, Path string }
