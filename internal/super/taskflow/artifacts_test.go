package taskflow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// fakeArtifacts keeps versions the way the real service does: registering
// content equal to the latest version of a path changes nothing.
type fakeArtifacts struct {
	mu       sync.Mutex
	versions map[string][]artifact.Artifact // by scope/task/path
	calls    []artifact.RegisterInput
	errs     []error // consumed one per Register call; nil entry = succeed
}

func newFakeArtifacts() *fakeArtifacts {
	return &fakeArtifacts{versions: map[string][]artifact.Artifact{}}
}

func (f *fakeArtifacts) Register(_ context.Context, in artifact.RegisterInput) (artifact.Artifact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return artifact.Artifact{}, err
		}
	}
	k := in.Scope + "/" + in.TaskID + "/" + in.Receipt.Path
	list := f.versions[k]
	if n := len(list); n > 0 && list[n-1].Ref.SHA256 == in.Receipt.SHA256 {
		return list[n-1], nil
	}
	a := artifact.Artifact{
		Ref:   artifact.Ref{ID: artifact.NewID(in.Scope, in.TaskID, in.Receipt.Path), Version: uint64(len(list) + 1), SHA256: in.Receipt.SHA256},
		Scope: in.Scope, TaskID: in.TaskID, Path: in.Receipt.Path, Attempt: in.Attempt, Producer: in.Producer, Bytes: in.Receipt.Bytes, CreatedAtMS: 1,
	}
	f.versions[k] = append(list, a)
	return a, nil
}

func (f *fakeArtifacts) List(_ context.Context, scope, taskID string) ([]artifact.Artifact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []artifact.Artifact
	for k, list := range f.versions {
		if strings.HasPrefix(k, scope+"/"+taskID+"/") {
			out = append(out, list[len(list)-1])
		}
	}
	return out, nil
}

func (f *fakeArtifacts) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeArtifacts) latest(scope, taskID, path string) []artifact.Artifact {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]artifact.Artifact(nil), f.versions[scope+"/"+taskID+"/"+path]...)
}

// crashArtifacts kills the "process" right after a successful registration.
type crashArtifacts struct {
	taskflow.Artifacts
	c *crasher
}

func (a crashArtifacts) Register(ctx context.Context, in artifact.RegisterInput) (artifact.Artifact, error) {
	out, err := a.Artifacts.Register(ctx, in)
	if err == nil {
		err = a.c.hit()
	}
	return out, err
}

func receipt(path, content string) execution.WriteReceipt {
	return execution.WriteReceipt{Path: path, SHA256: fmt.Sprintf("%064x", len(content)*7+int(content[0])), Bytes: int64(len(content)), AttemptID: "claim"}
}

// deliverWith scripts the worker Run of an attempt to succeed having written files.
func (h *harness) deliverWith(id string, attempt int, writes ...execution.WriteReceipt) {
	h.eng.set(fmt.Sprintf("task.%s.%d.worker", id, attempt), result{status: control.Delivered, text: "worker output", writes: writes})
}

func artifactHarness(t *testing.T) *harness {
	h := newHarness(t, "alpha")
	h.arts = newFakeArtifacts()
	return h
}

func TestWriteReceiptsAreRegisteredBeforeReview(t *testing.T) {
	h := artifactHarness(t)
	h.deliverWith("t1", 1, receipt("report.md", "first"), receipt("data/out.csv", "second"))
	h.approve("t1", 1)
	h.submit("t1", "write a report")
	h.settle()
	if tk := h.get("t1"); tk.State != task.Done {
		t.Fatalf("task %+v", tk)
	}
	if got := h.arts.callCount(); got != 2 {
		t.Fatalf("register calls %d", got)
	}
	for _, c := range h.arts.calls {
		if c.Scope != "team" || c.TaskID != "t1" || c.Attempt != 1 || c.Producer != "alpha" || c.WorkRoot != fakeWorkspace {
			t.Fatalf("register input %+v", c)
		}
	}
	list, _ := h.arts.List(context.Background(), "team", "t1")
	if len(list) != 2 {
		t.Fatalf("artifacts %+v", list)
	}
	// Registration comes before the task is handed to review.
	if got := h.states("t1"); fmt.Sprint(got) != "[recorded routed running needs_review in_review done]" {
		t.Fatalf("states %v", got)
	}
}

