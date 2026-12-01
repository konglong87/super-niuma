package sqlitestore

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

var (
	taskAlice = control.Principal{Scope: "team", Owner: "alice"}
	taskBob   = control.Principal{Scope: "team", Owner: "bob"}
	taskOther = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

func taskService(s *Store) *task.Service {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return task.NewService(s, func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) })
}

func decision(to string, excluded ...string) task.Assignment {
	if excluded == nil {
		excluded = []string{}
	}
	return task.Assignment{Assignee: to, Candidates: []string{"coder-a", "coder-b", "coder-c"}, Excluded: excluded, Basis: task.BasisRule, Reason: "rule: " + to}
}

func newTask(t *testing.T, svc *task.Service, id string) task.Task {
	t.Helper()
	tk, err := svc.Create(context.Background(), taskAlice, task.CreateInput{ID: id, Title: "title"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func rowCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTaskLifecyclePersistsEventsAndAssignmentsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "t1")
	steps := []func() (task.Task, error){
		func() (task.Task, error) { return svc.Route(ctx, taskAlice, "t1", tk.Version, decision("coder-a")) },
		func() (task.Task, error) { return svc.Start(ctx, taskAlice, "t1", tk.Version, "go") },
		func() (task.Task, error) {
			return svc.Fail(ctx, taskAlice, "t1", tk.Version, "crashed", decision("coder-b", "coder-a"))
		},
		func() (task.Task, error) { return svc.Start(ctx, taskAlice, "t1", tk.Version, "retry") },
		func() (task.Task, error) { return svc.SubmitForReview(ctx, taskAlice, "t1", tk.Version, "submitted") },
		func() (task.Task, error) { return svc.BeginReview(ctx, taskAlice, "t1", tk.Version, "looking") },
		func() (task.Task, error) { return svc.Complete(ctx, taskAlice, "t1", tk.Version, "approved") },
	}
	var err error
	for i, step := range steps {
		if tk, err = step(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	if tk.State != task.Done || tk.Version != 8 || tk.Attempt != 2 || tk.Assignee != "coder-b" || tk.Failures != 1 {
		t.Fatalf("final task: %+v", tk)
	}
	s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	svc = taskService(s)
	got, err := svc.Get(ctx, taskAlice, "t1")
	if err != nil || got != tk {
		t.Fatalf("reloaded %+v, want %+v (%v)", got, tk, err)
	}
	events, err := svc.Events(ctx, taskAlice, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		from, to task.State
		attempt  int
		reason   string
	}{
		{"", task.Recorded, 0, ""},
		{task.Recorded, task.Routed, 1, "rule: coder-a"},
		{task.Routed, task.Running, 1, "go"},
		{task.Running, task.Routed, 2, "crashed"},
		{task.Routed, task.Running, 2, "retry"},
		{task.Running, task.NeedsReview, 2, "submitted"},
		{task.NeedsReview, task.InReview, 2, "looking"},
		{task.InReview, task.Done, 2, "approved"},
	}
	if len(events) != len(want) {
		t.Fatalf("%d events, want %d", len(events), len(want))
	}
	for i, w := range want {
		e := events[i]
		if e.Seq != uint64(i+1) || e.From != w.from || e.To != w.to || e.Attempt != w.attempt || e.Reason != w.reason || e.Actor != "alice" || e.TaskID != "t1" || e.At.IsZero() {
			t.Errorf("event %d = %+v, want %+v", i, e, w)
		}
		if i > 0 && !e.At.After(events[i-1].At) {
			t.Errorf("event %d is not after event %d", i, i-1)
		}
	}
	as, err := svc.Assignments(ctx, taskAlice, "t1")
	if err != nil || len(as) != 2 {
		t.Fatalf("assignments: %v %v", as, err)
	}
	if a := as[1]; a.Attempt != 2 || a.Assignee != "coder-b" || len(a.Excluded) != 1 || a.Excluded[0] != "coder-a" || a.Basis != task.BasisRule ||
		len(a.Candidates) != 3 || a.Reason != "rule: coder-b" || a.TaskID != "t1" || a.DecidedAt.IsZero() {
		t.Fatalf("second assignment: %+v", a)
	}
	if as[0].Excluded == nil || len(as[0].Excluded) != 0 {
		t.Fatalf("empty exclusion list did not round-trip: %#v", as[0].Excluded)
	}
}

func TestTaskRetryAndReviewLimitsHoldInStore(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "retry")
	tk, _ = svc.Route(ctx, taskAlice, "retry", tk.Version, decision("coder-a"))
	crew := []string{"coder-a", "coder-b", "coder-c"}
	for i := 1; i <= task.MaxAttempts; i++ {
		var err error
		if tk, err = svc.Start(ctx, taskAlice, "retry", tk.Version, ""); err != nil {
			t.Fatal(err)
		}
		next := decision("coder-a")
		if i < task.MaxAttempts {
			next = decision(crew[i], crew[:i]...)
		}
		if tk, err = svc.Fail(ctx, taskAlice, "retry", tk.Version, "boom", next); err != nil {
			t.Fatal(err)
		}
	}
	if tk.State != task.Blocked || tk.Failures != task.MaxAttempts || rowCount(t, s, "SELECT count(*) FROM super_task_assignments WHERE task_id='retry'") != task.MaxAttempts {
		t.Fatalf("after the retry budget: %+v", tk)
	}

	rv := newTask(t, svc, "review")
	rv, _ = svc.Route(ctx, taskAlice, "review", rv.Version, decision("coder-a"))
	for i := 0; ; i++ {
		var err error
		for _, step := range []func() (task.Task, error){
			func() (task.Task, error) { return svc.Start(ctx, taskAlice, "review", rv.Version, "") },
			func() (task.Task, error) { return svc.SubmitForReview(ctx, taskAlice, "review", rv.Version, "") },
			func() (task.Task, error) { return svc.BeginReview(ctx, taskAlice, "review", rv.Version, "") },
		} {
			if rv, err = step(); err != nil {
				t.Fatal(err)
			}
		}
		if rv, err = svc.RequestChanges(ctx, taskAlice, "review", rv.Version, "again", decision("coder-a")); err != nil {
			t.Fatal(err)
		}
		if rv.State == task.Blocked {
			if i != task.MaxReviewCycles {
				t.Fatalf("blocked after %d change requests", i)
			}
			break
		}
		if i > task.MaxReviewCycles {
			t.Fatal("never blocked")
		}
	}
}

func TestConcurrentRouteHasOneWinner(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "race")
	const n = 24
	var wg sync.WaitGroup
	var wins, conflicts atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := svc.Route(ctx, taskAlice, "race", tk.Version, decision([]string{"coder-a", "coder-b", "coder-c"}[i%3])); {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, control.ErrConflict):
				conflicts.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != n-1 {
		t.Fatalf("wins=%d conflicts=%d", wins.Load(), conflicts.Load())
	}
	if rowCount(t, s, "SELECT count(*) FROM super_task_assignments WHERE task_id='race'") != 1 || rowCount(t, s, "SELECT count(*) FROM super_task_events WHERE task_id='race'") != 2 {
		t.Fatal("losers left rows behind")
	}
}

func TestTaskRouteIsAtomic(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "atomic")
	// A stray decision row makes the assignment insert fail after the task row was updated.
	if _, err := s.db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO super_task_assignments(scope,task_id,attempt,assignee,candidates,excluded,basis,model,reason,decided_at_ms) VALUES('team','atomic',1,'coder-z','[]','[]','rule','','',0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Route(ctx, taskAlice, "atomic", tk.Version, decision("coder-a")); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("expected a storage failure, got %v", err)
	}
	got, err := svc.Get(ctx, taskAlice, "atomic")
	if err != nil || got != tk {
		t.Fatalf("failed route changed the task: %+v %v", got, err)
	}
	if rowCount(t, s, "SELECT count(*) FROM super_task_events WHERE task_id='atomic'") != 1 {
		t.Fatal("failed route left an event")
	}
}

