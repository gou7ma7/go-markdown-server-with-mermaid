package main

import (
	"os"
	"time"
)

func syncStatusLabel(status string) string {
	switch status {
	case "running":
		return "同步中"
	case "complete":
		return "已完成"
	case "partial":
		return "部分完成，待处理冲突"
	case "preview":
		return "预览完成"
	case "failed":
		return "同步失败"
	case "deferred":
		return "等待云端恢复"
	default:
		return "尚未运行"
	}
}

func syncDisplayTime(value string, loc *time.Location) string {
	if value == "" {
		return "暂无"
	}
	stamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "时间记录不可用"
	}
	return stamp.In(loc).Format("2006-01-02 15:04:05")
}

// Predict using the same online-window, retry and due checks as the worker.
func nextSyncAttempt(state *syncLedger, now time.Time) time.Time {
	if state == nil || state.Role != "nas" {
		return time.Time{}
	}
	var next time.Time
	consider := func(candidate time.Time) {
		if candidate.Before(now) {
			candidate = now
		}
		if retry, err := time.Parse(time.RFC3339Nano, state.RetryNotBefore); err == nil && retry.After(candidate) {
			candidate = retry
		}
		available, err := syncNextAvailability(candidate)
		if err != nil {
			return
		}
		if due, _ := syncJobDue(state, available); due && (next.IsZero() || available.Before(next)) {
			next = available
		}
	}
	interval, err := effectiveSyncInterval(state)
	if err == nil && interval > 0 {
		last, parseErr := time.Parse(time.RFC3339Nano, state.LastPeriodic)
		if parseErr == nil {
			consider(last.Add(interval))
		}
	}
	if os.Getenv("SYNC_AUTO_ON_WRITE") == "1" && state.LocalSyncRequested > state.LocalSyncCompleted {
		consider(now)
	}
	if state.RetrySync && (state.Enabled || state.MorningSchedule != "" || os.Getenv("SYNC_AUTO_ON_WRITE") == "1" || interval > 0) {
		if retry, err := time.Parse(time.RFC3339Nano, state.RetryNotBefore); err == nil {
			consider(retry)
		}
	}
	considerClock := func(clockValue, lastDay string) {
		loc, zoneErr := time.LoadLocation(state.Timezone)
		clock, clockErr := time.Parse("15:04", clockValue)
		if zoneErr == nil && clockErr == nil {
			local := now.In(loc)
			for offset := 0; offset < 3; offset++ {
				candidate := time.Date(local.Year(), local.Month(), local.Day()+offset, clock.Hour(), clock.Minute(), 0, 0, loc)
				if candidate.Format("2006-01-02") != lastDay {
					consider(candidate)
				}
			}
		}
	}
	if state.Enabled {
		considerClock(state.Schedule, state.LastNight)
	}
	if state.MorningSchedule != "" {
		considerClock(state.MorningSchedule, state.LastMorning)
	}
	return next
}
