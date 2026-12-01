package sqlitestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

func artifactDraft(scope, task, path, content string) artifact.Draft {
	sum := sha256.Sum256([]byte(content))
	return artifact.Draft{Scope: scope, TaskID: task, Path: path, Attempt: 1, Producer: "bot-a", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content)), CreatedAtMS: time.Now().UnixMilli()}
}

func TestArtifactRepositoryVersionsAndScope(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	v1, err := s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "a.md", "one"))
	if err != nil || v1.Ref.Version != 1 || v1.Ref.ID != artifact.NewID("scope-a", "task-1", "a.md") {
		t.Fatalf("v1: %+v %v", v1, err)
	}
	again, err := s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "a.md", "one"))
	if err != nil || again != v1 {
		t.Fatalf("same hash must return the stored version: %+v %v", again, err)
	}
	v2, err := s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "a.md", "two"))
	if err != nil || v2.Ref.Version != 2 || v2.Ref.ID != v1.Ref.ID {
		t.Fatalf("v2: %+v %v", v2, err)
	}
	if _, err = s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "b.md", "x")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordArtifact(ctx, artifactDraft("scope-b", "task-1", "a.md", "other scope")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetArtifact(ctx, "scope-a", v1.Ref)
	if err != nil || got != v1 {
		t.Fatalf("get v1: %+v %v", got, err)
	}
	latest, err := s.LatestArtifact(ctx, "scope-a", "task-1", "a.md")
	if err != nil || latest != v2 {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	list, err := s.ListArtifacts(ctx, "scope-a", "task-1")
	if err != nil || len(list) != 2 || list[0] != v2 || list[1].Path != "b.md" {
		t.Fatalf("list: %+v %v", list, err)
	}
	// Every read is scoped: the same ID in another scope is a different row.
	if _, err = s.GetArtifact(ctx, "scope-c", v1.Ref); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("cross scope get: %v", err)
	}
	if _, err = s.LatestArtifact(ctx, "scope-c", "task-1", "a.md"); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("cross scope latest: %v", err)
	}
	if list, err = s.ListArtifacts(ctx, "scope-c", "task-1"); err != nil || len(list) != 0 {
		t.Fatalf("cross scope list: %+v %v", list, err)
	}
	if _, err = s.GetArtifact(ctx, "scope-a", artifact.Ref{ID: v1.Ref.ID, Version: 3}); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
	if _, err = s.RecordArtifact(ctx, artifact.Draft{Scope: "scope-a", TaskID: "task-1", Path: "../x", Attempt: 1, Producer: "p", SHA256: v1.Ref.SHA256, CreatedAtMS: 1}); !errors.Is(err, artifact.ErrInvalid) {
		t.Fatalf("invalid draft: %v", err)
	}
}

