package sqlitestore

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// handoffDowngradeToV5 turns a freshly opened store's file into what a
// version-5 database looked like: no handoff table and user_version 5.
func handoffDowngradeToV5(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_handoffs", "PRAGMA user_version=5"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV5AddsHandoffTableAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	at := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	order, created, err := s.Create(ctx, "v5-key", workorder.WorkOrder{ID: "old-order", Title: "Old", Objective: "PRIVATE objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	bots := botService(s)
	oldBot := newBot(t, bots, botAlice, "coder-a")
	tasks := taskService(s)
	oldTask := newTask(t, tasks, "old-task")
	s.Close()
	handoffDowngradeToV5(t, path)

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
	if got, err := botService(s).Get(ctx, botAlice, "coder-a"); err != nil || got != oldBot {
		t.Fatalf("old bot changed: %+v %v", got, err)
	}
	if got, err := taskService(s).Get(ctx, taskAlice, "old-task"); err != nil || !reflect.DeepEqual(oldTask, got) {
		t.Fatalf("old task changed: %+v %v", got, err)
	}
	// The upgraded database starts with no handoffs and accepts proposals.
	svc := handoffService(s, hoRoster{"team": hoWorkers})
	if list, err := svc.ByParent(ctx, hoAlice, "old-task"); err != nil || len(list) != 0 {
		t.Fatalf("handoffs not empty: %+v %v", list, err)
	}
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("old-task", "bot-a", "bot-b", 1)), handoff.StateAccepted, "")
}

func TestFreshDatabaseHasHandoffTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range handoffSchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	svc := handoffService(s, hoRoster{"team": hoWorkers})
	h := mustPropose(t, svc, hoAlice, hoProposal("keep", "bot-a", "bot-b", 1))
	s.Close()
	// Reopening a v6 database must not touch its handoffs.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := handoffService(s, hoRoster{"team": hoWorkers}).Get(ctx, hoAlice, h.ID)
	if err != nil || !reflect.DeepEqual(got, h) {
		t.Fatalf("handoff changed on reopen: %+v %v", got, err)
	}
	if _, err = s.db.Exec("DROP TABLE super_handoffs"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v6 database that lacks the handoff table")
	}
}

func TestHandoffMigrationIsRepeatable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := handoffService(s, hoRoster{"team": hoWorkers})
	h := mustPropose(t, svc, hoAlice, hoProposal("again", "bot-a", "bot-b", 1))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The store has one connection, so the transaction must end before the table is read.
	if err = migrateHandoffs(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migrateHandoffs: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Get(ctx, hoAlice, h.ID); err != nil || !reflect.DeepEqual(got, h) {
		t.Fatalf("existing record lost: %+v %v", got, err)
	}
}
