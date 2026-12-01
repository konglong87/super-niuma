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

// downgradeToV3 turns a freshly opened store's file into what a version-3
// database looked like: no v4 tables and user_version 3.
func downgradeToV3(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{
		"DROP TABLE super_task_events", "DROP TABLE super_task_assignments", "DROP TABLE super_tasks",
		"DROP TABLE IF EXISTS super_artifact_versions", "DROP TABLE IF EXISTS super_artifacts",
		"PRAGMA user_version=3",
	} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV3AddsTaskTablesAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	at := time.Date(2026, 11, 3, 1, 0, 0, 0, time.UTC)
	order, created, err := s.Create(ctx, "v3-key", workorder.WorkOrder{ID: "old-order", Title: "Old", Objective: "PRIVATE objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	history, err := s.ReadEvents(ctx, eventbus.LocalScope, 0, 100)
	if err != nil || len(history) == 0 {
		t.Fatalf("seed history: %v %v", history, err)
	}
	s.Close()
	downgradeToV3(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v3 -> v4: %v", err)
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
	// The upgraded database accepts tasks.
	svc := taskService(s)
	tk := newTask(t, svc, "after-upgrade")
	if _, err = svc.Route(ctx, taskAlice, "after-upgrade", tk.Version, decision("coder-a")); err != nil {
		t.Fatal(err)
	}
}

func TestFreshDatabaseHasTaskTablesAndRejectsMissingOnes(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range taskSchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	newTask(t, taskService(s), "keep")
	s.Close()
	// Reopening a v4 database must not touch its tasks.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = taskService(s).Get(ctx, taskAlice, "keep"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP TABLE super_task_events"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v4 database that lacks a task table")
	}
}
