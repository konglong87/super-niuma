package task_test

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
	ctx   = context.Background()
	alice = control.Principal{Scope: "team", Owner: "alice"}
	bob   = control.Principal{Scope: "team", Owner: "bob"}
	other = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

func newService() *task.Service {
	clock := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return task.NewService(newMemRepo(), func() time.Time { return clock.Add(time.Duration(n.Add(1)) * time.Second) })
}

func assign(to string, excluded ...string) task.Assignment {
	if excluded == nil {
		excluded = []string{}
	}
	return task.Assignment{Assignee: to, Candidates: []string{"coder-a", "coder-b", "coder-c"}, Excluded: excluded, Basis: task.BasisRule, Reason: "rule: " + to}
}

func must(t *testing.T, tk task.Task, err error) task.Task {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// reach creates a task and walks it to the wanted state.
func reach(t *testing.T, s *task.Service, id string, want task.State) task.Task {
	t.Helper()
	tk, err := s.Create(ctx, alice, task.CreateInput{ID: id, Title: "title"})
	if err != nil {
		t.Fatal(err)
	}
	step := func(f func(task.Task) (task.Task, error)) { next, err := f(tk); tk = must(t, next, err) }
	route := func() {
		step(func(k task.Task) (task.Task, error) { return s.Route(ctx, alice, id, k.Version, assign("coder-a")) })
	}
	start := func() { step(func(k task.Task) (task.Task, error) { return s.Start(ctx, alice, id, k.Version, "go") }) }
	submit := func() {
		step(func(k task.Task) (task.Task, error) { return s.SubmitForReview(ctx, alice, id, k.Version, "done") })
	}
	begin := func() {
		step(func(k task.Task) (task.Task, error) { return s.BeginReview(ctx, alice, id, k.Version, "look") })
	}
	switch want {
	case task.Recorded:
	case task.Waiting:
		step(func(k task.Task) (task.Task, error) { return s.Wait(ctx, alice, id, k.Version, "later") })
	case task.Routed:
		route()
	case task.Running:
		route()
		start()
	case task.NeedsReview:
		route()
		start()
		submit()
	case task.InReview:
		route()
		start()
		submit()
		begin()
	case task.Done:
		route()
		start()
		submit()
		begin()
		step(func(k task.Task) (task.Task, error) { return s.Complete(ctx, alice, id, k.Version, "ok") })
	case task.Blocked:
		step(func(k task.Task) (task.Task, error) { return s.Block(ctx, alice, id, k.Version, "stuck") })
	case task.Cancelled:
		step(func(k task.Task) (task.Task, error) { return s.Cancel(ctx, alice, id, k.Version, "no") })
	default:
		t.Fatalf("unknown state %q", want)
	}
	if tk.State != want {
		t.Fatalf("reached %s, wanted %s", tk.State, want)
	}
	return tk
}

// The expected table is written out independently of the implementation.
var wantTransitions = map[task.State][]task.State{
	task.Recorded:    {task.Routed, task.Waiting, task.Blocked, task.Cancelled},
	task.Waiting:     {task.Recorded, task.Cancelled},
	task.Routed:      {task.Running, task.Blocked, task.Cancelled},
	task.Running:     {task.NeedsReview, task.Routed, task.Blocked, task.Cancelled},
	task.NeedsReview: {task.InReview, task.Cancelled},
	task.InReview:    {task.Done, task.Routed, task.Blocked, task.Cancelled},
	task.Blocked:     {task.Routed, task.Cancelled},
}

func TestTransitionTableExhaustive(t *testing.T) {
	all := task.States()
	if len(all) != 9 {
		t.Fatalf("expected 9 states, got %v", all)
	}
	legal := 0
	for _, from := range all {
		allowed := map[task.State]bool{}
		for _, to := range wantTransitions[from] {
			allowed[to] = true
			legal++
		}
		for _, to := range all {
			if got := task.CanTransition(from, to); got != allowed[to] {
				t.Errorf("CanTransition(%s,%s)=%v, want %v", from, to, got, allowed[to])
			}
		}
		if task.IsTerminal(from) != (from == task.Done || from == task.Cancelled) {
			t.Errorf("IsTerminal(%s) wrong", from)
		}
	}
	if legal != 21 {
		t.Fatalf("test table drifted: %d legal moves", legal)
	}
	for _, bad := range []task.State{"", "unknown"} {
		for _, s := range all {
			if task.CanTransition(bad, s) || task.CanTransition(s, bad) {
				t.Errorf("accepted unknown state %q", bad)
			}
		}
		if task.ValidState(bad) || task.IsTerminal(bad) {
			t.Errorf("%q treated as a state", bad)
		}
	}
}

// methods lists every write method with the states it may start from.
var methods = []struct {
	name string
	from []task.State
	call func(*task.Service, string, uint64) (task.Task, error)
}{
	{"Route", []task.State{task.Recorded}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.Route(ctx, alice, id, v, assign("coder-a"))
	}},
	{"Start", []task.State{task.Routed}, func(s *task.Service, id string, v uint64) (task.Task, error) { return s.Start(ctx, alice, id, v, "") }},
	{"SubmitForReview", []task.State{task.Running}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.SubmitForReview(ctx, alice, id, v, "")
	}},
	{"BeginReview", []task.State{task.NeedsReview}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.BeginReview(ctx, alice, id, v, "")
	}},
	{"Complete", []task.State{task.InReview}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.Complete(ctx, alice, id, v, "")
	}},
	{"RequestChanges", []task.State{task.InReview}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.RequestChanges(ctx, alice, id, v, "fix", assign("coder-a"))
	}},
	{"Fail", []task.State{task.Running}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.Fail(ctx, alice, id, v, "boom", assign("coder-b", "coder-a"))
	}},
	{"Block", []task.State{task.Recorded, task.Routed, task.Running, task.InReview}, func(s *task.Service, id string, v uint64) (task.Task, error) { return s.Block(ctx, alice, id, v, "") }},
	{"Unblock", []task.State{task.Blocked}, func(s *task.Service, id string, v uint64) (task.Task, error) {
		return s.Unblock(ctx, alice, id, v, "ok", assign("coder-b"))
	}},
	{"Wait", []task.State{task.Recorded}, func(s *task.Service, id string, v uint64) (task.Task, error) { return s.Wait(ctx, alice, id, v, "") }},
	{"Resume", []task.State{task.Waiting}, func(s *task.Service, id string, v uint64) (task.Task, error) { return s.Resume(ctx, alice, id, v, "") }},
	{"Cancel", []task.State{task.Recorded, task.Waiting, task.Routed, task.Running, task.NeedsReview, task.InReview, task.Blocked}, func(s *task.Service, id string, v uint64) (task.Task, error) { return s.Cancel(ctx, alice, id, v, "") }},
}

