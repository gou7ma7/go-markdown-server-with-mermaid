package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"
)

var errSyncBusy = errors.New("已有同步任务在运行")

func syncInterval() (time.Duration, error) {
	value := os.Getenv("SYNC_INTERVAL")
	if value == "" || value == "0" {
		return 0, nil
	}
	interval, err := time.ParseDuration(value)
	if err != nil || interval < time.Minute || interval > 24*time.Hour {
		return 0, errors.New("SYNC_INTERVAL needs a duration between 1m and 24h")
	}
	return interval, nil
}

func effectiveSyncInterval(state *syncLedger) (time.Duration, error) {
	if state != nil && state.PeriodicMinutes != nil {
		minutes := *state.PeriodicMinutes
		if minutes < 0 || minutes > 24*60 {
			return 0, errors.New("周期对齐间隔须为 0 至 1440 分钟")
		}
		return time.Duration(minutes) * time.Minute, nil
	}
	return syncInterval()
}

func (s *Server) initializeSyncTriggersLocked(now time.Time) error {
	interval, err := effectiveSyncInterval(s.fileSync)
	if err != nil {
		return err
	}
	if s.fileSync != nil && s.fileSync.Role == "nas" && interval > 0 && s.fileSync.LastPeriodic == "" {
		s.fileSync.LastPeriodic = now.UTC().Format(time.RFC3339Nano)
		if err := s.saveSyncLocked(); err != nil {
			return err
		}
	}
	if s.fileSync != nil && s.fileSync.Role == "nas" && s.fileSync.LocalSyncRequested > s.fileSync.LocalSyncCompleted && os.Getenv("SYNC_AUTO_ON_WRITE") == "1" {
		select {
		case s.syncWake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *Server) queueLocalSyncLocked() error {
	if s.fileSync == nil || s.fileSync.Role != "nas" || os.Getenv("SYNC_AUTO_ON_WRITE") != "1" {
		return nil
	}
	s.fileSync.LocalSyncRequested++
	if err := s.saveSyncLocked(); err != nil {
		return err
	}
	select {
	case s.syncWake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Server) queueChangedSyncLocked(before int64) error {
	if s.fileSync != nil && s.fileSync.Cursor != before {
		return s.queueLocalSyncLocked()
	}
	return nil
}

func (s *Server) queueUploadSyncLocked(before int64, recorded bool) {
	if !recorded {
		if err := s.refreshSyncLocked(); err != nil {
			log.Print("Local upload saved; sync scan unavailable")
			return
		}
	}
	if err := s.queueChangedSyncLocked(before); err != nil {
		log.Print("Local upload saved; sync queue unavailable")
	}
}

func syncJobDue(state *syncLedger, now time.Time) (bool, string) {
	if state == nil || state.Role != "nas" {
		return false, ""
	}
	if retry, err := time.Parse(time.RFC3339Nano, state.RetryNotBefore); err == nil && retry.After(now) {
		return false, ""
	}
	ready, err := syncNextAvailability(now)
	if err != nil || ready.After(now) {
		return false, ""
	}
	night, day := syncScheduleDue(state, now)
	morning, _ := syncMorningDue(state, now)
	queued := os.Getenv("SYNC_AUTO_ON_WRITE") == "1" && state.LocalSyncRequested > state.LocalSyncCompleted
	interval, err := effectiveSyncInterval(state)
	last, lastErr := time.Parse(time.RFC3339Nano, state.LastPeriodic)
	periodic := err == nil && interval > 0 && lastErr == nil && !now.Before(last.Add(interval))
	retryEnabled := state.Enabled || state.MorningSchedule != "" || os.Getenv("SYNC_AUTO_ON_WRITE") == "1" || interval > 0
	retryDue := state.RetrySync && state.RetryNotBefore != "" && retryEnabled
	return night || morning || queued || periodic || retryDue, day
}

func (s *Server) runSyncSchedule() {
	s.runSyncWorker(context.Background(), configuredPeer)
}

func (s *Server) runSyncWorker(ctx context.Context, getPeer func() (*syncPeer, error)) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.syncWake:
		}
		s.apiWriteMu.Lock()
		now := time.Now()
		run, day := syncJobDue(s.fileSync, now)
		if !run {
			s.apiWriteMu.Unlock()
			continue
		}
		state := s.fileSync
		morning, morningDay := syncMorningDue(state, now)
		if morning && state.MorningAttemptDay == "" && state.Pending == nil {
			state.MorningAttemptDay = morningDay
		}
		if state.NightAttemptDay == "" && state.Pending == nil && day != "" {
			state.NightAttemptDay = day
		}
		if err := s.saveSyncLocked(); err != nil {
			s.apiWriteMu.Unlock()
			continue
		}
		cleanup := day != "" || state.NightAttemptDay != ""
		s.apiWriteMu.Unlock()
		peer, err := getPeer()
		if err == nil {
			err = s.runFileSyncMode(peer, false, cleanup)
		}
		if err != nil {
			if !errors.Is(err, errSyncBusy) {
				s.recordSyncFailure(err, nil)
			}
			continue
		}
		s.apiWriteMu.Lock()
		if s.fileSync.MorningAttemptDay != "" {
			s.fileSync.LastMorning = s.fileSync.MorningAttemptDay
			s.fileSync.MorningAttemptDay = ""
		}
		if s.fileSync.NightAttemptDay != "" {
			s.fileSync.LastNight = s.fileSync.NightAttemptDay
			s.fileSync.NightAttemptDay = ""
		}
		_ = s.saveSyncLocked()
		s.apiWriteMu.Unlock()
	}
}
