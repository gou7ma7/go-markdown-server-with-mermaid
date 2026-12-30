package main

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"
)

func parseSyncRetryAfter(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 && seconds <= 366*24*60*60 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date
	}
	return time.Time{}
}

// An unset window preserves the always-online behavior of other deployments.
func syncNextAvailability(now time.Time) (time.Time, error) {
	open, close := os.Getenv("SYNC_REMOTE_OPEN"), os.Getenv("SYNC_REMOTE_CLOSE")
	if open == "" && close == "" {
		return now, nil
	}
	start, err := time.Parse("15:04", open)
	if err != nil {
		return time.Time{}, errors.New("SYNC_REMOTE_OPEN needs HH:MM")
	}
	end, err := time.Parse("15:04", close)
	if err != nil || open == close {
		return time.Time{}, errors.New("SYNC_REMOTE_CLOSE needs a different HH:MM")
	}
	zone := os.Getenv("SYNC_REMOTE_TIMEZONE")
	if zone == "" {
		zone = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return time.Time{}, errors.New("SYNC_REMOTE_TIMEZONE is invalid")
	}
	wait := time.Duration(0)
	if value := os.Getenv("SYNC_REMOTE_READY_DELAY"); value != "" {
		wait, err = time.ParseDuration(value)
		if err != nil || wait < 0 {
			return time.Time{}, errors.New("SYNC_REMOTE_READY_DELAY needs a nonnegative duration")
		}
	}
	minutes := end.Hour()*60 + end.Minute() - start.Hour()*60 - start.Minute()
	if minutes <= 0 {
		minutes += 24 * 60
	}
	if wait >= time.Duration(minutes)*time.Minute {
		return time.Time{}, errors.New("startup delay exceeds remote online window")
	}
	local := now.In(loc)
	var next time.Time
	for offset := -1; offset <= 2; offset++ {
		begins := time.Date(local.Year(), local.Month(), local.Day()+offset, start.Hour(), start.Minute(), 0, 0, loc)
		ends := time.Date(local.Year(), local.Month(), local.Day()+offset, end.Hour(), end.Minute(), 0, 0, loc)
		if !ends.After(begins) {
			ends = ends.AddDate(0, 0, 1)
		}
		ready := begins.Add(wait)
		if !now.Before(ready) && now.Before(ends) {
			return now, nil
		}
		if ready.After(now) && (next.IsZero() || ready.Before(next)) {
			next = ready
		}
	}
	return next, nil
}

func syncScheduleDue(state *syncLedger, now time.Time) (bool, string) {
	if state == nil || !state.Enabled || state.Role != "nas" || state.Schedule == "" {
		return false, ""
	}
	loc, err := time.LoadLocation(state.Timezone)
	if err != nil {
		return false, ""
	}
	if _, err := time.Parse("15:04", state.Schedule); err != nil {
		return false, ""
	}
	retry, err := time.Parse(time.RFC3339Nano, state.RetryNotBefore)
	if err == nil && retry.After(now) {
		return false, ""
	}
	ready, err := syncNextAvailability(now)
	if err != nil || ready.After(now) {
		return false, ""
	}
	local := now.In(loc)
	day := local.Format("2006-01-02")
	if local.Format("15:04") >= state.Schedule && state.LastNight != day {
		return true, day
	}
	// Preview failures never authorize a background publishing retry.
	retryAllowed := state.RetrySync || state.NightAttemptDay != "" || state.Pending != nil
	if err == nil && !retry.IsZero() && retryAllowed {
		return true, ""
	}
	return false, ""
}

func syncMorningDue(state *syncLedger, now time.Time) (bool, string) {
	if state == nil || state.Role != "nas" || state.MorningSchedule == "" {
		return false, ""
	}
	loc, err := time.LoadLocation(state.Timezone)
	if err != nil {
		return false, ""
	}
	if _, err := time.Parse("15:04", state.MorningSchedule); err != nil {
		return false, ""
	}
	local := now.In(loc)
	day := local.Format("2006-01-02")
	if local.Format("15:04") >= state.MorningSchedule && state.LastMorning != day {
		return true, day
	}
	return false, ""
}

func (s *Server) recordSyncFailure(err error, batch *syncBatch) {
	now := time.Now()
	retry := now.Add(5 * time.Minute)
	status := "failed"
	enforced := false
	var remote syncHTTPError
	if errors.As(err, &remote) {
		if remote.RetryAt.After(now) {
			retry = remote.RetryAt
			enforced = true
		}
		if remote.Scheduled {
			status = "deferred"
			enforced = true
		}
	}
	if ready, e := syncNextAvailability(retry); e == nil && ready.After(retry) {
		retry = ready
		status = "deferred"
		enforced = true
	}
	s.apiWriteMu.Lock()
	if s.fileSync == nil {
		s.apiWriteMu.Unlock()
		return
	}
	s.fileSync.RetryEnforced = enforced
	s.fileSync.RetryNotBefore = retry.UTC().Format(time.RFC3339Nano)
	s.fileSync.LastJob.NextRetry = s.fileSync.RetryNotBefore
	s.apiWriteMu.Unlock()
	s.finishSyncJob(status, err.Error(), batch)
}
