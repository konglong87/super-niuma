package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

func TestTaskInputKeepsOriginAndRefs(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	in := taskflow.Input{TaskID: "t1", Text: "do it", Handle: "coder-a", Origin: taskflow.Origin{Chat: "room-1", User: "user-1"}, Refs: []string{"art-1@2", "art-2@1"}}
	stored, err := s.InsertInput(ctx, "team", in)
	if err != nil || !reflect.DeepEqual(stored, in) {
		t.Fatalf("%+v %v", stored, err)
	}
	// Insert is insert-if-absent: another origin does not overwrite the row.
	other := in
	other.Origin, other.Refs = taskflow.Origin{Chat: "elsewhere"}, nil
	if again, err := s.InsertInput(ctx, "team", other); err != nil || !reflect.DeepEqual(again, in) {
		t.Fatalf("%+v %v", again, err)
	}
	if err = s.UpdateInput(ctx, "team", other); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetInput(ctx, "team", "t1")
	if err != nil || got.Origin != other.Origin || len(got.Refs) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = s.InsertInput(ctx, "team", taskflow.Input{TaskID: "t2", Text: "x", Refs: []string{"not a ref"}}); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("bad ref: %v", err)
	}
}

// v6Downgrade makes a freshly opened store's file look like a version-6
// database: the v7 columns and tables are gone.
func v6Downgrade(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{
		"ALTER TABLE super_task_inputs DROP COLUMN origin_chat",
		"ALTER TABLE super_task_inputs DROP COLUMN origin_user",
		"ALTER TABLE super_task_inputs DROP COLUMN refs_json",
		"DROP TABLE super_task_recalls",
		"DROP TABLE super_proposal_counts",
		"PRAGMA user_version=6",
	} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV6AddsOriginColumnsAndKeepsOldInputs(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	newTask(t, taskService(s), "old-task")
	if _, err := s.InsertInput(ctx, "team", taskflow.Input{TaskID: "old-task", Text: "old request", Handle: "coder-a"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	v6Downgrade(t, path)

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("v6 -> v7: %v", err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d %v", version, err)
	}
	old, err := s.GetInput(ctx, "team", "old-task")
	if err != nil || old.Text != "old request" || old.Handle != "coder-a" || old.Origin != (taskflow.Origin{}) || len(old.Refs) != 0 {
		t.Fatalf("old input changed: %+v %v", old, err)
	}
	// The upgraded database takes the new fields and the new tables.
	if _, err = s.InsertInput(ctx, "team", taskflow.Input{TaskID: "new", Text: "x", Origin: taskflow.Origin{Chat: "room"}, Refs: []string{"a-1@1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.StoreRecall(ctx, "team", "old-task", 1, "text", time.Now()); err != nil {
		t.Fatal(err)
	}
	// Opening it again is a plain open.
	s.Close()
	again, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	again.Close()
}

func TestRecallStaysTheFirstOneStored(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	if _, ok, err := s.GetRecall(ctx, "team", "t1", 1); err != nil || ok {
		t.Fatalf("empty: %v %v", ok, err)
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	first, err := s.StoreRecall(ctx, "team", "t1", 1, "- [global] one\n", at)
	if err != nil || first != "- [global] one\n" {
		t.Fatalf("%q %v", first, err)
	}
	if again, err := s.StoreRecall(ctx, "team", "t1", 1, "different", at); err != nil || again != first {
		t.Fatalf("second writer must see the first text: %q %v", again, err)
	}
	if got, ok, err := s.GetRecall(ctx, "team", "t1", 1); err != nil || !ok || got != first {
		t.Fatalf("%q %v %v", got, ok, err)
	}
	// An empty text is stored too: "nothing to recall" is also an answer to keep.
	if got, err := s.StoreRecall(ctx, "team", "t1", 2, "", at); err != nil || got != "" {
		t.Fatalf("%q %v", got, err)
	}
	if _, ok, _ := s.GetRecall(ctx, "team", "t1", 2); !ok {
		t.Fatal("empty recall not kept")
	}
	// Attempts and scopes are separate.
	if got, ok, _ := s.GetRecall(ctx, "elsewhere", "t1", 1); ok || got != "" {
		t.Fatal("recall leaked across scopes")
	}
}

func TestProposalCountStopsAtTheLimitUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	var granted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.BumpProposal(ctx, "team", "run-1", ProposalMemory, 5)
			if err != nil {
				t.Error(err)
			}
			if ok {
				granted.Add(1)
			}
		}()
	}
	wg.Wait()
	if granted.Load() != 5 {
		t.Fatalf("granted %d, want 5", granted.Load())
	}
	// Each kind and each run has its own count.
	for _, c := range []struct{ run, kind string }{{"run-1", ProposalHandoff}, {"run-2", ProposalMemory}} {
		if ok, err := s.BumpProposal(ctx, "team", c.run, c.kind, 5); err != nil || !ok {
			t.Fatalf("%+v %v %v", c, ok, err)
		}
	}
	if _, err := s.BumpProposal(ctx, "team", "run-1", "other", 5); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestLinkByRunFindsTheAttempt(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newTask(t, taskService(s), "t1")
	if _, err := s.InsertLink(ctx, "team", runLink("t1", 1, taskflow.KindReview, "run-r")); err != nil {
		t.Fatal(err)
	}
	l, err := s.GetLinkByRun(ctx, "team", "run-r")
	if err != nil || l.TaskID != "t1" || l.Kind != taskflow.KindReview || l.Attempt != 1 {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err = s.GetLinkByRun(ctx, "team", "run-none"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown run: %v", err)
	}
	if _, err = s.GetLinkByRun(ctx, "elsewhere", "run-r"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope: %v", err)
	}
}

func TestHandoffsWithoutTaskListsOnlyAcceptedOnesWithNoChild(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := handoffService(s, hoRoster{"team": hoWorkers})
	newTask(t, taskService(s), "parent")
	ok1 := mustPropose(t, svc, hoAlice, hoProposal("parent", "bot-a", "bot-b", 1))
	ok2 := mustPropose(t, svc, hoAlice, hoProposal("parent", "bot-a", "bot-c", 2))
	selfish := mustPropose(t, svc, hoAlice, hoProposal("parent", "bot-a", "bot-a", 3))
	if ok1.State != handoff.StateAccepted || ok2.State != handoff.StateAccepted || selfish.State != handoff.StateRejected {
		t.Fatal("setup")
	}
	got, err := s.ListHandoffsWithoutTask(ctx, "team", 10)
	if err != nil || len(got) != 2 || got[0].ID != ok1.ID || got[1].ID != ok2.ID {
		t.Fatalf("%+v %v", got, err)
	}
	// Once the child task exists the handoff is no longer listed.
	newTask(t, taskService(s), ok1.ChildTask)
	got, err = s.ListHandoffsWithoutTask(ctx, "team", 10)
	if err != nil || len(got) != 1 || got[0].ID != ok2.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if other, err := s.ListHandoffsWithoutTask(ctx, "elsewhere", 10); err != nil || len(other) != 0 {
		t.Fatalf("%+v %v", other, err)
	}
}

func TestListOpenTaskScopes(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := taskService(s)

	got, err := s.ListOpenTaskScopes(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty store: %v %v", got, err)
	}

	create := func(p control.Principal, id string) task.Task {
		t.Helper()
		tk, err := svc.Create(ctx, p, task.CreateInput{ID: id, Title: "title"})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	// "team" holds an open task owned by someone else; "elsewhere" an open one;
	// "gone" only a cancelled one; "later" one that is blocked.
	create(taskBob, "open-1")
	create(taskOther, "open-2")
	cancelled := create(control.Principal{Scope: "gone", Owner: "alice"}, "done-1")
	if _, err := svc.Cancel(ctx, control.Principal{Scope: "gone", Owner: "alice"}, "done-1", cancelled.Version, "no longer needed"); err != nil {
		t.Fatal(err)
	}
	blockedP := control.Principal{Scope: "later", Owner: "alice"}
	blocked := create(blockedP, "blocked-1")
	routed, err := svc.Route(ctx, blockedP, "blocked-1", blocked.Version, decision("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	running, err := svc.Start(ctx, blockedP, "blocked-1", routed.Version, "go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Block(ctx, blockedP, "blocked-1", running.Version, "stuck"); err != nil {
		t.Fatal(err)
	}

	got, err = s.ListOpenTaskScopes(ctx)
	if err != nil || !reflect.DeepEqual(got, []string{"elsewhere", "team"}) {
		t.Fatalf("scopes %v %v", got, err)
	}
}
