package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestWeekStartCairoMonday(t *testing.T) {
	// Wed 2026-12-30 21:00 Cairo -> Monday 2026-12-28 00:00 Cairo.
	wed := time.Date(2026, 12, 30, 21, 0, 0, 0, cairoLoc)
	start := weekStartCairo(wed)
	if start.Weekday() != time.Monday || start.Day() != 28 || start.Hour() != 0 {
		t.Fatalf("week start = %v, want Mon 2026-12-28 00:00 Cairo", start)
	}
	// Sunday belongs to the week that started the previous Monday.
	sun := time.Date(2027, 1, 3, 23, 59, 0, 0, cairoLoc)
	if got := weekStartCairo(sun); !got.Equal(start) {
		t.Fatalf("sunday week start = %v, want %v", got, start)
	}
	// Monday 00:00 exactly starts a new week (the reset moment).
	mon := time.Date(2027, 1, 4, 0, 0, 0, 0, cairoLoc)
	if got := weekStartCairo(mon); !got.Equal(mon) {
		t.Fatalf("monday week start = %v, want itself", got)
	}
}

func TestVideoUsageLimitsWarningReachedIsolation(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "data.json"))
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := s.AddAgent("vid-1", "member", nil, true, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.AddAgent("vid-2", "member", nil, true, "Muse", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetVideoLimits(a.ID, 10, 5); err != nil { // 10 videos, 5 minutes
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 21, 0, 0, 0, cairoLoc)
	// 8 counted successes of 30s = 80% of count, 4 of 5 minutes (80%).
	for i := 0; i < 8; i++ {
		if _, err := s.AddVideoGen(a, now, 30, "success", "p", true, "agent"); err != nil {
			t.Fatal(err)
		}
	}
	// A failed, uncounted generation must not consume quota.
	if _, err := s.AddVideoGen(a, now, 60, "failed", "p", false, "agent"); err != nil {
		t.Fatal(err)
	}
	// Last week's record must not count this week.
	if _, err := s.AddVideoGen(a, now.AddDate(0, 0, -7), 30, "success", "p", true, "agent"); err != nil {
		t.Fatal(err)
	}
	u := s.videoUsage(a, now)
	if u.UsedCount != 8 || u.UsedMinutes != 4 {
		t.Fatalf("usage = %d videos %.1f min, want 8 / 4", u.UsedCount, u.UsedMinutes)
	}
	if !u.Warning || u.Reached {
		t.Fatalf("at 80%% warning=%v reached=%v, want warning only", u.Warning, u.Reached)
	}
	if u.RemainingCount == nil || *u.RemainingCount != 2 ||
		u.RemainingMinute == nil || *u.RemainingMinute != 1 {
		t.Fatalf("remaining = %v / %v, want 2 / 1", u.RemainingCount, u.RemainingMinute)
	}
	if want := time.Date(2027, 1, 4, 0, 0, 0, 0, cairoLoc); !u.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", u.ResetAt, want)
	}
	// Two more counted videos hit both limits; reached_at is the moment
	// the limit was first reached.
	reachAt := now.Add(time.Hour)
	if _, err := s.AddVideoGen(a, now.Add(30*time.Minute), 30, "success", "p", true, "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVideoGen(a, reachAt, 30, "failed", "p", true, "agent"); err != nil {
		t.Fatal(err) // counted failure consumes quota
	}
	u = s.videoUsage(a, now)
	if !u.Reached || u.ReachedAt == nil || !u.ReachedAt.Equal(reachAt) {
		t.Fatalf("reached=%v at=%v, want reached at %v", u.Reached, u.ReachedAt, reachAt)
	}
	// Isolation: the other agent has no usage and no limit.
	ub := s.videoUsage(b, now)
	if ub.UsedCount != 0 || ub.LimitCount != 0 || ub.Reached || ub.RemainingCount != nil {
		t.Fatalf("other agent usage = %+v, want empty/no-limit", ub)
	}
	if got := len(s.VideoGensFor(b.ID)); got != 0 {
		t.Fatalf("other agent records = %d, want 0", got)
	}
	// Owner correction + delete recalculate.
	recs := s.VideoGensFor(a.ID)
	if err := s.DeleteVideoGen(recs[0].ID); err != nil {
		t.Fatal(err)
	}
	if u = s.videoUsage(a, now); u.UsedCount != 9 {
		t.Fatalf("after delete used = %d, want 9", u.UsedCount)
	}
}