func TestNoWriteReceiptsGoStraightToReview(t *testing.T) {
	h := artifactHarness(t)
	h.deliver("t1", 1)
	h.approve("t1", 1)
	h.submit("t1", "answer a question")
	h.settle()
	if tk := h.get("t1"); tk.State != task.Done || h.arts.callCount() != 0 {
		t.Fatalf("task %+v, register calls %d", tk, h.arts.callCount())
	}
}

func TestChangedFileBlocksTheTask(t *testing.T) {
	h := artifactHarness(t)
	h.deliverWith("t1", 1, receipt("report.md", "first"))
	h.arts.errs = []error{fmt.Errorf("register: %w", artifact.ErrChanged)}
	h.submit("t1", "write a report")
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Blocked || !strings.Contains(h.lastReason("t1"), "report.md changed after the worker wrote it") {
		t.Fatalf("task %+v reason %q", tk, h.lastReason("t1"))
	}
	if len(h.eng.keys()) != 1 {
		t.Fatalf("a blocked task must not start a review or another worker: %v", h.eng.keys())
	}
}

func TestUnstorableFileBlocksTheTask(t *testing.T) {
	h := artifactHarness(t)
	h.deliverWith("t1", 1, receipt("report.md", "first"))
	h.arts.errs = []error{artifact.ErrInvalid}
	h.submit("t1", "write a report")
	h.settle()
	if tk := h.get("t1"); tk.State != task.Blocked || !strings.Contains(h.lastReason("t1"), "cannot be registered") {
		t.Fatalf("task %+v reason %q", tk, h.lastReason("t1"))
	}
}

func TestStorageErrorIsRetriedOnTheNextPass(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "write a report") // the worker is still running
	h.deliverWith("t1", 1, receipt("report.md", "first"))
	h.approve("t1", 1)
	h.arts.errs = []error{artifact.ErrUnavailable, artifact.ErrUnavailable}
	for i := 0; i < 2; i++ {
		_, err := h.service().Reconcile(context.Background(), h.p)
		if !errors.Is(err, artifact.ErrUnavailable) {
			t.Fatalf("pass %d: %v", i, err)
		}
		if st := h.get("t1").State; st != task.Running {
			t.Fatalf("pass %d: task is %s, want running", i, st)
		}
	}
	h.settle()
	if tk := h.get("t1"); tk.State != task.Done {
		t.Fatalf("task %+v", tk)
	}
	if got := len(h.arts.latest("team", "t1", "report.md")); got != 1 {
		t.Fatalf("%d versions", got)
	}
}

// TestCrashAfterEachRegistrationIsRepaired kills the process after the first,
// second and third registration and checks a fresh service completes the
// task, with one version per file.
func TestCrashAfterEachRegistrationIsRepaired(t *testing.T) {
	files := []execution.WriteReceipt{receipt("a.md", "one"), receipt("b.md", "two!"), receipt("c.md", "three")}
	for n := 1; n <= len(files); n++ {
		h := artifactHarness(t)
		h.submit("t1", "write three files") // the worker is still running
		h.deliverWith("t1", 1, files...)
		h.approve("t1", 1)
		// Only registrations happen from here to the review step, so the n-th
		// counted mutation is the n-th registration.
		h.crash.left = n
		_, err := h.service().Reconcile(context.Background(), h.p)
		if !errors.Is(err, errCrash) {
			t.Fatalf("n=%d: want the simulated crash, got %v", n, err)
		}
		if st := h.get("t1").State; st != task.Running {
			t.Fatalf("n=%d: task is %s after the crash", n, st)
		}
		h.settle()
		if tk := h.get("t1"); tk.State != task.Done {
			t.Fatalf("n=%d: task %+v", n, tk)
		}
		for _, f := range files {
			if got := h.arts.latest("team", "t1", f.Path); len(got) != 1 || got[0].Ref.Version != 1 {
				t.Fatalf("n=%d: %s versions %+v", n, f.Path, got)
			}
		}
	}
}

