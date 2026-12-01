package platform

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

func TestRoutineWithDisabledBotSkipsTheSlotAndLeavesARecord(t *testing.T) {
	loc := shanghai(t)
	clock := &fakeClock{at: time.Date(2026, 12, 2, 9, 0, 0, 0, loc)}
	h := m3Team(t, clock.now)
	ctx := context.Background()
	pr := newRoutine(t, h, "30 9 * * *")
	b, err := h.svc.team.Bots.Get(ctx, h.p, "coder")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.team.Bots.SetEnabled(ctx, h.p, "coder", b.Version, false); err != nil {
		t.Fatal(err)
	}

	slot := time.Date(2026, 12, 2, 9, 30, 0, 0, loc)
	clock.set(time.Date(2026, 12, 2, 9, 31, 0, 0, loc))
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := h.svc.team.Prompts.Get(ctx, h.p, pr.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastSlot.Equal(slot) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slot was never marked fired")
		}
		time.Sleep(10 * time.Millisecond)
	}
	settleLoop()

	// One cancelled task stands for the skipped slot; nothing ran or waits.
	tasks := h.allTasks(t)
	if len(tasks) != 1 || tasks[0].ID != routineTaskID(pr.ID, slot) || tasks[0].State != task.Cancelled {
		t.Fatalf("tasks %+v", tasks)
	}
	events, err := h.svc.team.Tasks.Events(ctx, h.p, tasks[0].ID)
	if err != nil || len(events) != 2 || events[1].To != task.Cancelled || events[1].Reason != routineSkipReason {
		t.Fatalf("events %+v %v", events, err)
	}
	if n := len(h.objectiveWith("run the daily check")); n != 0 {
		t.Fatalf("the worker ran %d times", n)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "bot_unavailable") {
		t.Fatalf("no log line for the skipped slot: %s", logs)
	}

	// The skipped slot is not replayed once the bot is back, but the next one runs.
	b, err = h.svc.team.Bots.Get(ctx, h.p, "coder")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.team.Bots.SetEnabled(ctx, h.p, "coder", b.Version, true); err != nil {
		t.Fatal(err)
	}
	settleLoop()
	if n := len(h.objectiveWith("run the daily check")); n != 0 || len(h.allTasks(t)) != 1 {
		t.Fatalf("the skipped slot came back: runs %d tasks %d", n, len(h.allTasks(t)))
	}
	clock.set(time.Date(2026, 12, 3, 9, 45, 0, 0, loc))
	deadline = time.Now().Add(10 * time.Second)
	for len(h.allTasks(t)) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the next slot did not fire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, tk := range h.allTasks(t) {
		if tk.State != task.Cancelled {
			h.waitState(t, tk.ID, task.Done)
		}
	}
}

func TestRoutineBotUsable(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	for handle, want := range map[string]bool{"coder": true, "nobody": false} {
		got, err := h.svc.team.routineBotUsable(ctx, h.p, handle)
		if err != nil || got != want {
			t.Fatalf("%s: %v %v", handle, got, err)
		}
	}
}

func TestReconcileScopesJoinConfigAndOpenTasks(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	cfg, err := h.svc.config.load()
	if err != nil {
		t.Fatal(err)
	}
	if got := h.svc.team.reconcileScopes(ctx, cfg); !reflect.DeepEqual(got, []string{teamScope}) {
		t.Fatalf("scopes %v", got)
	}

	// A scope the configuration does not name, holding an open task whose input
	// is lost: the background loop must still reach it and block the task.
	stray := control.Principal{Scope: "stray-scope", Owner: "stray-scope"}
	tk, err := h.svc.team.Tasks.Create(ctx, stray, task.CreateInput{ID: "stray-1", Title: "left behind"})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.svc.team.reconcileScopes(ctx, cfg); !reflect.DeepEqual(got, []string{"stray-scope", teamScope}) {
		t.Fatalf("scopes %v", got)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		cur, err := h.svc.team.Tasks.Get(ctx, stray, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cur.State == task.Blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the loop never reached the stray scope: %s", cur.State)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Once nothing is open there the scope drops out again.
	if got := h.svc.team.reconcileScopes(ctx, cfg); !reflect.DeepEqual(got, []string{teamScope}) {
		t.Fatalf("scopes after the task was blocked: %v", got)
	}
}
