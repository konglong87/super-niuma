package sqlitestore

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/eventbus"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// promptDowngradeToV5 turns a freshly opened store's file into what a
// version-5 database looked like: no prompt table and user_version 5.
func promptDowngradeToV5(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_prompts", "PRAGMA user_version=5"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV5AddsPromptTableAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	at := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	order, created, err := s.Create(ctx, "v5-key", workorder.WorkOrder{ID: "old-order", Title: "Old", Objective: "PRIVATE objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	history, err := s.ReadEvents(ctx, eventbus.LocalScope, 0, 100)
	if err != nil || len(history) == 0 {
		t.Fatalf("seed history: %v %v", history, err)
	}
	b := newBot(t, botService(s), botAlice, "coder-a")
	tasks := taskService(s)
	tk := newTask(t, tasks, "old-task")
	tk, err = tasks.Route(ctx, taskAlice, "old-task", tk.Version, decision("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	taskEvents, err := tasks.Events(ctx, taskAlice, "old-task")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	promptDowngradeToV5(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v5 -> v6: %v", err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d %v", version, err)
	}
	loaded, err := s.Get(ctx, order.ID)
	if err != nil || !reflect.DeepEqual(order, loaded) {
		t.Fatalf("old order changed: %+v %v", loaded, err)
	}
	replayed, err := s.ReadEvents(ctx, eventbus.LocalScope, 0, 100)
	if err != nil || !reflect.DeepEqual(history, replayed) {
		t.Fatal("old bus history changed")
	}
	if got, err := botService(s).Get(ctx, botAlice, "coder-a"); err != nil || got != b {
		t.Fatalf("old bot changed: %+v %v", got, err)
	}
	tasks = taskService(s)
	if got, err := tasks.Get(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(tk, got) {
		t.Fatalf("old task changed: %+v %v", got, err)
	}
	if got, err := tasks.Events(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(taskEvents, got) {
		t.Fatalf("old task events changed: %+v %v", got, err)
	}
	// The upgraded database starts with no prompts and accepts them.
	svc, _ := promptService(s)
	if list, err := svc.List(ctx, promptAlice, true); err != nil || len(list) != 0 {
		t.Fatalf("prompts not empty: %+v %v", list, err)
	}
	newSkill(t, svc, promptAlice, "review")
	newRoutine(t, svc, promptAlice, "nightly", "0 3 * * *")
}

func TestFreshDatabaseHasPromptTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range promptSchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	svc, _ := promptService(s)
	p := newRoutine(t, svc, promptAlice, "keep-me", "0 3 * * *")
	s.Close()
	// Reopening a v6 database must not touch its prompts.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	svc, _ = promptService(s)
	got, err := svc.Get(ctx, promptAlice, p.ID)
	if err != nil || got != p {
		t.Fatalf("prompt changed on reopen: %+v %v", got, err)
	}
	if _, err = s.db.Exec("DROP TABLE super_prompts"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v6 database that lacks the prompt table")
	}
}

func TestPromptMigrationIsRepeatableAndEnforcesShape(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, _ := promptService(s)
	r := newRoutine(t, svc, promptAlice, "nightly", "0 3 * * *")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The store has one connection, so the transaction must end before prompts are read.
	if err = migratePrompts(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migratePrompts: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Get(ctx, promptAlice, r.ID); err != nil || got != r {
		t.Fatalf("existing prompt lost: %+v %v", got, err)
	}
	// The table itself rejects a routine without a bot and a skill with a schedule.
	ms := time.Now().UnixMilli()
	for label, q := range map[string]string{
		"routine without bot": "INSERT INTO super_prompts(scope,id,owner,name,kind,bot_handle,body,schedule,enabled,version,created_at_ms,updated_at_ms) VALUES('team','prm-x1','alice','no-bot','routine','','b','* * * * *',1,1,?,?)",
		"skill with schedule": "INSERT INTO super_prompts(scope,id,owner,name,kind,bot_handle,body,schedule,enabled,version,created_at_ms,updated_at_ms) VALUES('team','prm-x2','alice','sched-skill','skill','','b','* * * * *',1,1,?,?)",
		"oversize body":       "INSERT INTO super_prompts(scope,id,owner,name,kind,bot_handle,body,schedule,enabled,version,created_at_ms,updated_at_ms) VALUES('team','prm-x3','alice','big-body','skill','',hex(zeroblob(9000)),'',1,1,?,?)",
	} {
		if _, err = s.db.Exec(q, ms, ms); err == nil {
			t.Errorf("%s accepted", label)
		}
	}
}
