package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

func retryRow(taskID string, attempt, n int, kind taskflow.Kind, code string) taskflow.Retry {
	return taskflow.Retry{TaskID: taskID, Attempt: attempt, N: n, Kind: kind, SafeCode: code, DueAt: runAt.Add(time.Minute), CreatedAt: runAt}
}

func TestTaskRetriesAreRecordedOnceAndListedInOrder(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	newTask(t, taskService(s), "t2")

	first, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 1, taskflow.KindWorker, "execution_http_rate_limited"))
	if err != nil || first.RunID != "" || !first.DueAt.Equal(runAt.Add(time.Minute)) {
		t.Fatalf("%+v %v", first, err)
	}
	// A replay of the same number returns the stored row, whatever it says.
	again, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 1, taskflow.KindReview, "other_code"))
	if err != nil || !reflect.DeepEqual(again, first) {
		t.Fatalf("replay: %+v %v", again, err)
	}
	for _, r := range []taskflow.Retry{retryRow("t1", 2, 1, taskflow.KindWorker, "a"), retryRow("t1", 1, 2, taskflow.KindReview, "review_verdict_empty"), retryRow("t2", 1, 1, taskflow.KindWorker, "b")} {
		if _, err = s.InsertRetry(ctx, "team", r); err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
	}
	got, err := s.Retries(ctx, "team", "t1")
	if err != nil || len(got) != 3 || got[0].N != 1 || got[0].Attempt != 1 || got[1].N != 2 || got[1].Kind != taskflow.KindReview || got[2].Attempt != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if none, err := s.Retries(ctx, "team", "ghost"); err != nil || len(none) != 0 {
		t.Fatalf("%+v %v", none, err)
	}
	if other, err := s.Retries(ctx, "elsewhere", "t1"); err != nil || len(other) != 0 {
		t.Fatalf("another scope sees retries: %+v %v", other, err)
	}

	for _, bad := range []taskflow.Retry{
		retryRow("t1", 0, 1, taskflow.KindWorker, "a"),
		retryRow("t1", 1, 0, taskflow.KindWorker, "a"),
		retryRow("t1", 1, taskflow.MaxRecoverableRetries+1, taskflow.KindWorker, "a"),
		retryRow("t1", 1, 1, "bogus", "a"),
		retryRow("t1", 1, 1, taskflow.KindWorker, "has space"),
		retryRow("t1", 1, 1, taskflow.KindWorker, ""),
		{TaskID: "t1", Attempt: 1, N: 1, Kind: taskflow.KindWorker, SafeCode: "a", CreatedAt: runAt},
	} {
		if _, err = s.InsertRetry(ctx, "team", bad); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	withRun := retryRow("t1", 1, 3, taskflow.KindWorker, "a")
	withRun.RunID = "run-x"
	if _, err = s.InsertRetry(ctx, "team", withRun); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("a retry cannot be inserted already started: %v", err)
	}
	if _, err = s.InsertRetry(ctx, "team", retryRow("ghost", 1, 1, taskflow.KindWorker, "a")); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("retry of a missing task: %v", err)
	}
	if _, err = s.InsertRetry(ctx, "elsewhere", retryRow("t1", 1, 1, taskflow.KindWorker, "a")); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("retry of a task in another scope: %v", err)
	}
}

func TestStartRetryMovesTheLinkAndTheRetryTogether(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	newTask(t, taskService(s), "t2")
	for _, l := range []taskflow.Link{runLink("t1", 1, taskflow.KindWorker, "run-w"), runLink("t1", 1, taskflow.KindReview, "run-r"), runLink("t2", 1, taskflow.KindWorker, "run-other")} {
		if _, err := s.InsertLink(ctx, "team", l); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetFindings(ctx, "team", "t1", 1, taskflow.KindReview, []taskflow.Finding{{Summary: "keep"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 1, taskflow.KindWorker, "execution_unavailable")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 2, taskflow.KindReview, "review_verdict_empty")); err != nil {
		t.Fatal(err)
	}

	l, err := s.StartRetry(ctx, "team", "t1", 1, 1, "run-w1")
	if err != nil || l.RunID != "run-w1" || l.Kind != taskflow.KindWorker {
		t.Fatalf("%+v %v", l, err)
	}
	if got, err := s.GetLink(ctx, "team", "t1", 1, taskflow.KindWorker); err != nil || got.RunID != "run-w1" {
		t.Fatalf("link not moved: %+v %v", got, err)
	}
	if got, err := s.GetLinkByRun(ctx, "team", "run-w1"); err != nil || got.Kind != taskflow.KindWorker || got.TaskID != "t1" {
		t.Fatalf("new run not found by id: %+v %v", got, err)
	}
	if _, err = s.GetLinkByRun(ctx, "team", "run-w"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("the failed run is still linked: %v", err)
	}
	if rs, _ := s.Retries(ctx, "team", "t1"); rs[0].RunID != "run-w1" || rs[1].RunID != "" {
		t.Fatalf("%+v", rs)
	}
	// The review link is untouched, findings and all.
	if got, _ := s.GetLink(ctx, "team", "t1", 1, taskflow.KindReview); got.RunID != "run-r" || len(got.Findings) != 1 {
		t.Fatalf("%+v", got)
	}
	// Repeating it with the same Run changes nothing; another Run is a conflict.
	if again, err := s.StartRetry(ctx, "team", "t1", 1, 1, "run-w1"); err != nil || again.RunID != "run-w1" {
		t.Fatalf("%+v %v", again, err)
	}
	if _, err = s.StartRetry(ctx, "team", "t1", 1, 1, "run-w2"); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("second run for one retry: %v", err)
	}
	// A Run that already serves another slot cannot serve a retry; nothing changes then.
	if _, err = s.StartRetry(ctx, "team", "t1", 1, 2, "run-other"); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("shared run: %v", err)
	}
	if got, _ := s.GetLink(ctx, "team", "t1", 1, taskflow.KindReview); got.RunID != "run-r" {
		t.Fatalf("a refused retry moved the link: %+v", got)
	}
	if rs, _ := s.Retries(ctx, "team", "t1"); rs[1].RunID != "" {
		t.Fatalf("a refused retry was recorded as started: %+v", rs)
	}
	// Unknown retries and bad arguments.
	if _, err = s.StartRetry(ctx, "team", "t1", 1, 3, "run-z"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("missing retry: %v", err)
	}
	for _, bad := range []func() error{
		func() error { _, e := s.StartRetry(ctx, "team", "t1", 0, 1, "run-z"); return e },
		func() error { _, e := s.StartRetry(ctx, "team", "t1", 1, 0, "run-z"); return e },
		func() error { _, e := s.StartRetry(ctx, "team", "t1", 1, 1, ""); return e },
		func() error { _, e := s.StartRetry(ctx, "", "t1", 1, 1, "run-z"); return e },
	} {
		if err = bad(); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("bad call accepted: %v", err)
		}
	}
}

