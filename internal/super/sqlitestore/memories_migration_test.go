package sqlitestore

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/eventbus"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// memoryDowngradeToV5 turns a freshly opened store's file into what a version-5
// database looked like as far as memories go: no memory table and user_version 5.
func memoryDowngradeToV5(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_memories", "PRAGMA user_version=5"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV5AddsMemoryTableAndKeepsOldData(t *testing.T) {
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
	tasks := taskService(s)
	tk := newTask(t, tasks, "old-task")
	tk, err = tasks.Route(ctx, taskAlice, "old-task", tk.Version, decision("coder-a"))
	if err != nil {
		t.Fatal(err)
	}
	roster := botService(s)
	oldBot := newBot(t, roster, botAlice, "coder-a")
	s.Close()
	memoryDowngradeToV5(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v5 -> v6: %v", err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version %d %v", version, err)
	}
	if loaded, err := s.Get(ctx, order.ID); err != nil || !reflect.DeepEqual(order, loaded) {
		t.Fatalf("old order changed: %+v %v", loaded, err)
	}
	if replayed, err := s.ReadEvents(ctx, eventbus.LocalScope, 0, 100); err != nil || !reflect.DeepEqual(history, replayed) {
		t.Fatal("old bus history changed")
	}
	if got, err := taskService(s).Get(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(tk, got) {
		t.Fatalf("old task changed: %+v %v", got, err)
	}
	if got, err := botService(s).Get(ctx, botAlice, "coder-a"); err != nil || got != oldBot {
		t.Fatalf("old bot changed: %+v %v", got, err)
	}
	// The upgraded database starts with no memories and accepts them.
	svc := memoryService(s)
	if list, err := svc.List(ctx, memAlice, botmemory.StateCandidate); err != nil || len(list) != 0 {
		t.Fatalf("memories not empty: %+v %v", list, err)
	}
	e := addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "Works after upgrade", true)
	if got := recallTexts(t, svc, "team", botmemory.RecallKey{Bot: "coder-a"}); len(got) != 1 || got[0] != e.Text {
		t.Fatalf("recall after upgrade: %v", got)
	}
}

func TestFreshDatabaseHasMemoryTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range memorySchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	e := addMemory(t, memoryService(s), memAlice, botmemory.LayerGlobal, "", "Keep me", true)
	s.Close()
	// Reopening a v6 database must not touch its memories.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := memoryService(s).Get(ctx, memAlice, e.ID)
	if err != nil || got != e {
		t.Fatalf("memory changed on reopen: %+v %v", got, err)
	}
	if _, err = s.db.Exec("DROP TABLE super_memories"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v6 database that lacks the memory table")
	}
}

func TestMemoryMigrationIsRepeatable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	e := addMemory(t, memoryService(s), memAlice, botmemory.LayerGlobal, "", "Existing", true)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateMemories(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migrateMemories: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, err := memoryService(s).Get(ctx, memAlice, e.ID); err != nil || got != e {
		t.Fatalf("existing memory lost: %+v %v", got, err)
	}
}