func refsOf(h *harness, key string) []string {
	var out []string
	for _, g := range h.eng.artifacts(key) {
		out = append(out, g.Ref+" "+g.Path)
	}
	return out
}

func TestReviewRunGetsTheFilesByReference(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "write the notes")
	bulk := strings.Repeat("word ", 2000) // 10000 bytes: far over the summary limit
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: bulk, writes: []execution.WriteReceipt{receipt("b.md", "bee"), receipt("a.md", "ay")}})
	h.reconcile()
	if st := h.get("t1").State; st != task.InReview {
		t.Fatalf("task is %s", st)
	}
	grants := h.eng.artifacts("task.t1.1.review")
	if len(grants) != 2 {
		t.Fatalf("grants %+v", grants)
	}
	for _, g := range grants {
		want := h.arts.latest("team", "t1", g.Path)[0]
		if g.Ref != want.Ref.String() || g.SHA256 != want.Ref.SHA256 || g.Bytes != want.Bytes || !strings.HasSuffix(g.Ref, "@1") {
			t.Fatalf("grant %+v, artifact %+v", g, want)
		}
	}
	obj := h.eng.objective("task.t1.1.review")
	for _, g := range grants {
		if !strings.Contains(obj, "- ref "+g.Ref+" path "+g.Path+" bytes ") {
			t.Fatalf("objective lacks %s: %s", g.Ref, obj)
		}
	}
	if !strings.Contains(obj, execution.ToolArtifactRead) || !strings.Contains(obj, "write the notes") || !strings.Contains(obj, `"decision"`) {
		t.Fatalf("objective %s", obj)
	}
	// Only a short summary of the result is pasted, cut on a character boundary.
	if strings.Count(obj, "word ") > taskflow.MaxSummaryBytes/5+1 || len(obj) > 4000 || !strings.Contains(obj, "[truncated]") {
		t.Fatalf("objective carries too much of the result: %d bytes", len(obj))
	}
	h.approve("t1", 1)
	h.settle()
	if h.get("t1").State != task.Done {
		t.Fatalf("task %+v", h.get("t1"))
	}
}

func TestReviewWithoutFilesKeepsTheFullResult(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "answer")
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: strings.Repeat("a", 6000)})
	h.reconcile()
	if got := h.eng.artifacts("task.t1.1.review"); len(got) != 0 {
		t.Fatalf("grants %+v", got)
	}
	if obj := h.eng.objective("task.t1.1.review"); strings.Contains(obj, "<artifacts>") || !strings.Contains(obj, strings.Repeat("a", 6000)) {
		t.Fatalf("objective %.200s", obj)
	}
}

func TestReworkRunGetsThePreviousFilesAndFindings(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "write")
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "v1", writes: []execution.WriteReceipt{receipt("a.md", "draft"), receipt("b.md", "other")}})
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"tighten a.md"}]}`})
	h.settle()
	tk := h.get("t1")
	if tk.Attempt != 2 || tk.State != task.Running {
		t.Fatalf("task %+v", tk)
	}
	first := refsOf(h, "task.t1.1.review")
	if len(first) != 2 {
		t.Fatalf("review refs %v", first)
	}
	if got := refsOf(h, "task.t1.2.worker"); !slices.Equal(got, first) {
		t.Fatalf("rework refs %v, want %v", got, first)
	}
	obj := h.eng.objective("task.t1.2.worker")
	for _, want := range []string{"1. tighten a.md", execution.ToolArtifactRead, "path a.md", "path b.md"} {
		if !strings.Contains(obj, want) {
			t.Fatalf("rework objective lacks %q: %s", want, obj)
		}
	}
	// The second attempt rewrites a.md: the next review sees version 2 of it
	// and the unchanged b.md is not part of that attempt.
	h.eng.set("task.t1.2.worker", result{status: control.Delivered, text: "v2", writes: []execution.WriteReceipt{receipt("a.md", "better draft")}})
	h.reconcile()
	got := refsOf(h, "task.t1.2.review")
	if len(got) != 1 || !strings.HasSuffix(strings.Fields(got[0])[0], "@2") || !strings.HasSuffix(got[0], "a.md") {
		t.Fatalf("second review refs %v", got)
	}
	h.approve("t1", 2)
	h.settle()
	if h.get("t1").State != task.Done {
		t.Fatalf("task %+v", h.get("t1"))
	}
}

func TestReworkAfterAFailedAttemptKeepsTheReviewedFiles(t *testing.T) {
	h := newHarness(t, "alpha", "beta", "gamma")
	h.arts = newFakeArtifacts()
	h.submit("t1", "write")
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "v1", writes: []execution.WriteReceipt{receipt("a.md", "draft")}})
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"fix"}]}`})
	h.eng.set("task.t1.2.worker", result{status: control.Failed, safe: workerFault})
	h.settle()
	if tk := h.get("t1"); tk.Attempt != 3 {
		t.Fatalf("task %+v", tk)
	}
	if got := refsOf(h, "task.t1.3.worker"); len(got) != 1 || !strings.HasSuffix(got[0], "a.md") {
		t.Fatalf("refs after a failed rework %v", got)
	}
}

