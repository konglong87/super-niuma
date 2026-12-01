package taskflow_test

import (
	"context"
	"errors"
	"fmt"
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