// Every method from every state: it succeeds exactly from its listed states
// and then lands on a state the table allows; everywhere else it is a conflict
// that leaves the task untouched.
func TestEveryMethodFromEveryState(t *testing.T) {
	for _, m := range methods {
		for _, from := range task.States() {
			t.Run(m.name+"/"+string(from), func(t *testing.T) {
				s := newService()
				before := reach(t, s, "t1", from)
				after, err := m.call(s, "t1", before.Version)
				ok := false
				for _, f := range m.from {
					ok = ok || f == from
				}
				if !ok {
					if !errors.Is(err, control.ErrConflict) {
						t.Fatalf("err = %v, want conflict", err)
					}
					if now, _ := s.Get(ctx, alice, "t1"); now != before {
						t.Fatalf("rejected call changed task: %+v", now)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if !task.CanTransition(from, after.State) || after.Version != before.Version+1 {
					t.Fatalf("%s -> %s at version %d is not an allowed step", from, after.State, after.Version)
				}
			})
		}
	}
}

func TestRetryLimitBlocksAndReroutesWithExclusions(t *testing.T) {
	s := newService()
	tk, err := s.Create(ctx, alice, task.CreateInput{ID: "t1", Title: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	tk, err = s.Route(ctx, alice, "t1", tk.Version, assign("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	crew := []string{"coder-a", "coder-b", "coder-c"}
	for i := 1; i < task.MaxAttempts; i++ {
		if tk, err = s.Start(ctx, alice, "t1", tk.Version, ""); err != nil {
			t.Fatal(err)
		}
		// Leaving the failed assignee out of Excluded is rejected and changes nothing.
		before := tk
		if _, err = s.Fail(ctx, alice, "t1", tk.Version, "boom", assign(crew[i])); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("attempt %d: reroute without excluding %s: %v", i, tk.Assignee, err)
		}
		if now, _ := s.Get(ctx, alice, "t1"); now != before {
			t.Fatal("rejected Fail changed the task")
		}
		if tk, err = s.Fail(ctx, alice, "t1", tk.Version, "boom", assign(crew[i], crew[:i]...)); err != nil {
			t.Fatal(err)
		}
		if tk.State != task.Routed || tk.Attempt != i+1 || tk.Assignee != crew[i] {
			t.Fatalf("after failure %d: %+v", i, tk)
		}
	}
	if tk, err = s.Start(ctx, alice, "t1", tk.Version, ""); err != nil {
		t.Fatal(err)
	}
	// The last allowed failure blocks the task; the supplied assignment is not used.
	if tk, err = s.Fail(ctx, alice, "t1", tk.Version, "boom", task.Assignment{}); err != nil || tk.State != task.Blocked {
		t.Fatalf("expected blocked: %+v %v", tk, err)
	}
	as, err := s.Assignments(ctx, alice, "t1")
	if err != nil || len(as) != task.MaxAttempts {
		t.Fatalf("assignments: %d %v", len(as), err)
	}
	for i, a := range as {
		if a.Attempt != i+1 || a.TaskID != "t1" || a.Assignee != crew[i] || len(a.Excluded) != i {
			t.Fatalf("assignment %d: %+v", i, a)
		}
	}
	// The new assignee may not be on the exclusion list itself.
	s2 := newService()
	k := reach(t, s2, "t2", task.Running)
	if _, err = s2.Fail(ctx, alice, "t2", k.Version, "boom", assign("coder-a", "coder-a")); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("assignee in own exclusion list: %v", err)
	}
}

func TestReviewCycleLimit(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.InReview)
	for i := 1; i <= task.MaxReviewCycles; i++ {
		var err error
		if tk, err = s.RequestChanges(ctx, alice, "t1", tk.Version, "again", assign("coder-a")); err != nil || tk.State != task.Routed || tk.ReviewCycles != i {
			t.Fatalf("cycle %d: %+v %v", i, tk, err)
		}
		for _, step := range []func() (task.Task, error){
			func() (task.Task, error) { return s.Start(ctx, alice, "t1", tk.Version, "") },
			func() (task.Task, error) { return s.SubmitForReview(ctx, alice, "t1", tk.Version, "") },
			func() (task.Task, error) { return s.BeginReview(ctx, alice, "t1", tk.Version, "") },
		} {
			if tk, err = step(); err != nil {
				t.Fatal(err)
			}
		}
	}
	tk, err := s.RequestChanges(ctx, alice, "t1", tk.Version, "still bad", task.Assignment{})
	if err != nil || tk.State != task.Blocked || tk.ReviewCycles != task.MaxReviewCycles {
		t.Fatalf("expected blocked after the limit: %+v %v", tk, err)
	}
	// A human release refills both budgets and starts a new attempt.
	attempt := tk.Attempt
	tk, err = s.Unblock(ctx, alice, "t1", tk.Version, "reviewed manually", assign("coder-c"))
	if err != nil || tk.State != task.Routed || tk.ReviewCycles != 0 || tk.Failures != 0 || tk.Attempt != attempt+1 {
		t.Fatalf("unblock: %+v %v", tk, err)
	}
}

func TestReasonAndAssignmentValidation(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.Recorded)
	long := strings.Repeat("x", task.MaxReasonBytes+1)
	if _, err := s.Block(ctx, alice, "t1", tk.Version, long); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("1001-byte reason: %v", err)
	}
	if _, err := s.Cancel(ctx, alice, "t1", tk.Version, "\xff"); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("invalid UTF-8 reason: %v", err)
	}
	bad := []task.Assignment{
		{Assignee: "coder-a", Basis: task.BasisRule, Reason: long},
		{Assignee: "coder-a", Basis: "magic"},
		{Assignee: "coder-a", Basis: task.BasisLLM},
		{Assignee: "coder-a", Basis: task.BasisRule, Model: "m"},
		{Assignee: "bad handle", Basis: task.BasisRule},
		{Assignee: "coder-a", Basis: task.BasisRule, Candidates: []string{"coder-b"}},
		{Assignee: "coder-a", Basis: task.BasisRule, Candidates: []string{"coder-a", "coder-a"}},
		{Assignee: "coder-a", Basis: task.BasisRule, Excluded: []string{"coder-a"}},
		{Assignee: "coder-a", Basis: task.BasisRule, Excluded: make([]string, task.MaxHandles+1)},
	}
	for i, a := range bad {
		if _, err := s.Route(ctx, alice, "t1", tk.Version, a); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("bad assignment %d accepted: %v", i, err)
		}
	}
	if now, _ := s.Get(ctx, alice, "t1"); now != tk {
		t.Fatalf("rejected input changed the task: %+v", now)
	}
	// Exactly 1000 bytes and a recorded model are fine.
	ok := task.Assignment{Assignee: "coder-a", Basis: task.BasisLLM, Model: "m-1", Reason: strings.Repeat("y", task.MaxReasonBytes)}
	if _, err := s.Route(ctx, alice, "t1", tk.Version, ok); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, alice, task.CreateInput{ID: "t2", Title: ""}); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("empty title: %v", err)
	}
	if _, err := s.Create(ctx, alice, task.CreateInput{ID: "bad id", Title: "x"}); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := s.Create(ctx, alice, task.CreateInput{ID: "t1", Title: "again"}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("duplicate id: %v", err)
	}
}

