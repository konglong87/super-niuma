package platform

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// idleTeamHarness is a harness whose background loop is stopped, so tasks
// the test writes stay exactly where the test leaves them.
func idleTeamHarness(t *testing.T, team *TeamConfig, workers ...string) *teamHarness {
	t.Helper()
	h := newTeamHarness(t, team)
	h.svc.Close()
	for _, w := range workers {
		h.addBot(t, w, bot.RoleWorker, "Works on "+w+" things.")
	}
	return h
}

// blockedTask writes a task whose attempts ended as the failed list says and
// leaves it Blocked: every name but the last was moved on by a failure, the last
// one's failure blocked the task.
func (h *teamHarness) blockedTask(t *testing.T, id, text, handle string, failed ...string) task.Task {
	t.Helper()
	ctx := context.Background()
	if _, err := h.svc.team.store.InsertInput(ctx, h.p.Scope, taskflow.Input{TaskID: id, Text: text, Handle: handle}); err != nil {
		t.Fatal(err)
	}
	tk, err := h.svc.team.Tasks.Create(ctx, h.p, task.CreateInput{ID: id, Title: "title"})
	if err != nil {
		t.Fatal(err)
	}
	var excluded []string
	for i, who := range failed {
		if i == 0 {
			a := task.Assignment{Assignee: who, Candidates: []string{who}, Excluded: []string{}, Basis: task.BasisRule, Reason: "fixture"}
			if tk, err = h.svc.team.Tasks.Route(ctx, h.p, id, tk.Version, a); err != nil {
				t.Fatal(err)
			}
		}
		if tk, err = h.svc.team.Tasks.Start(ctx, h.p, id, tk.Version, "started"); err != nil {
			t.Fatal(err)
		}
		if i == len(failed)-1 {
			tk, err = h.svc.team.Tasks.Block(ctx, h.p, id, tk.Version, "run failed: fixture")
		} else {
			excluded = append(excluded, who)
			next := task.Assignment{Assignee: failed[i+1], Candidates: []string{failed[i+1]}, Excluded: append([]string{}, excluded...), Basis: task.BasisRule, Reason: "fixture"}
			tk, err = h.svc.team.Tasks.Fail(ctx, h.p, id, tk.Version, "run failed: fixture", next)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return tk
}

func TestUnblockTaskDispatchesAgainWithoutFailedBots(t *testing.T) {
	h := idleTeamHarness(t, &TeamConfig{Rules: []TeamRule{{Handle: "writer", Keywords: []string{"docs"}}}}, "coder", "helper", "writer", "tester")
	ctx := context.Background()
	tk := h.blockedTask(t, "blocked-1", "update the docs", "", "coder", "helper")
	if tk.State != task.Blocked || tk.Failures != 1 {
		t.Fatalf("setup %+v", tk)
	}
	got, err := h.svc.team.UnblockTask(ctx, h.p, "blocked-1", tk.Version)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != task.Routed || got.Assignee != "writer" || got.Version != tk.Version+1 || got.Failures != 0 || got.ReviewCycles != 0 {
		t.Fatalf("unblocked %+v", got)
	}
	as := h.assignments(t, "blocked-1")
	last := as[len(as)-1]
	if last.Assignee != "writer" || last.Basis != task.BasisRule || !reflect.DeepEqual(last.Excluded, []string{"coder", "helper"}) || got.Attempt != last.Attempt {
		t.Fatalf("assignment %+v", last)
	}
	events, err := h.svc.team.Tasks.Events(ctx, h.p, "blocked-1")
	if err != nil {
		t.Fatal(err)
	}
	if e := events[len(events)-1]; e.From != task.Blocked || e.To != task.Routed || e.Actor != h.p.Owner {
		t.Fatalf("event %+v", e)
	}
	// The dispatch ran on the original text: a handle named at submission wins
	// unless that bot is among the failed ones.
	named := h.blockedTask(t, "blocked-2", "no keyword here", "tester", "coder")
	if got, err = h.svc.team.UnblockTask(ctx, h.p, "blocked-2", named.Version); err != nil || got.Assignee != "tester" || h.assignments(t, "blocked-2")[1].Basis != task.BasisExplicit {
		t.Fatalf("explicit handle: %+v %v", got, err)
	}
	failedNamed := h.blockedTask(t, "blocked-3", "docs again", "coder", "coder")
	if got, err = h.svc.team.UnblockTask(ctx, h.p, "blocked-3", failedNamed.Version); err != nil || got.Assignee != "writer" {
		t.Fatalf("failed named handle: %+v %v", got, err)
	}
}

func TestUnblockTaskRefusals(t *testing.T) {
	h := idleTeamHarness(t, &TeamConfig{}, "coder", "helper")
	ctx := context.Background()
	// Both bots failed: nobody is left, nothing changes.
	both := h.blockedTask(t, "blocked-a", "anything", "", "coder", "helper")
	if _, err := h.svc.team.UnblockTask(ctx, h.p, "blocked-a", both.Version); !errors.Is(err, ErrNoEligibleBot) {
		t.Fatalf("no bot left: %v", err)
	}
	if cur, _ := h.svc.team.Tasks.Get(ctx, h.p, "blocked-a"); cur.State != task.Blocked || cur.Version != both.Version {
		t.Fatalf("task moved: %+v", cur)
	}
	// Stale version, a task that is not blocked, an unknown task.
	one := h.blockedTask(t, "blocked-b", "anything", "", "coder")
	if _, err := h.svc.team.UnblockTask(ctx, h.p, "blocked-b", one.Version+1); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := h.svc.team.UnblockTask(ctx, h.p, "blocked-b", 0); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("zero version: %v", err)
	}
	if _, err := h.svc.team.UnblockTask(ctx, h.p, "no-such-task", 1); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown task: %v", err)
	}
	if _, err := h.svc.team.UnblockTask(ctx, control.Principal{Scope: teamScope, Owner: "someone"}, "blocked-b", one.Version); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner: %v", err)
	}
	open, err := h.svc.team.Tasks.Create(ctx, h.p, task.CreateInput{ID: "open-1", Title: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.team.UnblockTask(ctx, h.p, "open-1", open.Version); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("not blocked: %v", err)
	}
	// A blocked task with no stored request cannot be dispatched.
	blocked, err := h.svc.team.Tasks.Block(ctx, h.p, "open-1", open.Version, "no input")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.svc.team.UnblockTask(ctx, h.p, "open-1", blocked.Version); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("no input: %v", err)
	}
}

