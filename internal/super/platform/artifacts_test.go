package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/httpapi"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/verification"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

const artifactHost = "127.0.0.1:7391"

func (h *teamHarness) apiGet(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	api := httpapi.NewHandler(httpapi.Config{
		Service: workorder.NewService(h.store, slog.New(slog.NewTextHandler(io.Discard, nil))), AllowedHost: artifactHost,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Team: h.svc.team.API(),
	})
	r := httptest.NewRequest(http.MethodGet, "http://"+artifactHost+path, nil)
	r.Header.Set(httpapi.RequestHeader, httpapi.RequestHeaderValue)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	return w
}

func readyTeam(t *testing.T) *teamHarness {
	h := newTeamHarness(t, ruleTeam())
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects in the code base.")
	h.addBot(t, "checker", bot.RoleReviewer, "Reviews finished work.")
	return h
}

func TestTeamRegistersWorkerFilesAsArtifacts(t *testing.T) {
	h := readyTeam(t)
	ctx := context.Background()
	d := h.say(t, "m-art", "fix the bug in the parser")
	h.waitState(t, d.TaskID, task.Done)

	// The snapshot directory is private and lives under the state directory.
	dir := filepath.Join(filepath.Dir(h.svc.config.path), artifactDirectory)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("snapshot directory %v %v", fi, err)
	}

	arts, err := h.svc.team.Artifacts.List(ctx, teamScope, d.TaskID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("artifacts %+v %v", arts, err)
	}
	sum := sha256.Sum256([]byte(resultText))
	a := arts[0]
	if a.Path != resultFile || a.Ref.Version != 1 || a.Ref.SHA256 != hex.EncodeToString(sum[:]) || a.Attempt != 1 || a.Producer != "coder" || a.Bytes != int64(len(resultText)) {
		t.Fatalf("artifact %+v", a)
	}

	// The snapshot is readable by reference text, through the adapter the
	// engine will use, and only inside its own scope.
	reader := ArtifactReader{Service: h.svc.team.Artifacts}
	data, err := reader.ReadArtifact(ctx, teamScope, a.Ref.String())
	if err != nil || string(data) != resultText {
		t.Fatalf("read %q %v", data, err)
	}
	// A later change in the working tree does not alter the snapshot.
	if err := os.WriteFile(filepath.Join(teamWorkspace(t, h), resultFile), []byte("changed afterwards"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err = reader.ReadArtifact(ctx, teamScope, a.Ref.String()); err != nil || string(data) != resultText {
		t.Fatalf("snapshot moved with the work tree: %q %v", data, err)
	}
	if _, err = reader.ReadArtifact(ctx, "other-scope", a.Ref.String()); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("cross-scope read: %v", err)
	}

	// The HTTP API lists the newest version of each artifact.
	w := h.apiGet(t, "/api/super/v1/scopes/"+teamScope+"/tasks/"+d.TaskID+"/artifacts")
	if w.Code != http.StatusOK {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{`"ref":"` + a.Ref.String() + `"`, `"path":"result.txt"`, `"producer":"coder"`, `"sha256":"` + a.Ref.SHA256 + `"`, `"version":1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("list lacks %s: %s", want, body)
		}
	}
	if w = h.apiGet(t, "/api/super/v1/scopes/"+teamScope+"/tasks/missing/artifacts"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown task %d", w.Code)
	}
}

func TestTeamBlocksWhenAFileChangedAfterItsReceipt(t *testing.T) {
	h := readyTeam(t)
	// The file is edited after verification passed and before the files are
	// registered, which is the window a write receipt cannot cover.
	h.svc.Engine.Verifier = editAfterVerify{inner: control.FileVerifier{}, file: filepath.Join(teamWorkspace(t, h), resultFile)}
	d := h.say(t, "m-tamper", "fix the bug in the parser")
	tk := h.waitState(t, d.TaskID, task.Blocked)
	events, _ := h.svc.team.Tasks.Events(context.Background(), h.p, d.TaskID)
	if last := events[len(events)-1]; !strings.Contains(last.Reason, "changed after the worker wrote it") || tk.State != task.Blocked {
		t.Fatalf("last event %+v", last)
	}
	if arts, err := h.svc.team.Artifacts.List(context.Background(), teamScope, d.TaskID); err != nil || len(arts) != 0 {
		t.Fatalf("artifacts %+v %v", arts, err)
	}
}

type editAfterVerify struct {
	inner control.Verifier
	file  string
}

func (v editAfterVerify) Verify(ctx context.Context, workspace string, policy verification.Policy) (verification.Report, error) {
	report, err := v.inner.Verify(ctx, workspace, policy)
	if err == nil {
		err = os.WriteFile(v.file, []byte(resultText+" (edited behind the receipt)"), 0o600)
	}
	return report, err
}

func TestArtifactReaderAdapter(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := readyTeam(t)
	svc := h.svc.team.Artifacts
	reader := ArtifactReader{Service: svc}

	for _, ref := range []string{"", "not-a-ref", "art-x@0", "art-x@01", "../x@1"} {
		if _, err := reader.ReadArtifact(ctx, teamScope, ref); !errors.Is(err, artifact.ErrInvalid) {
			t.Fatalf("ref %q: %v", ref, err)
		}
	}
	if _, err := reader.ReadArtifact(ctx, teamScope, "art-"+strings.Repeat("0", 32)+"@1"); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("unknown ref: %v", err)
	}
	if _, err := reader.ReadArtifact(ctx, "bad scope!", "art-x@1"); !errors.Is(err, artifact.ErrInvalid) {
		t.Fatalf("bad scope: %v", err)
	}
	if _, err := (ArtifactReader{}).ReadArtifact(ctx, teamScope, "art-x@1"); !errors.Is(err, artifact.ErrUnavailable) {
		t.Fatalf("no service: %v", err)
	}

	// A registered file reads back byte for byte.
	content := "line one\nline two\n"
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	a, err := svc.Register(ctx, artifact.RegisterInput{Scope: teamScope, TaskID: "t-direct", Attempt: 1, Producer: "coder", WorkRoot: root,
		Receipt: executionReceipt("notes.md", hex.EncodeToString(sum[:]), len(content))})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reader.ReadArtifact(ctx, teamScope, a.Ref.String()); err != nil || string(got) != content {
		t.Fatalf("read %q %v", got, err)
	}
	if _, err := reader.ReadArtifact(ctx, teamScope, artifact.Ref{ID: a.Ref.ID, Version: 2}.String()); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
}

func executionReceipt(path, sha string, size int) execution.WriteReceipt {
	return execution.WriteReceipt{Path: path, SHA256: sha, Bytes: int64(size)}
}

// teamWorkspace is the working directory of the worker profile.
func teamWorkspace(t *testing.T, h *teamHarness) string {
	t.Helper()
	c, err := h.svc.config.load()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Profiles {
		if p.ID == workerProfile {
			return p.Grant.Workspace
		}
	}
	t.Fatal("no worker profile")
	return ""
}

// TestReviewAndReworkRunsReceiveTheFilesByReference follows a task through one
// rejection: the review Run and the rework Run are both started with
// references to the files the worker wrote, the snapshot bytes read through
// the Request's reader are the written bytes, and the task still ends done.
func TestReviewAndReworkRunsReceiveTheFilesByReference(t *testing.T) {
	h := readyTeam(t)
	h.exec.verdicts["marker-rework"] = []string{`{"decision":"request_changes","findings":[{"summary":"add a regression test"}]}`}
	ctx := context.Background()
	d := h.say(t, "m-rework", "fix the bug marker-rework")
	h.waitState(t, d.TaskID, task.Done)

	arts, err := h.svc.team.Artifacts.List(ctx, teamScope, d.TaskID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("artifacts %+v %v", arts, err)
	}
	want := arts[0]
	h.exec.mu.Lock()
	seen := append([]seenRequest(nil), h.exec.seen...)
	h.exec.mu.Unlock()
	// worker 1, review 1 (rejects), worker 2, review 2 (approves)
	var kinds []string
	for _, s := range seen {
		if s.review {
			kinds = append(kinds, "review")
		} else {
			kinds = append(kinds, "worker")
		}
	}
	if got := strings.Join(kinds, ","); got != "worker,review,worker,review" {
		t.Fatalf("requests %s", got)
	}
	if len(seen[0].grants) != 0 {
		t.Fatalf("first worker run got references: %+v", seen[0].grants)
	}
	for i, s := range seen[1:] {
		if s.readErr != nil || len(s.grants) != 1 || s.scope != teamScope {
			t.Fatalf("request %d: grants %+v scope %q read error %v", i+1, s.grants, s.scope, s.readErr)
		}
		g := s.grants[0]
		if g.Ref != want.Ref.String() || g.Path != resultFile || g.SHA256 != want.Ref.SHA256 || g.Bytes != int64(len(resultText)) {
			t.Fatalf("request %d: grant %+v, artifact %+v", i+1, g, want)
		}
		if s.read[g.Ref] != resultText {
			t.Fatalf("request %d: read %q through the request's reader", i+1, s.read[g.Ref])
		}
		if !strings.Contains(s.objective, "- ref "+g.Ref+" path "+resultFile) || !strings.Contains(s.objective, execution.ToolArtifactRead) {
			t.Fatalf("request %d: objective lacks the reference list: %s", i+1, s.objective)
		}
	}
	if !seen[2].review && !strings.Contains(seen[2].objective, "add a regression test") {
		t.Fatalf("rework objective lacks the findings: %s", seen[2].objective)
	}
	// The engine kept the references with the Run, in its own order.
	links, err := h.store.Links(ctx, teamScope, d.TaskID)
	if err != nil || len(links) != 4 {
		t.Fatalf("links %+v %v", links, err)
	}
	for _, l := range links {
		run, err := h.svc.Engine.Get(ctx, h.p, l.RunID)
		if err != nil {
			t.Fatal(err)
		}
		wantRefs := 1
		if l.Kind == taskflow.KindWorker && l.Attempt == 1 {
			wantRefs = 0
		}
		if len(run.Artifacts) != wantRefs {
			t.Fatalf("run %s (%s, attempt %d) has %d references", run.ID, l.Kind, l.Attempt, len(run.Artifacts))
		}
	}
}
