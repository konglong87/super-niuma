package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

var runAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func runLink(taskID string, attempt int, kind taskflow.Kind, runID string) taskflow.Link {
	return taskflow.Link{TaskID: taskID, Attempt: attempt, Kind: kind, RunID: runID, CreatedAt: runAt}
}

func TestTaskRunLinksAreUniquePerSlotAndPerRun(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	newTask(t, taskService(s), "t2")

	l, err := s.InsertLink(ctx, "team", runLink("t1", 1, taskflow.KindWorker, "run-a"))
	if err != nil || l.RunID != "run-a" {
		t.Fatalf("%+v %v", l, err)
	}
	// A replay of the same slot returns the stored row, whatever run it names.
	again, err := s.InsertLink(ctx, "team", runLink("t1", 1, taskflow.KindWorker, "run-other"))
	if err != nil || again.RunID != "run-a" {
		t.Fatalf("replay: %+v %v", again, err)
	}
	// The same slot for the review kind and the next attempt are free.
	for _, next := range []taskflow.Link{runLink("t1", 1, taskflow.KindReview, "run-b"), runLink("t1", 2, taskflow.KindWorker, "run-c")} {
		if _, err = s.InsertLink(ctx, "team", next); err != nil {
			t.Fatalf("%+v: %v", next, err)
		}
	}
	// One run cannot serve two slots, in this task or another.
	for _, dup := range []taskflow.Link{runLink("t1", 3, taskflow.KindWorker, "run-a"), runLink("t2", 1, taskflow.KindWorker, "run-b")} {
		if _, err = s.InsertLink(ctx, "team", dup); !errors.Is(err, control.ErrConflict) {
			t.Fatalf("%+v: %v", dup, err)
		}
	}
	// The same run id is fine in another scope, but its task must exist there.
	if _, err = s.InsertLink(ctx, "elsewhere", runLink("t1", 1, taskflow.KindWorker, "run-a")); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("link for a task of another scope: %v", err)
	}
	if _, err = s.InsertLink(ctx, "team", runLink("ghost", 1, taskflow.KindWorker, "run-z")); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("link for a missing task: %v", err)
	}
	if _, err = s.InsertLink(ctx, "team", runLink("t1", 0, taskflow.KindWorker, "run-z")); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("attempt 0: %v", err)
	}
	if _, err = s.InsertLink(ctx, "team", runLink("t1", 4, "audit", "run-z")); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("unknown kind: %v", err)
	}

	// The schema itself refuses what the code would not write.
	insert := `INSERT INTO super_task_runs(scope,task_id,attempt,kind,run_id,findings_json,created_at_ms) VALUES(?,?,?,?,?,?,1)`
	for name, args := range map[string][]any{
		"duplicate slot":    {"team", "t1", 1, "worker", "run-new", "[]"},
		"duplicate run":     {"team", "t2", 1, "worker", "run-a", "[]"},
		"bad kind":          {"team", "t2", 1, "other", "run-n", "[]"},
		"attempt zero":      {"team", "t2", 0, "worker", "run-n", "[]"},
		"bad findings json": {"team", "t2", 1, "worker", "run-n", "{"},
		"orphan":            {"team", "nobody", 1, "worker", "run-n", "[]"},
	} {
		if _, err = s.db.Exec(insert, args...); err == nil {
			t.Errorf("%s accepted by the schema", name)
		}
	}
	links, err := s.Links(ctx, "team", "t1")
	if err != nil || len(links) != 3 {
		t.Fatalf("%+v %v", links, err)
	}
	order := []string{}
	for _, l := range links {
		order = append(order, fmt.Sprintf("%d/%s", l.Attempt, l.Kind))
	}
	if !reflect.DeepEqual(order, []string{"1/worker", "1/review", "2/worker"}) {
		t.Fatalf("order %v", order)
	}
}

func TestTaskRunFindingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	newTask(t, taskService(s), "t1")
	if _, err := s.InsertLink(ctx, "team", runLink("t1", 1, taskflow.KindReview, "run-r")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFindings(ctx, "team", "t1", 2, taskflow.KindReview, []taskflow.Finding{{Summary: "x"}}); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("findings on a missing link: %v", err)
	}
	if err := s.SetFindings(ctx, "team", "t1", 1, taskflow.KindWorker, nil); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("findings on a worker link: %v", err)
	}
	want := []taskflow.Finding{{Summary: "fix the loop"}, {Summary: "añadir pruebas"}}
	for i := 0; i < 2; i++ { // repeating is harmless
		if err := s.SetFindings(ctx, "team", "t1", 1, taskflow.KindReview, want); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetFindings(ctx, "team", "t1", 1, taskflow.KindReview, []taskflow.Finding{{Summary: ""}}); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("empty finding: %v", err)
	}
	s.Close()
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	l, err := s2.GetLink(ctx, "team", "t1", 1, taskflow.KindReview)
	if err != nil || !reflect.DeepEqual(l.Findings, want) || l.RunID != "run-r" || !l.CreatedAt.Equal(runAt) {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err = s2.GetLink(ctx, "team", "t1", 1, taskflow.KindWorker); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("missing link: %v", err)
	}
}