func TestUnblockTaskNeedsTheTeamConfigured(t *testing.T) {
	h := idleTeamHarness(t, nil, "coder")
	tk := h.blockedTask(t, "blocked-c", "anything", "", "coder")
	if _, err := h.svc.team.UnblockTask(context.Background(), h.p, "blocked-c", tk.Version); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("team off: %v", err)
	}
}

func TestTeamDesktopReads(t *testing.T) {
	h := idleTeamHarness(t, &TeamConfig{}, "coder")
	ctx := context.Background()
	h.blockedTask(t, "x-1", "first", "", "coder")
	h.blockedTask(t, "x-2", "second", "", "coder")
	if _, err := h.svc.team.store.InsertInput(ctx, h.p.Scope, taskflow.Input{TaskID: "x-3", Text: "third", Clarify: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.team.Tasks.Create(ctx, h.p, task.CreateInput{ID: "x-3", Title: "third"}); err != nil {
		t.Fatal(err)
	}
	// Another owner's task is invisible to every read.
	other := control.Principal{Scope: teamScope, Owner: "someone"}
	if _, err := h.svc.team.Tasks.Create(ctx, other, task.CreateInput{ID: "y-1", Title: "other"}); err != nil {
		t.Fatal(err)
	}
	stats, err := h.svc.team.TaskStats(ctx, h.p)
	if err != nil || stats.ByState[task.Blocked] != 2 || stats.ByState[task.Recorded] != 1 || stats.Clarify != 1 || len(stats.ByState) != 2 {
		t.Fatalf("stats %+v %v", stats, err)
	}
	recent, err := h.svc.team.RecentTasks(ctx, h.p, 2)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent %+v %v", recent, err)
	}
	if recent[0].UpdatedAt.Before(recent[1].UpdatedAt) {
		t.Fatalf("not newest first: %+v", recent)
	}
	only, err := h.svc.team.RecentTasks(ctx, h.p, 10, task.Recorded)
	if err != nil || len(only) != 1 || only[0].ID != "x-3" {
		t.Fatalf("recorded only %+v %v", only, err)
	}
	for _, limit := range []int{0, task.MaxListTasks + 1} {
		if _, err = h.svc.team.RecentTasks(ctx, h.p, limit); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("limit %d: %v", limit, err)
		}
	}
	in, err := h.svc.team.TaskInput(ctx, h.p, "x-3")
	if err != nil || in.Text != "third" || !in.Clarify {
		t.Fatalf("input %+v %v", in, err)
	}
	if _, err = h.svc.team.TaskInput(ctx, other, "x-3"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("foreign input: %v", err)
	}
	if _, err = h.svc.team.TaskInput(ctx, h.p, "nope"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown input: %v", err)
	}
}