func TestCASConflict(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.Recorded)
	if _, err := s.Route(ctx, alice, "t1", tk.Version, assign("coder-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Route(ctx, alice, "t1", tk.Version, assign("coder-b")); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := s.Cancel(ctx, alice, "t1", tk.Version+5, ""); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("future version: %v", err)
	}
	if _, err := s.Cancel(ctx, alice, "t1", 0, ""); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("zero version: %v", err)
	}
}

func TestOwnerAndScopeIsolation(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.Recorded)
	for _, m := range methods {
		if _, err := callAs(s, bob, m.name, "t1", tk.Version); !errors.Is(err, control.ErrDenied) {
			t.Errorf("%s as another owner: %v", m.name, err)
		}
		if _, err := callAs(s, other, m.name, "t1", tk.Version); !errors.Is(err, control.ErrNotFound) {
			t.Errorf("%s from another scope: %v", m.name, err)
		}
	}
	if _, err := s.Get(ctx, bob, "t1"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("get as another owner: %v", err)
	}
	if _, err := s.Get(ctx, other, "t1"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("get from another scope: %v", err)
	}
	if _, err := s.Events(ctx, bob, "t1"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("events as another owner: %v", err)
	}
	if _, err := s.Assignments(ctx, other, "t1"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("assignments from another scope: %v", err)
	}
	if now, _ := s.Get(ctx, alice, "t1"); now != tk {
		t.Fatalf("denied calls changed the task: %+v", now)
	}
	// The same id may exist independently in another scope.
	if _, err := s.Create(ctx, other, task.CreateInput{ID: "t1", Title: "elsewhere"}); err != nil {
		t.Fatal(err)
	}
}