// The retry record is rejected if its attempt has no link to move.
func TestStartRetryNeedsTheLinkOfTheRetry(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	if _, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 1, taskflow.KindWorker, "execution_unavailable")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartRetry(ctx, "team", "t1", 1, 1, "run-z"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if rs, _ := s.Retries(ctx, "team", "t1"); rs[0].RunID != "" {
		t.Fatalf("%+v", rs)
	}
}

func downgradeToV8(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_task_retries", "PRAGMA user_version=8"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV8AddsTaskRetriesAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	tasks := taskService(s)
	tk := newTask(t, tasks, "old-task")
	tk, err := tasks.Route(ctx, taskAlice, "old-task", tk.Version, decision("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertInput(ctx, "team", taskflow.Input{TaskID: "old-task", Text: "old request", Handle: "coder-a", Origin: taskflow.Origin{Chat: "room"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertLink(ctx, "team", runLink("old-task", 1, taskflow.KindWorker, "run-old")); err != nil {
		t.Fatal(err)
	}
	if err = s.ReserveClassifierUsage(ctx, usageScope, usageDay, 5, 5, 100); err != nil {
		t.Fatal(err)
	}
	events, _ := tasks.Events(ctx, taskAlice, "old-task")
	s.Close()
	downgradeToV8(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v8 -> v9: %v", err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion || schemaVersion != 9 {
		t.Fatalf("user_version %d %v", version, err)
	}
	if got, err := taskService(s).Get(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(tk, got) {
		t.Fatalf("old task changed: %+v %v", got, err)
	}
	if got, _ := taskService(s).Events(ctx, taskAlice, "old-task"); !reflect.DeepEqual(got, events) {
		t.Fatalf("events changed: %+v", got)
	}
	if in, err := s.GetInput(ctx, "team", "old-task"); err != nil || in.Text != "old request" || in.Origin.Chat != "room" {
		t.Fatalf("old input changed: %+v %v", in, err)
	}
	if l, err := s.GetLink(ctx, "team", "old-task", 1, taskflow.KindWorker); err != nil || l.RunID != "run-old" {
		t.Fatalf("old link changed: %+v %v", l, err)
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{ReservedInput: 5, ReservedOutput: 5}) {
		t.Fatalf("ledger changed: %+v", got)
	}
	// The old task can now schedule a retry, and reopening keeps it.
	if _, err = s.InsertRetry(ctx, "team", retryRow("old-task", 1, 1, taskflow.KindWorker, "execution_http_rate_limited")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.StartRetry(ctx, "team", "old-task", 1, 1, "run-new"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	again, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if rs, err := again.Retries(ctx, "team", "old-task"); err != nil || len(rs) != 1 || rs[0].RunID != "run-new" {
		t.Fatalf("%+v %v", rs, err)
	}
	if l, _ := again.GetLink(ctx, "team", "old-task", 1, taskflow.KindWorker); l.RunID != "run-new" {
		t.Fatalf("%+v", l)
	}
}

func TestFreshDatabaseHasRetryTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range v9SchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	if _, err := s.db.Exec("DROP TABLE super_task_retries"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v9 database that lacks the retry table")
	}
}

func TestRetryMigrationIsRepeatable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	if _, err := s.InsertRetry(ctx, "team", retryRow("t1", 1, 1, taskflow.KindWorker, "execution_unavailable")); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateV9(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migrateV9: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.Retries(ctx, "team", "t1"); len(rs) != 1 {
		t.Fatalf("retry lost: %+v", rs)
	}
}
