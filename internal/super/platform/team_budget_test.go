package platform

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// budgetClock is a team clock a test moves by hand.
type budgetClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *budgetClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *budgetClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = t
}

const (
	budgetDay1 = "2026-12-01"
	budgetDay2 = "2026-12-02"
	budgetText = "SECRET-TASK-TEXT draft the notes for the next version"
)

func budgetTeam(daily int, defaultHandle string) *TeamConfig {
	return &TeamConfig{
		Rules:         []TeamRule{{Handle: "coder", Keywords: []string{"bug"}}},
		DefaultHandle: defaultHandle,
		Classifier:    &TeamClassifier{Model: "fixture-classifier", DailyTokens: daily},
	}
}

func budgetHarness(t *testing.T, team *TeamConfig, clock *budgetClock) *teamHarness {
	t.Helper()
	h := newTeamHarnessAt(t, team, clock.now)
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects in the code base.")
	h.addBot(t, "writer", bot.RoleWorker, "Writes documentation and release notes.")
	h.exec.pick = "writer"
	return h
}

func (h *teamHarness) assign(t *testing.T) (task.Assignment, error) {
	t.Helper()
	return h.svc.team.Assign(context.Background(), h.p, budgetText, "", nil)
}

func (h *teamHarness) usage(t *testing.T, day string) (reserved, actual int) {
	t.Helper()
	u, err := h.store.ReadClassifierUsage(context.Background(), teamScope, day)
	if err != nil {
		t.Fatal(err)
	}
	return u.ReservedInput + u.ReservedOutput, u.ActualInput + u.ActualOutput
}

func TestTeamClassifierDailyTokensFallBackToDefaultBot(t *testing.T) {
	clock := &budgetClock{at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h := budgetHarness(t, budgetTeam(1000, "coder"), clock)
	h.exec.classReserve = [2]int{300, 256}                                   // 556 held per request
	h.exec.classUsage = &execution.Usage{InputTokens: 100, OutputTokens: 20} // 120 really used

	// 4 requests fit (4*120 used + 556 held < 1000); the fifth cannot be held.
	for i := 0; i < 4; i++ {
		a, err := h.assign(t)
		if err != nil || a.Assignee != "writer" || a.Basis != task.BasisLLM {
			t.Fatalf("request %d: %+v %v", i, a, err)
		}
	}
	if r, a := h.usage(t, budgetDay1); r != 0 || a != 480 {
		t.Fatalf("ledger reserved=%d actual=%d", r, a)
	}
	a, err := h.assign(t)
	if err != nil || a.Assignee != "coder" || a.Basis != task.BasisFallback || a.Model != "" {
		t.Fatalf("over the allowance must fall back to the default bot: %+v %v", a, err)
	}
	if h.exec.classified() != 5 {
		t.Fatalf("executor saw %d classifier turns, want 5 (the fifth refused its reservation)", h.exec.classified())
	}
	if r, a := h.usage(t, budgetDay1); r != 0 || a != 480 {
		t.Fatalf("a refused request must not change the ledger: reserved=%d actual=%d", r, a)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "classifier_budget") {
		t.Fatal("the refusal must be logged by code")
	}
	for _, leak := range []string{"SECRET-TASK-TEXT", "notes for the next version", "fits the responsibility"} {
		if strings.Contains(logs, leak) {
			t.Fatalf("log leaks %q", leak)
		}
	}

	// A new UTC day brings the allowance back.
	clock.set(time.Date(2026, 12, 2, 0, 0, 1, 0, time.UTC))
	if a, err = h.assign(t); err != nil || a.Assignee != "writer" || a.Basis != task.BasisLLM {
		t.Fatalf("next day: %+v %v", a, err)
	}
	if _, act := h.usage(t, budgetDay2); act != 120 {
		t.Fatalf("day two actual %d", act)
	}
	if _, act := h.usage(t, budgetDay1); act != 480 {
		t.Fatalf("day one changed: %d", act)
	}
}

func TestTeamClassifierDailyTokensAskForClarificationWithoutDefaultBot(t *testing.T) {
	clock := &budgetClock{at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h := budgetHarness(t, budgetTeam(100, ""), clock)
	h.exec.classReserve = [2]int{300, 256} // a single request cannot even be held
	_, err := h.assign(t)
	if !errors.Is(err, taskflow.ErrNeedsClarification) {
		t.Fatalf("want a clarification request, got %v", err)
	}
	if h.exec.classified() != 1 {
		t.Fatalf("classifier turns: %d", h.exec.classified())
	}
}

func TestTeamClassifierUnknownUsageKeepsItsReservation(t *testing.T) {
	clock := &budgetClock{at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h := budgetHarness(t, budgetTeam(1000, "coder"), clock)
	h.exec.classReserve = [2]int{300, 256} // no usage report

	if a, err := h.assign(t); err != nil || a.Assignee != "writer" {
		t.Fatalf("first: %+v %v", a, err)
	}
	if r, a := h.usage(t, budgetDay1); r != 556 || a != 0 {
		t.Fatalf("unknown usage must stay reserved: reserved=%d actual=%d", r, a)
	}
	a, err := h.assign(t)
	if err != nil || a.Basis != task.BasisFallback || a.Assignee != "coder" {
		t.Fatalf("second request must not fit: %+v %v", a, err)
	}
}

func TestTeamClassifierWithoutAllowanceIsUnmetered(t *testing.T) {
	clock := &budgetClock{at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h := budgetHarness(t, budgetTeam(0, "coder"), clock)
	h.exec.classReserve = [2]int{300, 256}
	h.exec.classUsage = &execution.Usage{InputTokens: 100, OutputTokens: 20}
	for i := 0; i < 5; i++ {
		if a, err := h.assign(t); err != nil || a.Basis != task.BasisLLM {
			t.Fatalf("request %d: %+v %v", i, a, err)
		}
	}
	if r, a := h.usage(t, budgetDay1); r != 0 || a != 0 {
		t.Fatalf("no allowance, no ledger: reserved=%d actual=%d", r, a)
	}
}

func TestTeamClassifierAllowanceChangesApplyToTheNextDecision(t *testing.T) {
	clock := &budgetClock{at: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h := budgetHarness(t, budgetTeam(1000, "coder"), clock)
	h.exec.classReserve = [2]int{300, 256}
	h.exec.classUsage = &execution.Usage{InputTokens: 100, OutputTokens: 20}
	if a, err := h.assign(t); err != nil || a.Basis != task.BasisLLM {
		t.Fatalf("%+v %v", a, err)
	}
	// Lowering the allowance below what the day already holds refuses at once.
	if _, err := h.svc.config.save(teamConfigJSON(t, h.root, budgetTeam(600, "coder"))); err != nil {
		t.Fatal(err)
	}
	if a, err := h.assign(t); err != nil || a.Basis != task.BasisFallback {
		t.Fatalf("lowered: %+v %v", a, err)
	}
	// Removing it brings the model back, unmetered.
	if _, err := h.svc.config.save(teamConfigJSON(t, h.root, budgetTeam(0, "coder"))); err != nil {
		t.Fatal(err)
	}
	if a, err := h.assign(t); err != nil || a.Basis != task.BasisLLM {
		t.Fatalf("removed: %+v %v", a, err)
	}
}