func TestTaskAccessIsOwnerAndScopeBound(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "mine")
	if _, err := svc.Get(ctx, taskBob, "mine"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner read: %v", err)
	}
	if _, err := svc.Get(ctx, taskOther, "mine"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope read: %v", err)
	}
	if _, err := svc.Route(ctx, taskBob, "mine", tk.Version, decision("coder-a")); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner route: %v", err)
	}
	if _, err := svc.Cancel(ctx, taskOther, "mine", tk.Version, ""); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope cancel: %v", err)
	}
	if _, err := svc.Events(ctx, taskBob, "mine"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner events: %v", err)
	}
	if got, _ := svc.Get(ctx, taskAlice, "mine"); got != tk {
		t.Fatal("denied calls changed the task")
	}
	// Same id, different scope, is a different task.
	if _, err := svc.Create(ctx, taskOther, task.CreateInput{ID: "mine", Title: "elsewhere"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, taskBob, task.CreateInput{ID: "mine", Title: "dup"}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("duplicate id in scope: %v", err)
	}
}

// The store re-checks what the service decided, so a buggy caller cannot
// bypass the table or the CAS.
func TestStoreRejectsWhatTheServiceWouldNot(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "guard")
	now := tk.UpdatedAt.Add(time.Second)
	jump := tk
	jump.State, jump.Version, jump.UpdatedAt = task.Done, 2, now
	ev := task.Event{TaskID: "guard", Seq: 2, From: task.Recorded, To: task.Done, Actor: "alice", At: now}
	if _, err := s.SaveTask(ctx, 1, jump, ev, nil); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("recorded -> done: %v", err)
	}
	routed := tk
	routed.State, routed.Version, routed.Attempt, routed.Assignee, routed.UpdatedAt = task.Routed, 2, 1, "coder-a", now
	ev = task.Event{TaskID: "guard", Seq: 2, From: task.Recorded, To: task.Routed, Attempt: 1, Actor: "alice", At: now}
	if _, err := s.SaveTask(ctx, 1, routed, ev, nil); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("routing without a decision: %v", err)
	}
	a := decision("coder-a")
	a.TaskID, a.Attempt, a.DecidedAt = "guard", 1, now
	if _, err := s.SaveTask(ctx, 7, routed, ev, &a); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("version gap: %v", err)
	}
	stranger := routed
	stranger.Owner = "bob"
	evBob := ev
	evBob.Actor = "bob"
	if _, err := s.SaveTask(ctx, 1, stranger, evBob, &a); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("owner mismatch: %v", err)
	}
	if _, err := s.SaveTask(ctx, 1, routed, ev, &a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveTask(ctx, 1, routed, ev, &a); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("replayed save: %v", err)
	}
}

func TestTaskTablesEnforceTheirOwnLimits(t *testing.T) {
	s, _ := openTestStore(t)
	svc := taskService(s)
	newTask(t, svc, "limits")
	long := strings.Repeat("x", task.MaxReasonBytes+1)
	for name, q := range map[string]string{
		"unknown state": `UPDATE super_tasks SET state='archived' WHERE id='limits'`,
		"long reason":   `INSERT INTO super_task_events(scope,task_id,seq,from_state,to_state,attempt,actor,reason,at_ms) VALUES('team','limits',9,'recorded','routed',1,'alice','` + long + `',0)`,
		"bad basis":     `INSERT INTO super_task_assignments(scope,task_id,attempt,assignee,candidates,excluded,basis,model,reason,decided_at_ms) VALUES('team','limits',1,'a','[]','[]','magic','','',0)`,
		"orphan event":  `INSERT INTO super_task_events(scope,task_id,seq,from_state,to_state,attempt,actor,reason,at_ms) VALUES('team','missing',1,'','recorded',0,'alice','',0)`,
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
