package sqlitestore

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/eventbus"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// botDowngradeToV4 turns a freshly opened store's file into what a version-4
// database looked like: no v5 tables and user_version 4.
func botDowngradeToV4(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_bots", "DROP TABLE IF EXISTS super_task_runs", "PRAGMA user_version=4"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV4AddsBotTableAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	at := time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)
	order, created, err := s.Create(ctx, "v4-key", workorder.WorkOrder{ID: "old-order", Title: "Old", Objective: "PRIVATE objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	history, err := s.ReadEvents(ctx, eventbus.LocalScope, 0, 100)
	if err != nil || len(history) == 0 {
		t.Fatalf("seed history: %v %v", history, err)
	}
	tasks := taskService(s)
	tk := newTask(t, tasks, "old-task")
	tk, err = tasks.Route(ctx, taskAlice, "old-task", tk.Version, decision("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	events, err := tasks.Events(ctx, taskAlice, "old-task")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	botDowngradeToV4(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v4 -> v5: %v", err)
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
	tasks = taskService(s)
	gotTask, err := tasks.Get(ctx, taskAlice, "old-task")
	if err != nil || !reflect.DeepEqual(tk, gotTask) {
		t.Fatalf("old task changed: %+v %v", gotTask, err)
	}
	if gotEvents, err := tasks.Events(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(events, gotEvents) {
		t.Fatalf("old task events changed: %+v %v", gotEvents, err)
	}
	// The upgraded database starts with an empty roster and accepts bots.
	svc := botService(s)
	if list, err := svc.List(ctx, botAlice, true); err != nil || len(list) != 0 {
		t.Fatalf("roster not empty: %+v %v", list, err)
	}
	newBot(t, svc, botAlice, "coder-a")
}

func TestFreshDatabaseHasBotTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range botSchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	b := newBot(t, botService(s), botAlice, "keep-me")
	s.Close()
	// Reopening a v5 database must not touch its roster.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := botService(s).Get(ctx, botAlice, "keep-me")
	if err != nil || got != b {
		t.Fatalf("roster changed on reopen: %+v %v", got, err)
	}
	if _, err = s.db.Exec("DROP TABLE super_bots"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v5 database that lacks the bot table")
	}
}

func TestBotMigrationIsRepeatable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	newBot(t, botService(s), botAlice, "coder-a")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The store has one connection, so the transaction must end before the roster is read.
	if err = migrateBots(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migrateBots: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if list, err := botService(s).List(ctx, botAlice, true); err != nil || len(list) != 1 || list[0].Role != bot.RoleWorker {
		t.Fatalf("existing roster lost: %+v %v", list, err)
	}
}
