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
	"github.com/konglong87/super-niuma/internal/super/eventbus"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

const (
	usageScope = "team"
	usageDay   = "2026-12-01"
)

func readUsage(t *testing.T, s *Store, scope, day string) ClassifierUsage {
	t.Helper()
	u, err := s.ReadClassifierUsage(context.Background(), scope, day)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestClassifierUsageReserveSettleAndUnknown(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{}) {
		t.Fatalf("empty day %+v", got)
	}
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 300, 100, 1000); err != nil {
		t.Fatal(err)
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{ReservedInput: 300, ReservedOutput: 100}) {
		t.Fatalf("after reserve %+v", got)
	}
	// Settling replaces the reservation with the real usage.
	if err := s.SettleClassifierUsage(ctx, usageScope, usageDay, 300, 100, 120, 30); err != nil {
		t.Fatal(err)
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{ActualInput: 120, ActualOutput: 30}) {
		t.Fatalf("after settle %+v", got)
	}
	// A request whose usage is unknown is never settled: its reservation stays.
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 400, 100, 1000); err != nil {
		t.Fatal(err)
	}
	// 650 are used or held; 350 are left.
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 300, 51, 1000); !errors.Is(err, ErrUsageExceeded) {
		t.Fatalf("over the limit: %v", err)
	}
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 300, 50, 1000); err != nil {
		t.Fatalf("exactly the rest must fit: %v", err)
	}
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 1, 0, 1000); !errors.Is(err, ErrUsageExceeded) {
		t.Fatalf("full: %v", err)
	}
	// A refused reservation changes nothing.
	want := ClassifierUsage{ReservedInput: 700, ReservedOutput: 150, ActualInput: 120, ActualOutput: 30}
	if got := readUsage(t, s, usageScope, usageDay); got != want {
		t.Fatalf("after refusals %+v", got)
	}
	// Real usage above the reservation is kept in full.
	if err := s.SettleClassifierUsage(ctx, usageScope, usageDay, 300, 50, 900, 60); err != nil {
		t.Fatal(err)
	}
	want = ClassifierUsage{ReservedInput: 400, ReservedOutput: 100, ActualInput: 1020, ActualOutput: 90}
	if got := readUsage(t, s, usageScope, usageDay); got != want {
		t.Fatalf("after overrun %+v", got)
	}
	// Settling what was never reserved is refused and changes nothing.
	if err := s.SettleClassifierUsage(ctx, usageScope, usageDay, 9999, 1, 1, 1); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("settle without reservation: %v", err)
	}
	if err := s.SettleClassifierUsage(ctx, usageScope, "2026-12-09", 1, 1, 1, 1); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("settle on another day: %v", err)
	}
	if got := readUsage(t, s, usageScope, usageDay); got != want {
		t.Fatalf("after bad settles %+v", got)
	}
}

func TestClassifierUsageIsPerScopeAndPerDay(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	if err := s.ReserveClassifierUsage(ctx, "team", "2026-12-01", 60, 40, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveClassifierUsage(ctx, "team", "2026-12-01", 1, 0, 100); !errors.Is(err, ErrUsageExceeded) {
		t.Fatalf("day one is full: %v", err)
	}
	// The next UTC day and another scope start from nothing.
	if err := s.ReserveClassifierUsage(ctx, "team", "2026-12-02", 60, 40, 100); err != nil {
		t.Fatalf("next day: %v", err)
	}
	if err := s.ReserveClassifierUsage(ctx, "other", "2026-12-01", 60, 40, 100); err != nil {
		t.Fatalf("other scope: %v", err)
	}
	if got := readUsage(t, s, "team", "2026-12-01"); got != (ClassifierUsage{ReservedInput: 60, ReservedOutput: 40}) {
		t.Fatalf("day one changed: %+v", got)
	}
	// A new limit applies at once: lowering it below what is used refuses more.
	if err := s.ReserveClassifierUsage(ctx, "team", "2026-12-02", 1, 0, 50); !errors.Is(err, ErrUsageExceeded) {
		t.Fatalf("lowered limit: %v", err)
	}
}

func TestClassifierUsageNeverOvershootsUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	var granted, refused atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 80, 20, 1000); {
			case err == nil:
				granted.Add(1)
			case errors.Is(err, ErrUsageExceeded):
				refused.Add(1)
			default:
				t.Errorf("unexpected error %v", err)
			}
		}()
	}
	wg.Wait()
	if granted.Load() != 10 || refused.Load() != 30 {
		t.Fatalf("granted %d refused %d", granted.Load(), refused.Load())
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{ReservedInput: 800, ReservedOutput: 200}) {
		t.Fatalf("ledger %+v", got)
	}
}