func TestMoreThanThirtyTwoFilesAreCutByPath(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "write many")
	var writes []execution.WriteReceipt
	for i := 39; i >= 0; i-- { // out of order on purpose
		writes = append(writes, receipt(fmt.Sprintf("f%02d.md", i), "x"))
	}
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "done", writes: writes})
	h.reconcile()
	grants := h.eng.artifacts("task.t1.1.review")
	if len(grants) != execution.MaxArtifacts {
		t.Fatalf("%d grants", len(grants))
	}
	paths := map[string]bool{}
	for _, g := range grants {
		paths[g.Path] = true
	}
	for i := 0; i < 40; i++ {
		if got := paths[fmt.Sprintf("f%02d.md", i)]; got != (i < execution.MaxArtifacts) {
			t.Fatalf("f%02d.md granted=%v", i, got)
		}
	}
	obj := h.eng.objective("task.t1.1.review")
	if !strings.Contains(obj, "8 more artifacts are not listed here.") || len(obj) > control.MaxObjectiveBytes {
		t.Fatalf("objective (%d bytes) lacks the omitted note", len(obj))
	}
}

func TestLongPathsStayInsideTheObjectiveLimit(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", strings.Repeat("t", taskflow.MaxTextBytes-100))
	var writes []execution.WriteReceipt
	for i := 0; i < execution.MaxArtifacts; i++ {
		writes = append(writes, receipt(fmt.Sprintf("%02d-%s.md", i, strings.Repeat("d", 900)), "x"))
	}
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: strings.Repeat("s", 9000), writes: writes})
	h.reconcile()
	obj := h.eng.objective("task.t1.1.review")
	if len(obj) > control.MaxObjectiveBytes || !strings.Contains(obj, "more artifacts are not listed here.") || len(h.eng.artifacts("task.t1.1.review")) != execution.MaxArtifacts {
		t.Fatalf("objective %d bytes, grants %d", len(obj), len(h.eng.artifacts("task.t1.1.review")))
	}
}

func TestReplayWithAChangedFileSetBlocksInsteadOfRetrying(t *testing.T) {
	h := artifactHarness(t)
	h.submit("t1", "write")
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "v1", writes: []execution.WriteReceipt{receipt("a.md", "draft")}})
	// Die right after the review Run was created, before its link was stored.
	h.crash.left = 4
	if _, err := h.service().Reconcile(context.Background(), h.p); !errors.Is(err, errCrash) {
		t.Fatalf("want the simulated crash, got %v", err)
	}
	if len(h.eng.keys()) != 2 {
		t.Fatalf("keys %v", h.eng.keys())
	}
	// Meanwhile a newer version of the file appears.
	if _, err := h.arts.Register(context.Background(), artifact.RegisterInput{Scope: "team", TaskID: "t1", Attempt: 1, Producer: "alpha", WorkRoot: fakeWorkspace, Receipt: receipt("a.md", "edited later")}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if tk := h.get("t1"); tk.State != task.Blocked || !strings.Contains(h.lastReason("t1"), "review run refused to start") {
		t.Fatalf("task %+v reason %q", tk, h.lastReason("t1"))
	}
}