func callAs(s *task.Service, p control.Principal, name, id string, v uint64) (task.Task, error) {
	a := assign("coder-a")
	switch name {
	case "Route":
		return s.Route(ctx, p, id, v, a)
	case "Start":
		return s.Start(ctx, p, id, v, "")
	case "SubmitForReview":
		return s.SubmitForReview(ctx, p, id, v, "")
	case "BeginReview":
		return s.BeginReview(ctx, p, id, v, "")
	case "Complete":
		return s.Complete(ctx, p, id, v, "")
	case "RequestChanges":
		return s.RequestChanges(ctx, p, id, v, "", a)
	case "Fail":
		return s.Fail(ctx, p, id, v, "", assign("coder-b", "coder-a"))
	case "Block":
		return s.Block(ctx, p, id, v, "")
	case "Unblock":
		return s.Unblock(ctx, p, id, v, "", a)
	case "Wait":
		return s.Wait(ctx, p, id, v, "")
	case "Resume":
		return s.Resume(ctx, p, id, v, "")
	case "Cancel":
		return s.Cancel(ctx, p, id, v, "")
	}
	panic(name)
}

func TestEventsRecordEveryTransitionInOrder(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.Recorded)
	steps := []struct {
		to      task.State
		attempt int
		reason  string
		do      func(v uint64) (task.Task, error)
	}{
		{task.Waiting, 0, "wait for input", func(v uint64) (task.Task, error) { return s.Wait(ctx, alice, "t1", v, "wait for input") }},
		{task.Recorded, 0, "input arrived", func(v uint64) (task.Task, error) { return s.Resume(ctx, alice, "t1", v, "input arrived") }},
		{task.Routed, 1, "rule: coder-a", func(v uint64) (task.Task, error) { return s.Route(ctx, alice, "t1", v, assign("coder-a")) }},
		{task.Running, 1, "go", func(v uint64) (task.Task, error) { return s.Start(ctx, alice, "t1", v, "go") }},
		{task.Routed, 2, "crashed", func(v uint64) (task.Task, error) {
			return s.Fail(ctx, alice, "t1", v, "crashed", assign("coder-b", "coder-a"))
		}},
		{task.Running, 2, "retry", func(v uint64) (task.Task, error) { return s.Start(ctx, alice, "t1", v, "retry") }},
		{task.NeedsReview, 2, "submitted", func(v uint64) (task.Task, error) { return s.SubmitForReview(ctx, alice, "t1", v, "submitted") }},
		{task.InReview, 2, "reviewing", func(v uint64) (task.Task, error) { return s.BeginReview(ctx, alice, "t1", v, "reviewing") }},
		{task.Routed, 3, "needs tests", func(v uint64) (task.Task, error) {
			return s.RequestChanges(ctx, alice, "t1", v, "needs tests", assign("coder-b"))
		}},
		{task.Blocked, 3, "no environment", func(v uint64) (task.Task, error) { return s.Block(ctx, alice, "t1", v, "no environment") }},
		{task.Routed, 4, "fixed", func(v uint64) (task.Task, error) { return s.Unblock(ctx, alice, "t1", v, "fixed", assign("coder-c")) }},
		{task.Cancelled, 4, "dropped", func(v uint64) (task.Task, error) { return s.Cancel(ctx, alice, "t1", v, "dropped") }},
	}
	want := []task.Event{{TaskID: "t1", Seq: 1, To: task.Recorded, Actor: "alice"}}
	prev, last := task.Recorded, tk
	for i, st := range steps {
		var err error
		if last, err = st.do(last.Version); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		// Routing steps carry the method's reason except Route, which uses the decision's.
		reason := st.reason
		want = append(want, task.Event{TaskID: "t1", Seq: uint64(i + 2), From: prev, To: st.to, Attempt: st.attempt, Actor: "alice", Reason: reason})
		prev = st.to
	}
	got, err := s.Events(ctx, alice, "t1")
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d events, want %d (%v)", len(got), len(want), err)
	}
	var lastAt time.Time
	for i := range want {
		g := got[i]
		if !g.At.After(lastAt) {
			t.Errorf("event %d not after the previous one", i)
		}
		lastAt = g.At
		g.At = time.Time{}
		if g != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, g, want[i])
		}
	}
	as, _ := s.Assignments(ctx, alice, "t1")
	if len(as) != 4 {
		t.Fatalf("expected an assignment for each of the 4 routings, got %d", len(as))
	}
}