func TestTaskInputsInsertOnceAndUpdate(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	first, err := s.InsertInput(ctx, "team", taskflow.Input{TaskID: "t1", Text: "original", Handle: "alpha"})
	if err != nil || first.Text != "original" {
		t.Fatalf("%+v %v", first, err)
	}
	again, err := s.InsertInput(ctx, "team", taskflow.Input{TaskID: "t1", Text: "changed"})
	if err != nil || again.Text != "original" || again.Handle != "alpha" {
		t.Fatalf("insert replaced the stored input: %+v %v", again, err)
	}
	if err = s.UpdateInput(ctx, "team", taskflow.Input{TaskID: "t1", Text: "changed", Clarify: true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetInput(ctx, "team", "t1")
	if err != nil || got.Text != "changed" || got.Handle != "" || !got.Clarify {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = s.GetInput(ctx, "elsewhere", "t1"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("scope leak: %v", err)
	}
	if err = s.UpdateInput(ctx, "team", taskflow.Input{TaskID: "none", Text: "x"}); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("update of a missing input: %v", err)
	}
	for _, bad := range []taskflow.Input{{TaskID: "t2", Text: ""}, {TaskID: "t2", Text: strings.Repeat("a", taskflow.MaxTextBytes+1)}, {TaskID: "bad id", Text: "x"}} {
		if _, err = s.InsertInput(ctx, "team", bad); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("%q: %v", bad.TaskID, err)
		}
	}
}

func TestListTasksByState(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)
	for _, id := range []string{"a", "b", "c", "d"} {
		newTask(t, svc, id)
	}
	b, _ := svc.Get(ctx, taskAlice, "b")
	if _, err := svc.Route(ctx, taskAlice, "b", b.Version, decision("coder-a")); err != nil {
		t.Fatal(err)
	}
	d, _ := svc.Get(ctx, taskAlice, "d")
	if _, err := svc.Cancel(ctx, taskAlice, "d", d.Version, "no"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, taskBob, task.CreateInput{ID: "bobs", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	ids := func(list []task.Task, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tk := range list {
			out = append(out, tk.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(svc.ListByState(ctx, taskAlice, 10, task.Recorded)); got != "a,c" {
		t.Fatalf("recorded: %s", got)
	}
	if got := ids(svc.ListByState(ctx, taskAlice, 10, task.Recorded, task.Routed)); got != "a,c,b" { // least recently updated first
		t.Fatalf("open: %s", got)
	}
	if got := ids(svc.ListByState(ctx, taskAlice, 1, task.Recorded, task.Routed)); got != "a" {
		t.Fatalf("limit: %s", got)
	}
	if got := ids(svc.ListByState(ctx, taskBob, 10, task.Recorded)); got != "bobs" {
		t.Fatalf("bob: %s", got)
	}
	if got := ids(svc.ListByState(ctx, taskOther, 10, task.Recorded)); got != "" {
		t.Fatalf("another scope: %s", got)
	}
	// since keeps only tasks updated at or after it: "b" was touched last.
	bt, _ := svc.Get(ctx, taskAlice, "b")
	if got := ids(svc.ListUpdatedSince(ctx, taskAlice, bt.UpdatedAt, 10, task.Recorded, task.Routed)); got != "b" {
		t.Fatalf("since b: %s", got)
	}
	if got := ids(svc.ListUpdatedSince(ctx, taskAlice, bt.UpdatedAt.Add(time.Millisecond), 10, task.Recorded, task.Routed)); got != "" {
		t.Fatalf("since after b: %s", got)
	}
	if got := ids(svc.ListUpdatedSince(ctx, taskAlice, time.Time{}, 10, task.Cancelled)); got != "d" {
		t.Fatalf("cancelled: %s", got)
	}
	for _, bad := range []func() ([]task.Task, error){
		func() ([]task.Task, error) { return svc.ListByState(ctx, taskAlice, 10) },
		func() ([]task.Task, error) { return svc.ListByState(ctx, taskAlice, 0, task.Recorded) },
		func() ([]task.Task, error) {
			return svc.ListByState(ctx, taskAlice, task.MaxListTasks+1, task.Recorded)
		},
		func() ([]task.Task, error) { return svc.ListByState(ctx, taskAlice, 10, task.State("bogus")) },
		func() ([]task.Task, error) { return svc.ListByState(ctx, control.Principal{}, 10, task.Recorded) },
	} {
		if _, err := bad(); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("bad list accepted: %v", err)
		}
	}
}

// downgradeTaskRunsToV4 turns an open store's file into a version-4 database:
// no v5 task-run tables and user_version 4.
func downgradeTaskRunsToV4(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_task_runs", "DROP TABLE super_task_inputs", "PRAGMA user_version=4"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestV4DatabaseUpgradesToV5KeepingOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	svc := taskService(s)
	tk := newTask(t, svc, "old")
	if _, err := svc.Route(ctx, taskAlice, "old", tk.Version, decision("coder-a")); err != nil {
		t.Fatal(err)
	}
	run := createControlRun(t, s, controlFixture("legacy-run", "scope-a", "/work/tree", true))
	events, _ := svc.Events(ctx, taskAlice, "old")
	assigns, _ := svc.Assignments(ctx, taskAlice, "old")
	s.Close()
	downgradeTaskRunsToV4(t, path)

	up, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("v4 -> v5: %v", err)
	}
	defer up.Close()
	var version int
	if err = up.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion || schemaVersion < 5 {
		t.Fatalf("user_version %d %v", version, err)
	}
	svc2 := taskService(up)
	if got, err := svc2.Get(ctx, taskAlice, "old"); err != nil || got.State != task.Routed || got.Assignee != "coder-a" {
		t.Fatalf("task lost: %+v %v", got, err)
	}
	if got, _ := svc2.Events(ctx, taskAlice, "old"); !reflect.DeepEqual(got, events) {
		t.Fatalf("events changed: %+v", got)
	}
	if got, _ := svc2.Assignments(ctx, taskAlice, "old"); !reflect.DeepEqual(got, assigns) {
		t.Fatalf("assignments changed: %+v", got)
	}
	if got, err := up.GetRun(ctx, run.Scope, run.ID); err != nil || got.ID != run.ID {
		t.Fatalf("control run lost: %v", err)
	}
	// The old task can now be driven by the task flow's tables.
	if _, err = up.InsertInput(ctx, "team", taskflow.Input{TaskID: "old", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err = up.InsertLink(ctx, "team", runLink("old", 1, taskflow.KindWorker, "run-1")); err != nil {
		t.Fatal(err)
	}
}

func TestTaskRunTablesAreProbedAndNeverSilentlyRepaired(t *testing.T) {
	ctx := context.Background()
	if len(taskRunSchemaProbes) != 2 {
		t.Fatalf("probes: %v", taskRunSchemaProbes)
	}
	for _, drop := range []string{"super_task_runs", "super_task_inputs"} {
		s, path := openTestStore(t)
		if _, err := s.db.Exec("DROP TABLE " + drop); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if reopened, err := Open(ctx, path); err == nil {
			reopened.Close()
			t.Fatalf("opened a v5 database without %s", drop)
		}
	}
}

// ---- the whole flow over the durable stores

type e2eEngine struct {
	mu   sync.Mutex
	runs map[string]control.Run
}

func (e *e2eEngine) StartWith(_ context.Context, p control.Principal, in control.StartInput) (control.Run, bool, error) {
	key, objective := in.Key, in.Objective
	e.mu.Lock()
	defer e.mu.Unlock()
	if r, ok := e.runs[key]; ok {
		return r, false, nil
	}
	r := control.Run{ID: fmt.Sprintf("run-%d", len(e.runs)+1), Scope: p.Scope, Owner: p.Owner, RequestKey: key, Objective: objective, Status: control.Delivered}
	e.runs[key] = r
	return r, true, nil
}

func (e *e2eEngine) Get(_ context.Context, _ control.Principal, id string) (control.Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.runs {
		if r.ID == id {
			text := "the work"
			if strings.HasSuffix(r.RequestKey, ".review") {
				text = `{"decision":"approve"}`
			}
			r.Jobs = []control.Job{{Spec: control.Node{ID: "n"}, Status: control.JobSucceeded, Result: execution.Result{Text: text}}}
			return r, nil
		}
	}
	return control.Run{}, control.ErrNotFound
}

func (e *e2eEngine) Cancel(context.Context, control.Principal, string, uint64) (control.Run, error) {
	return control.Run{}, control.ErrConflict
}

type e2eAssigner struct{}

func (e2eAssigner) Assign(_ context.Context, _ control.Principal, _, _ string, excluded []string) (task.Assignment, error) {
	return task.Assignment{Assignee: "coder-a", Candidates: []string{"coder-a"}, Excluded: excluded, Basis: task.BasisRule, Reason: "only"}, nil
}

type e2eRoster struct{}

func (e2eRoster) Profile(context.Context, control.Principal, string) (string, error) {
	return "profile-a", nil
}
func (e2eRoster) Reviewer(context.Context, control.Principal) (taskflow.Reviewer, error) {
	return taskflow.Reviewer{Handle: "rev", ProfileID: "profile-r"}, nil
}

func TestTaskFlowRunsOverSQLiteAndSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	engine := &e2eEngine{runs: map[string]control.Run{}}
	var ticks atomic.Int64 // one clock across "restarts", as in a real process
	build := func(st *Store) *taskflow.Service {
		svc, err := taskflow.New(taskflow.Config{
			Tasks: task.NewService(st, func() time.Time { return runAt.Add(time.Duration(ticks.Add(1)) * time.Second) }), Engine: engine, Assigner: e2eAssigner{}, Roster: e2eRoster{}, Store: st,
			Grants: func(context.Context, control.Principal, string) (control.Grant, error) { return control.Grant{}, nil },
			Now:    func() time.Time { return runAt },
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	res, err := build(s).Submit(ctx, taskAlice, taskflow.SubmitInput{ID: "t1", Text: "Write a haiku"})
	if err != nil || res.Task.State != task.InReview {
		t.Fatalf("submit: %+v %v", res, err)
	}
	s.Close() // the process stops with the review Run started
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	svc := build(s)
	if _, err = svc.Submit(ctx, taskAlice, taskflow.SubmitInput{ID: "t1", Text: "Write a haiku"}); err != nil {
		t.Fatalf("resubmit: %v", err)
	}
	if rep, err := svc.Reconcile(ctx, taskAlice); err != nil || rep.Examined != 0 {
		t.Fatalf("a finished task was examined again: %+v %v", rep, err)
	}
	tk, err := taskService(s).Get(ctx, taskAlice, "t1")
	if err != nil || tk.State != task.Done {
		t.Fatalf("%+v %v", tk, err)
	}
	links, err := s.Links(ctx, "team", "t1")
	if err != nil || len(links) != 2 || links[0].Kind != taskflow.KindWorker || links[1].Kind != taskflow.KindReview {
		t.Fatalf("%+v %v", links, err)
	}
	if len(engine.runs) != 2 {
		t.Fatalf("runs started: %d", len(engine.runs))
	}
	var states []task.State
	events, _ := taskService(s).Events(ctx, taskAlice, "t1")
	for _, e := range events {
		states = append(states, e.To)
	}
	if !reflect.DeepEqual(states, []task.State{task.Recorded, task.Routed, task.Running, task.NeedsReview, task.InReview, task.Done}) {
		t.Fatalf("history %v", states)
	}
}