// TestCrashAtAnyStepKeepsTheReferenceSetStable repeats the crash sweep with
// files in play: whatever step dies, the replayed Runs carry the references
// they were first started with, so no start ever conflicts.
func TestCrashAtAnyStepKeepsTheReferenceSetStable(t *testing.T) {
	crashes := 0
	for n := 1; n < 200; n++ {
		h := newHarness(t, "alpha", "beta")
		h.arts = newFakeArtifacts()
		h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "v1", writes: []execution.WriteReceipt{receipt("a.md", "draft"), receipt("b.md", "other")}})
		h.eng.set("task.t1.1.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"fix a.md"}]}`})
		h.eng.set("task.t1.2.worker", result{status: control.Delivered, text: "v2", writes: []execution.WriteReceipt{receipt("a.md", "better draft")}})
		h.approve("t1", 2)
		h.crash.left = n
		ctx := context.Background()
		if _, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "write"}); err != nil && !errors.Is(err, errCrash) {
			t.Fatalf("n=%d: submit: %v", n, err)
		}
		for i := 0; i < 40 && h.get2("t1").State != task.Done; i++ {
			if _, err := h.service().Reconcile(ctx, h.p); err != nil && !errors.Is(err, errCrash) {
				t.Fatalf("n=%d: reconcile: %v", n, err)
			}
			if h.get2("t1").ID == "" {
				if _, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "write"}); err != nil && !errors.Is(err, errCrash) {
					t.Fatalf("n=%d: resubmit: %v", n, err)
				}
			}
		}
		if !h.crash.fired() {
			break
		}
		crashes++
		if tk := h.get2("t1"); tk.State != task.Done || tk.Attempt != 2 {
			t.Fatalf("n=%d: task %+v (%s)", n, tk, h.lastReason("t1"))
		}
		if a, b := refsOf(h, "task.t1.1.review"), refsOf(h, "task.t1.2.worker"); len(a) != 2 || !slices.Equal(a, b) {
			t.Fatalf("n=%d: refs %v vs %v", n, a, b)
		}
		if got := refsOf(h, "task.t1.2.review"); len(got) != 1 || !strings.HasSuffix(strings.Fields(got[0])[0], "@2") {
			t.Fatalf("n=%d: second review refs %v", n, got)
		}
	}
	if crashes < 20 {
		t.Fatalf("only %d crash points exercised", crashes)
	}
}

func TestSamePathWrittenTwiceRegistersTheLastReceipt(t *testing.T) {
	h := artifactHarness(t)
	h.deliverWith("t1", 1, receipt("a.md", "draft"), receipt("a.md", "final text"))
	h.approve("t1", 1)
	h.submit("t1", "write")
	h.settle()
	got := h.arts.latest("team", "t1", "a.md")
	if len(got) != 1 || got[0].Ref.SHA256 != receipt("a.md", "final text").SHA256 {
		t.Fatalf("versions %+v", got)
	}
	if h.arts.callCount() != 1 {
		t.Fatalf("register calls %d", h.arts.callCount())
	}
}

func TestReworkWithChangedFileAddsAVersion(t *testing.T) {
	h := artifactHarness(t)
	h.deliverWith("t1", 1, receipt("a.md", "draft"))
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"fix it"}]}`})
	h.deliverWith("t1", 2, receipt("a.md", "better draft"))
	h.approve("t1", 2)
	h.submit("t1", "write")
	h.settle()
	if tk := h.get("t1"); tk.State != task.Done {
		t.Fatalf("task %+v", tk)
	}
	got := h.arts.latest("team", "t1", "a.md")
	if len(got) != 2 || got[0].Attempt != 1 || got[1].Attempt != 2 || got[1].Ref.Version != 2 {
		t.Fatalf("versions %+v", got)
	}
}