func TestConcurrentRouteHasOneWinner(t *testing.T) {
	s := newService()
	tk := reach(t, s, "t1", task.Recorded)
	const n = 16
	var wg sync.WaitGroup
	var wins, conflicts atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := s.Route(ctx, alice, "t1", tk.Version, assign([]string{"coder-a", "coder-b", "coder-c"}[i%3])); {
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
	if as, _ := s.Assignments(ctx, alice, "t1"); len(as) != 1 {
		t.Fatalf("%d assignments recorded", len(as))
	}
}

func TestListByStateFiltersByOwnerStateAndLimit(t *testing.T) {
	s := newService()
	reach(t, s, "a", task.Recorded)
	reach(t, s, "b", task.Running)
	reach(t, s, "c", task.Recorded)
	if _, err := s.Create(ctx, bob, task.CreateInput{ID: "bobs", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	ids := func(limit int, states ...task.State) []string {
		list, err := s.ListByState(ctx, alice, limit, states...)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, tk := range list {
			out = append(out, tk.ID)
		}
		return out
	}
	if got := ids(10, task.Recorded); strings.Join(got, ",") != "a,c" {
		t.Fatalf("recorded: %v", got)
	}
	if got := ids(10, task.Running, task.Recorded); strings.Join(got, ",") != "a,b,c" { // least recently updated first
		t.Fatalf("running+recorded: %v", got)
	}
	if got := ids(1, task.Recorded, task.Running); strings.Join(got, ",") != "a" {
		t.Fatalf("limit: %v", got)
	}
	if list, err := s.ListUpdatedSince(ctx, alice, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 10, task.Recorded, task.Running); err != nil || len(list) != 0 {
		t.Fatalf("since in the future: %v %v", list, err)
	}
	if got := ids(10, task.Done); len(got) != 0 {
		t.Fatalf("done: %v", got)
	}
	for _, bad := range []func() error{
		func() error { _, err := s.ListByState(ctx, alice, 10); return err },
		func() error { _, err := s.ListByState(ctx, alice, 0, task.Recorded); return err },
		func() error { _, err := s.ListByState(ctx, alice, task.MaxListTasks+1, task.Recorded); return err },
		func() error { _, err := s.ListByState(ctx, alice, 10, task.State("x")); return err },
		func() error { _, err := s.ListByState(ctx, control.Principal{}, 10, task.Recorded); return err },
	} {
		if err := bad(); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("bad list accepted: %v", err)
		}
	}
}
