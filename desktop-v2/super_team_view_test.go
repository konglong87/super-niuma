package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/task"
)

// wantActivity is the rule written out by its states: working beats waiting
// beats blocked beats idle.
func wantActivity(has map[task.State]bool) string {
	switch {
	case has[task.Running] || has[task.InReview]:
		return botWorking
	case has[task.Routed] || has[task.NeedsReview]:
		return botWaiting
	case has[task.Blocked]:
		return botBlocked
	}
	return botIdle
}

// TestDeriveBotActivityEveryCombination tries every set of states a bot can
// hold one task each in (all nine states, 512 sets).
func TestDeriveBotActivityEveryCombination(t *testing.T) {
	states := task.States()
	if len(states) != 9 {
		t.Fatalf("the task states changed: %v; revisit the activity rule", states)
	}
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for mask := 0; mask < 1<<len(states); mask++ {
		var tasks []task.Task
		has := map[task.State]bool{}
		for i, st := range states {
			if mask&(1<<i) != 0 {
				has[st] = true
				tasks = append(tasks, task.Task{ID: fmt.Sprintf("t-%d", i), Title: string(st), State: st, Assignee: "bot", UpdatedAt: base.Add(time.Duration(i) * time.Minute)})
			}
		}
		got, current := deriveBotActivity("bot", tasks)
		if got != wantActivity(has) {
			t.Fatalf("states %v: activity %s, want %s", has, got, wantActivity(has))
		}
		// Unfinished = not done and not cancelled; current is the newest of those.
		var newest *task.Task
		for i := range tasks {
			if !task.IsTerminal(tasks[i].State) {
				newest = &tasks[i] // later index is newer
			}
		}
		switch {
		case newest == nil && current != nil:
			t.Fatalf("states %v: current %+v with nothing unfinished", has, current)
		case newest != nil && (current == nil || current.TaskID != newest.ID || current.State != string(newest.State) || current.Title != newest.Title):
			t.Fatalf("states %v: current %+v, want %s", has, current, newest.ID)
		}
	}
}

func TestDeriveBotActivityOnlyCountsTheBotsOwnTasks(t *testing.T) {
	now := time.Now()
	tasks := []task.Task{
		{ID: "a", State: task.Running, Assignee: "other", UpdatedAt: now},
		{ID: "b", State: task.Blocked, Assignee: "bot", UpdatedAt: now.Add(-time.Hour)},
		{ID: "c", State: task.Done, Assignee: "bot", UpdatedAt: now},
		{ID: "d", State: task.Recorded, Assignee: "", UpdatedAt: now},
	}
	got, current := deriveBotActivity("bot", tasks)
	if got != botBlocked || current == nil || current.TaskID != "b" {
		t.Fatalf("got %s %+v", got, current)
	}
	if got, current = deriveBotActivity("nobody", tasks); got != botIdle || current != nil {
		t.Fatalf("idle bot: %s %+v", got, current)
	}
	if got, current = deriveBotActivity("bot", nil); got != botIdle || current != nil {
		t.Fatalf("no tasks: %s %+v", got, current)
	}
}

func TestDeriveBotActivityCurrentIsTheMostRecentlyUpdated(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	tasks := []task.Task{
		{ID: "old", Title: "old", State: task.Running, Assignee: "bot", UpdatedAt: at},
		{ID: "new", Title: "new", State: task.Routed, Assignee: "bot", UpdatedAt: at.Add(time.Second)},
	}
	// Working outranks waiting, but current is about recency, not rank.
	if got, current := deriveBotActivity("bot", tasks); got != botWorking || current.TaskID != "new" {
		t.Fatalf("got %s %+v", got, current)
	}
	// Equal times: the greater id wins, whatever the input order.
	same := []task.Task{
		{ID: "a", State: task.Running, Assignee: "bot", UpdatedAt: at},
		{ID: "b", State: task.Running, Assignee: "bot", UpdatedAt: at},
	}
	for _, order := range [][]task.Task{same, {same[1], same[0]}} {
		if _, current := deriveBotActivity("bot", order); current.TaskID != "b" {
			t.Fatalf("tie went to %s", current.TaskID)
		}
	}
}

func TestClipTextKeepsCharactersWhole(t *testing.T) {
	if clipText("abc", 3) != "abc" || clipText("abc", 2) != "ab" || clipText("", 5) != "" || clipText("abc", 0) != "" {
		t.Fatal("ascii clip")
	}
	s := strings.Repeat("界", 10) // 3 bytes each
	for max := 0; max <= 31; max++ {
		got := clipText(s, max)
		if len(got) > max || !utf8.ValidString(got) || !strings.HasPrefix(s, got) || len(got) < max-2 && max <= len(s) {
			t.Fatalf("max %d gave %d bytes", max, len(got))
		}
	}
}

func TestRFC3339UsesUTCWithMilliseconds(t *testing.T) {
	zone := time.FixedZone("x", 8*3600)
	got := rfc3339(time.Date(2026, 12, 1, 18, 4, 5, 123_000_000, zone))
	if got != "2026-12-01T10:04:05.123Z" {
		t.Fatal(got)
	}
	if _, err := time.Parse(time.RFC3339, got); err != nil {
		t.Fatal(err)
	}
}