func TestClassifierUsageRejectsBadArguments(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	for name, err := range map[string]error{
		"scope":    s.ReserveClassifierUsage(ctx, "Bad Scope", usageDay, 1, 1, 10),
		"day":      s.ReserveClassifierUsage(ctx, usageScope, "2026-13-01", 1, 1, 10),
		"day form": s.ReserveClassifierUsage(ctx, usageScope, "2026-1-1", 1, 1, 10),
		"negative": s.ReserveClassifierUsage(ctx, usageScope, usageDay, -1, 1, 10),
		"huge":     s.ReserveClassifierUsage(ctx, usageScope, usageDay, maxUsageTokens+1, 1, 10),
		"limit":    s.ReserveClassifierUsage(ctx, usageScope, usageDay, 1, 1, 0),
		"settle":   s.SettleClassifierUsage(ctx, usageScope, usageDay, 1, 1, -1, 0),
	} {
		if !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{}) {
		t.Fatalf("rejected calls left a trace: %+v", got)
	}
	// The table itself refuses negative counters.
	if _, err := s.db.Exec("INSERT INTO super_classifier_usage(scope,day,reserved_input) VALUES('x','2026-12-01',-1)"); err == nil {
		t.Fatal("negative counter accepted by the table")
	}
}

// v7Downgrade makes a freshly opened store's file look like a version-7
// database: the classifier usage table is gone.
func v7Downgrade(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{"DROP TABLE super_classifier_usage", "PRAGMA user_version=7"} {
		if _, err = raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrationV7AddsClassifierUsageAndKeepsOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	at := time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC)
	order, created, err := s.Create(ctx, "v7-key", workorder.WorkOrder{ID: "old-order", Title: "Old", Objective: "PRIVATE objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at})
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
	oldBot := newBot(t, botService(s), botAlice, "coder-a")
	if _, err = s.InsertInput(ctx, "team", taskflow.Input{TaskID: "old-task", Text: "old request", Handle: "coder-a", Origin: taskflow.Origin{Chat: "room"}}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.StoreRecall(ctx, "team", "old-task", 1, "remembered", at)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	v7Downgrade(t, path)

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("v7 -> v8: %v", err)
	}
	defer s.Close()
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion || schemaVersion != 8 {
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
	if in, err := s.GetInput(ctx, "team", "old-task"); err != nil || in.Text != "old request" || in.Origin.Chat != "room" {
		t.Fatalf("old input changed: %+v %v", in, err)
	}
	if text, ok, err := s.GetRecall(ctx, "team", "old-task", 1); err != nil || !ok || text != stored {
		t.Fatalf("old recall changed: %q %v %v", text, ok, err)
	}
	// The upgraded database starts with an empty ledger and uses it.
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{}) {
		t.Fatalf("ledger not empty: %+v", got)
	}
	if err = s.ReserveClassifierUsage(ctx, usageScope, usageDay, 5, 5, 100); err != nil {
		t.Fatal(err)
	}
	// Reopening a v8 database keeps its ledger.
	s.Close()
	again, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := readUsage(t, again, usageScope, usageDay); got != (ClassifierUsage{ReservedInput: 5, ReservedOutput: 5}) {
		t.Fatalf("ledger changed on reopen: %+v", got)
	}
}

func TestFreshDatabaseHasUsageTableAndRejectsMissingOne(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	for _, probe := range v8SchemaProbes {
		rows, err := s.db.Query(probe)
		if err != nil {
			t.Fatalf("%s: %v", probe, err)
		}
		rows.Close()
	}
	if _, err := s.db.Exec("DROP TABLE super_classifier_usage"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(ctx, path); err == nil {
		reopened.Close()
		t.Fatal("opened a v8 database that lacks the usage table")
	}
}

func TestUsageMigrationIsRepeatable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	if err := s.ReserveClassifierUsage(ctx, usageScope, usageDay, 7, 3, 100); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateV8(ctx, tx); err != nil {
		tx.Rollback()
		t.Fatalf("second migrateV8: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := readUsage(t, s, usageScope, usageDay); got != (ClassifierUsage{ReservedInput: 7, ReservedOutput: 3}) {
		t.Fatalf("ledger lost: %+v", got)
	}
}