func TestArtifactRepositoryConcurrentRecordsNeverShareAVersion(t *testing.T) {
	ctx := context.Background()
	first, path := openTestStore(t)
	second, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	const writers = 8
	stores := []*Store{first, second}
	versions := make(chan uint64, writers*2)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		for _, content := range []string{fmt.Sprint("distinct-", i), "shared"} {
			wg.Add(1)
			go func(s *Store, content string) {
				defer wg.Done()
				a, err := s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "race.txt", content))
				if err != nil {
					t.Error(err)
					return
				}
				versions <- a.Ref.Version
			}(stores[i%2], content)
		}
	}
	wg.Wait()
	close(versions)
	list, err := first.ListArtifacts(ctx, "scope-a", "task-1")
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	// Every distinct content got its own version; the shared content may be
	// recorded again only when it was not the latest at that moment.
	rows, err := first.db.Query(`SELECT version,sha256 FROM super_artifact_versions ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want, seen := uint64(1), map[string]int{}
	for rows.Next() {
		var v uint64
		var sha string
		if err = rows.Scan(&v, &sha); err != nil || v != want {
			t.Fatalf("version gap or duplicate: got %d want %d (%v)", v, want, err)
		}
		want++
		seen[sha]++
	}
	if len(seen) != writers+1 {
		t.Fatalf("lost content: %d distinct hashes", len(seen))
	}
	for v := range versions {
		if v < 1 || v >= want {
			t.Fatalf("returned unknown version %d", v)
		}
	}
}

func TestArtifactServiceOnSQLiteEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	snapshots := filepath.Join(t.TempDir(), "artifacts")
	svc, err := artifact.NewService(s, snapshots)
	if err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(content string) execution.WriteReceipt {
		if err := os.WriteFile(filepath.Join(work, "report.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		return execution.WriteReceipt{Path: "report.md", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content)), AttemptID: "exec-1"}
	}
	in := func(r execution.WriteReceipt) artifact.RegisterInput {
		return artifact.RegisterInput{Scope: "scope-a", TaskID: "task-1", Attempt: 1, Producer: "bot-a", WorkRoot: work, Receipt: r}
	}
	r1 := write("draft")
	v1, err := svc.Register(ctx, in(r1))
	if err != nil || v1.Ref.Version != 1 {
		t.Fatalf("register: %+v %v", v1, err)
	}
	if dup, err := svc.Register(ctx, in(r1)); err != nil || dup != v1 {
		t.Fatalf("idempotent register: %+v %v", dup, err)
	}
	// The file moved on after the receipt was issued.
	write("rewritten")
	if _, err = svc.Register(ctx, in(r1)); !errors.Is(err, artifact.ErrChanged) {
		t.Fatalf("changed file: %v", err)
	}
	v2, err := svc.Register(ctx, in(write("final")))
	if err != nil || v2.Ref.Version != 2 {
		t.Fatalf("v2: %+v %v", v2, err)
	}
	if _, data, err := svc.Read(ctx, "scope-a", v1.Ref); err != nil || string(data) != "draft" {
		t.Fatalf("read v1 after the work tree changed: %q %v", data, err)
	}
	if _, _, err = svc.Read(ctx, "scope-b", v1.Ref); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("cross scope: %v", err)
	}
	// A snapshot edited on disk fails verification even though the row is fine.
	var tampered string
	filepath.WalkDir(snapshots, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); string(b) == "draft" {
				tampered = p
			}
		}
		return nil
	})
	if tampered == "" {
		t.Fatal("snapshot not found")
	}
	if err = os.WriteFile(tampered, []byte("forged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.Read(ctx, "scope-a", v1.Ref); !errors.Is(err, artifact.ErrTampered) {
		t.Fatalf("tampered: %v", err)
	}
	if _, data, err := svc.Read(ctx, "scope-a", v2.Ref); err != nil || string(data) != "final" {
		t.Fatalf("untouched version: %q %v", data, err)
	}
}

func dropTablesLike(t *testing.T, s *Store, prefixes ...string) {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_schema WHERE type='table' AND name LIKE 'super\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	var drop []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		for _, p := range prefixes {
			if len(name) >= len(p) && name[:len(p)] == p {
				drop = append(drop, name)
			}
		}
	}
	rows.Close()
	// Versions reference their parent table, so drop children first.
	for i := len(drop) - 1; i >= 0; i-- {
		if _, err = s.db.Exec("DROP TABLE " + drop[i]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrationV3UpgradesToV4KeepingOldData(t *testing.T) {
	ctx := context.Background()
	s, path := openControlTestStore(t)
	run := createControlRun(t, s, controlFixture("legacy-run", "scope-a", "/work/tree", true))
	order := seedOrderViaStore(t, s)
	dropTablesLike(t, s, "super_artifact", "super_task")
	var left int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name LIKE 'super\_artifact%' ESCAPE '\'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("v3 fixture still has artifact tables: %d %v", left, err)
	}
	if _, err := s.db.Exec("PRAGMA user_version=3"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	upgraded, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("v3 database did not upgrade: %v", err)
	}
	defer upgraded.Close()
	var version int
	if err = upgraded.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion || schemaVersion != 4 {
		t.Fatalf("version %d err %v", version, err)
	}
	if got, err := upgraded.GetRun(ctx, run.Scope, run.ID); err != nil || got.ID != run.ID || got.Version != run.Version {
		t.Fatalf("control run lost: %+v %v", got, err)
	}
	if got, err := upgraded.Get(ctx, order.ID); err != nil || got.ID != order.ID {
		t.Fatalf("work order lost: %+v %v", got, err)
	}
	if _, err = upgraded.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "a.md", "x")); err != nil {
		t.Fatalf("artifact tables unusable after upgrade: %v", err)
	}
}

func TestFreshDatabaseHasArtifactTablesAndReopens(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	if _, err := s.RecordArtifact(ctx, artifactDraft("scope-a", "task-1", "a.md", "x")); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if list, err := reopened.ListArtifacts(ctx, "scope-a", "task-1"); err != nil || len(list) != 1 {
		t.Fatalf("data lost across reopen: %+v %v", list, err)
	}
}

func TestV4DatabaseMissingArtifactTableIsRejected(t *testing.T) {
	s, path := openTestStore(t)
	if _, err := s.db.Exec("DROP TABLE super_artifact_versions"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if reopened, err := Open(context.Background(), path); err == nil {
		reopened.Close()
		t.Fatal("silently repaired a damaged v4 database")
	}
}

func seedOrderViaStore(t *testing.T, s *Store) workorder.WorkOrder {
	t.Helper()
	at := time.Date(2026, 11, 3, 1, 0, 0, 0, time.UTC)
	o := workorder.WorkOrder{ID: "legacy-order", Title: "Legacy title", Objective: "Objective", AcceptanceCriteria: []string{"Criterion"}, Workspace: "/metadata/only", Status: workorder.StatusRecorded, ExecutionStatus: workorder.NotStarted, VerificationStatus: workorder.NotStarted, DeliveryStatus: workorder.NotStarted, CreatedAt: at, UpdatedAt: at}
	out, created, err := s.Create(context.Background(), "legacy-key", o)
	if err != nil || !created {
		t.Fatalf("seed order: created=%v err=%v", created, err)
	}
	return out
}
