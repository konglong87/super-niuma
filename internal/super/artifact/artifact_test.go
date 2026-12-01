package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/execution"
)

type memoryRepo struct {
	mu       sync.Mutex
	versions map[string][]Artifact // key: scope|id
}

func (m *memoryRepo) RecordArtifact(_ context.Context, d Draft) (Artifact, error) {
	if err := d.Validate(); err != nil {
		return Artifact{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.versions == nil {
		m.versions = map[string][]Artifact{}
	}
	id := NewID(d.Scope, d.TaskID, d.Path)
	key := d.Scope + "|" + id
	list := m.versions[key]
	if n := len(list); n > 0 && list[n-1].Ref.SHA256 == d.SHA256 {
		return list[n-1], nil
	}
	a := Artifact{Ref: Ref{ID: id, Version: uint64(len(list)) + 1, SHA256: d.SHA256}, Scope: d.Scope, TaskID: d.TaskID, Path: d.Path, Attempt: d.Attempt, Producer: d.Producer, Bytes: d.Bytes, CreatedAtMS: d.CreatedAtMS}
	m.versions[key] = append(list, a)
	return a, nil
}
func (m *memoryRepo) GetArtifact(_ context.Context, scope string, ref Ref) (Artifact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.versions[scope+"|"+ref.ID]
	if ref.Version == 0 || ref.Version > uint64(len(list)) {
		return Artifact{}, ErrNotFound
	}
	return list[ref.Version-1], nil
}
func (m *memoryRepo) LatestArtifact(_ context.Context, scope, taskID, path string) (Artifact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.versions[scope+"|"+NewID(scope, taskID, path)]
	if len(list) == 0 {
		return Artifact{}, ErrNotFound
	}
	return list[len(list)-1], nil
}
func (m *memoryRepo) ListArtifacts(_ context.Context, scope, taskID string) ([]Artifact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Artifact{}
	for _, list := range m.versions {
		if a := list[len(list)-1]; a.Scope == scope && a.TaskID == taskID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

type fixture struct {
	svc      *Service
	repo     *memoryRepo
	snapshot string
	work     string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := &memoryRepo{}
	snapshot := filepath.Join(t.TempDir(), "artifacts")
	svc, err := NewService(repo, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return fixture{svc, repo, snapshot, work}
}

func (f fixture) write(t *testing.T, rel, content string) execution.WriteReceipt {
	t.Helper()
	p := filepath.Join(f.work, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return receipt(rel, content)
}

func receipt(rel, content string) execution.WriteReceipt {
	sum := sha256.Sum256([]byte(content))
	return execution.WriteReceipt{Path: rel, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content)), AttemptID: "exec-1"}
}

func (f fixture) input(r execution.WriteReceipt) RegisterInput {
	return RegisterInput{Scope: "scope-a", TaskID: "task-1", Attempt: 1, Producer: "bot-writer", WorkRoot: f.work, Receipt: r}
}

func TestRegisterVersionsAndIdempotence(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	first, err := f.svc.Register(ctx, f.input(f.write(t, "out/report.md", "one")))
	if err != nil || first.Ref.Version != 1 || first.Ref.ID != NewID("scope-a", "task-1", "out/report.md") || first.Bytes != 3 || first.Producer != "bot-writer" {
		t.Fatalf("first register: %+v %v", first, err)
	}
	again, err := f.svc.Register(ctx, f.input(receipt("out/report.md", "one")))
	if err != nil || again.Ref != first.Ref {
		t.Fatalf("same hash must be idempotent: %+v %v", again, err)
	}
	second, err := f.svc.Register(ctx, RegisterInput{Scope: "scope-a", TaskID: "task-1", Attempt: 2, Producer: "bot-writer", WorkRoot: f.work, Receipt: f.write(t, "out/report.md", "two")})
	if err != nil || second.Ref.Version != 2 || second.Ref.ID != first.Ref.ID || second.Attempt != 2 {
		t.Fatalf("second register: %+v %v", second, err)
	}
	// Going back to old content is a new version, not a rewrite of history.
	third, err := f.svc.Register(ctx, f.input(f.write(t, "out/report.md", "one")))
	if err != nil || third.Ref.Version != 3 || third.Ref.SHA256 != first.Ref.SHA256 {
		t.Fatalf("third register: %+v %v", third, err)
	}
	for _, want := range []struct {
		a    Artifact
		text string
	}{{first, "one"}, {second, "two"}, {third, "one"}} {
		got, data, err := f.svc.Read(ctx, "scope-a", want.a.Ref)
		if err != nil || string(data) != want.text || got.Ref != want.a.Ref {
			t.Fatalf("read %s: %q %v", want.a.Ref, data, err)
		}
	}
	latest, err := f.svc.Latest(ctx, "scope-a", "task-1", "out/report.md")
	if err != nil || latest.Ref != third.Ref {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	if _, err = f.svc.Register(ctx, f.input(f.write(t, "other.txt", "x"))); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.List(ctx, "scope-a", "task-1")
	if err != nil || len(list) != 2 || list[0].Path != "other.txt" || list[1].Ref != third.Ref {
		t.Fatalf("list: %+v %v", list, err)
	}
}

func TestSameAttemptTwoContentsKeepBothSnapshots(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, err := f.svc.Register(ctx, f.input(f.write(t, "a.txt", "first")))
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Register(ctx, f.input(f.write(t, "a.txt", "second")))
	if err != nil || b.Ref.Version != 2 {
		t.Fatal(b, err)
	}
	if _, data, err := f.svc.Read(ctx, "scope-a", a.Ref); err != nil || string(data) != "first" {
		t.Fatalf("version 1 lost: %q %v", data, err)
	}
}

func TestRegisterRejectsFileChangedAfterReceipt(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.write(t, "a.txt", "receipt content")
	for name, change := range map[string]func(){
		"same size": func() { f.write(t, "a.txt", "receipt CONTENT") },
		"longer":    func() { f.write(t, "a.txt", "receipt content!") },
		"deleted":   func() { os.Remove(filepath.Join(f.work, "a.txt")) },
	} {
		t.Run(name, func(t *testing.T) {
			f.write(t, "a.txt", "receipt content")
			change()
			if _, err := f.svc.Register(ctx, f.input(r)); !errors.Is(err, ErrChanged) {
				t.Fatalf("got %v", err)
			}
			if _, err := f.svc.Latest(ctx, "scope-a", "task-1", "a.txt"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("a rejected register left a record: %v", err)
			}
		})
	}
}

func TestReadDetectsTamperedSnapshot(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, err := f.svc.Register(ctx, f.input(f.write(t, "dir/a.txt", "genuine")))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.snapshot, snapshotPath(a.Scope, a.TaskID, a.Attempt, a.Ref.SHA256, a.Path))
	for name, damage := range map[string]func(){
		"edited":   func() { os.WriteFile(p, []byte("forgery"), 0o600) },
		"resized":  func() { os.WriteFile(p, []byte("genuine and more"), 0o600) },
		"deleted":  func() { os.Remove(p) },
		"symlink":  func() { os.Remove(p); os.Symlink(filepath.Join(f.work, "dir", "a.txt"), p) },
		"restored": nil,
	} {
		t.Run(name, func(t *testing.T) {
			os.Remove(p)
			os.WriteFile(p, []byte("genuine"), 0o600)
			if damage != nil {
				damage()
			}
			_, data, err := f.svc.Read(ctx, "scope-a", a.Ref)
			if damage == nil {
				if err != nil || string(data) != "genuine" {
					t.Fatalf("clean read failed: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrTampered) || data != nil {
				t.Fatalf("got %q %v", data, err)
			}
		})
	}
}

func TestReadIsScopedAndChecksRefHash(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, err := f.svc.Register(ctx, f.input(f.write(t, "a.txt", "secret")))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.svc.Read(ctx, "scope-b", a.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross scope read: %v", err)
	}
	if _, err = f.svc.Latest(ctx, "scope-b", "task-1", "a.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross scope latest: %v", err)
	}
	if list, err := f.svc.List(ctx, "scope-b", "task-1"); err != nil || len(list) != 0 {
		t.Fatalf("cross scope list: %v %v", list, err)
	}
	wrong := a.Ref
	wrong.SHA256 = strings.Repeat("0", 64)
	if _, _, err = f.svc.Read(ctx, "scope-a", wrong); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong hash: %v", err)
	}
	if _, _, err = f.svc.Read(ctx, "scope-a", Ref{ID: a.Ref.ID, Version: 9}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown version: %v", err)
	}
	parsed, err := ParseRef(a.Ref.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, data, err := f.svc.Read(ctx, "scope-a", parsed); err != nil || string(data) != "secret" {
		t.Fatalf("read by text ref: %q %v", data, err)
	}
}

func TestRegisterRejectsPathEscapes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "loot.txt"), []byte("loot"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.write(t, "real/file.txt", "inside")
	if err := os.Symlink(filepath.Join(outside, "loot.txt"), filepath.Join(f.work, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.work, "real", "file.txt"), filepath.Join(f.work, "inner-link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.work, "linkdir")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]execution.WriteReceipt{
		"dotdot":         receipt("../loot.txt", "loot"),
		"nested dotdot":  receipt("real/../../loot.txt", "loot"),
		"absolute":       receipt(filepath.Join(outside, "loot.txt"), "loot"),
		"file symlink":   receipt("link.txt", "loot"),
		"inner symlink":  receipt("inner-link.txt", "inside"),
		"dir symlink":    receipt("linkdir/loot.txt", "loot"),
		"hidden":         receipt(".env", "x"),
		"backslash":      receipt(`a\b`, "x"),
		"empty":          receipt("", "x"),
		"directory":      receipt("real", ""),
		"unclean":        receipt("real//file.txt", "inside"),
		"bad hash":       {Path: "real/file.txt", SHA256: "XYZ", Bytes: 6},
		"negative bytes": {Path: "real/file.txt", SHA256: receipt("real/file.txt", "inside").SHA256, Bytes: -1},
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := f.svc.Register(ctx, f.input(r)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
		})
	}
	if list, _ := f.svc.List(ctx, "scope-a", "task-1"); len(list) != 0 {
		t.Fatalf("rejected paths were recorded: %+v", list)
	}
}

func TestRegisterRejectsBadIdentity(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.write(t, "a.txt", "x")
	for name, mutate := range map[string]func(*RegisterInput){
		"dot scope":     func(in *RegisterInput) { in.Scope = ".." },
		"slash scope":   func(in *RegisterInput) { in.Scope = "a/b" },
		"empty task":    func(in *RegisterInput) { in.TaskID = "" },
		"dot task":      func(in *RegisterInput) { in.TaskID = "." },
		"bad producer":  func(in *RegisterInput) { in.Producer = "a b" },
		"zero attempt":  func(in *RegisterInput) { in.Attempt = 0 },
		"huge attempt":  func(in *RegisterInput) { in.Attempt = MaxAttempt + 1 },
		"relative root": func(in *RegisterInput) { in.WorkRoot = "work" },
		"unclean root":  func(in *RegisterInput) { in.WorkRoot = f.work + "/../" + filepath.Base(f.work) },
		"missing root":  func(in *RegisterInput) { in.WorkRoot = filepath.Join(f.work, "nope") },
	} {
		t.Run(name, func(t *testing.T) {
			in := f.input(r)
			mutate(&in)
			if _, err := f.svc.Register(ctx, in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func TestRegisterRejectsOversize(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.maxBytes = 16
	if _, err := f.svc.Register(ctx, f.input(f.write(t, "ok.txt", strings.Repeat("a", 16)))); err != nil {
		t.Fatalf("file at the limit: %v", err)
	}
	if _, err := f.svc.Register(ctx, f.input(f.write(t, "big.txt", strings.Repeat("a", 17)))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("file over the limit: %v", err)
	}
	// A file that grew past the limit after its receipt is a changed file.
	r := f.write(t, "grew.txt", "small")
	f.write(t, "grew.txt", strings.Repeat("a", 1000))
	if _, err := f.svc.Register(ctx, f.input(r)); !errors.Is(err, ErrChanged) {
		t.Fatalf("grown file: %v", err)
	}
	// The package limit itself rejects before any file access.
	f.svc.maxBytes = MaxBytes
	huge := execution.WriteReceipt{Path: "ok.txt", SHA256: strings.Repeat("a", 64), Bytes: MaxBytes + 1}
	if _, err := f.svc.Register(ctx, f.input(huge)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("receipt over package limit: %v", err)
	}
}

func TestReadRejectsSnapshotOverLimit(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a, err := f.svc.Register(ctx, f.input(f.write(t, "a.txt", strings.Repeat("a", 32))))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.maxBytes = 8
	if _, _, err = f.svc.Read(ctx, "scope-a", a.Ref); !errors.Is(err, ErrTampered) {
		t.Fatalf("got %v", err)
	}
}

func TestNewServiceRefusesInsecureOrRelativeRoot(t *testing.T) {
	repo := &memoryRepo{}
	if _, err := NewService(repo, "relative/dir"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("relative: %v", err)
	}
	if _, err := NewService(nil, filepath.Join(t.TempDir(), "x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil repo: %v", err)
	}
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewService(repo, open); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("group-readable root: %v", err)
	}
}

func TestParseRef(t *testing.T) {
	for _, s := range []string{"art-1@1", "a.b:c_d-e@42"} {
		r, err := ParseRef(s)
		if err != nil || r.String() != s {
			t.Fatalf("%s: %+v %v", s, r, err)
		}
	}
	for _, s := range []string{"", "@1", "a@", "a@0", "a@01", "a@+1", "a@-1", "a b@1", "../x@1", ".x@1", "a@1@2", "a", "a@99999999999999999999999"} {
		if _, err := ParseRef(s); err == nil {
			t.Fatalf("%q was accepted", s)
		}
	}
}

func TestPackageDoesNotImportStorageOrAssembly(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"super/sqlitestore", "super/router", "super/app", "super/httpapi", "super/platform"} {
			if strings.Contains(string(src), banned) {
				t.Errorf("%s imports %s", e.Name(), banned)
			}
		}
	}
}
