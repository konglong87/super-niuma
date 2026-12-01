package taskflow_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

type recallCall struct {
	task     string
	attempt  int
	assignee string
	origin   taskflow.Origin
}

// fakeMemory answers every recall with the same text and records the calls.
type fakeMemory struct {
	mu    sync.Mutex
	text  string
	err   error
	calls []recallCall
}

func (m *fakeMemory) Recall(_ context.Context, _ control.Principal, taskID string, attempt int, assignee string, o taskflow.Origin) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, recallCall{taskID, attempt, assignee, o})
	return m.text, m.err
}

func (h *harness) workerObjective(id string, attempt int) string {
	h.t.Helper()
	obj, ok := h.eng.objectives["task."+id+"."+string(rune('0'+attempt))+".worker"]
	if !ok {
		h.t.Fatalf("no worker run for %s attempt %d", id, attempt)
	}
	return obj
}

func TestWorkerObjectiveCarriesReviewedMemories(t *testing.T) {
	h := newHarness(t, "alpha")
	h.memory = &fakeMemory{text: "- [global] always answer in short sentences\n- [bot] prefer table-driven tests\n"}
	origin := taskflow.Origin{Chat: "room-1", User: "user-1"}
	res, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "fix the parser", Handle: "alpha", Origin: origin})
	if err != nil || res.Task.State != task.Running {
		t.Fatalf("%+v %v", res, err)
	}
	obj := h.workerObjective("t1", 1)
	if !strings.HasPrefix(obj, "Task:\nfix the parser") || !strings.Contains(obj, "已审核的记忆") || !strings.Contains(obj, "- [bot] prefer table-driven tests") {
		t.Fatalf("objective %q", obj)
	}
	if strings.Index(obj, "fix the parser") > strings.Index(obj, "prefer table-driven tests") {
		t.Fatal("memories must come after the task text")
	}
	mem := h.memory.(*fakeMemory)
	if len(mem.calls) != 1 || mem.calls[0] != (recallCall{"t1", 1, "alpha", origin}) {
		t.Fatalf("recall calls %+v", mem.calls)
	}
}

func TestNoMemorySectionWhenThereAreNoMemories(t *testing.T) {
	h := newHarness(t, "alpha")
	h.memory = &fakeMemory{}
	h.submit("t1", "plain task")
	if obj := h.workerObjective("t1", 1); obj != "Task:\nplain task" {
		t.Fatalf("objective %q", obj)
	}
}

func TestMemorySectionIsBounded(t *testing.T) {
	h := newHarness(t, "alpha")
	h.memory = &fakeMemory{text: strings.Repeat("- [user] "+strings.Repeat("m", 90)+"\n", 400)}
	h.submit("t1", "plain task")
	obj := h.workerObjective("t1", 1)
	if n := len(obj); n > len("Task:\nplain task")+taskflow.MaxMemoryBytes+400 {
		t.Fatalf("objective is %d bytes", n)
	}
}

func TestMemoryFailureLeavesTheTaskToTheNextPass(t *testing.T) {
	h := newHarness(t, "alpha")
	mem := &fakeMemory{err: errors.New("store down")}
	h.memory = mem
	if _, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x", Handle: "alpha"}); err == nil {
		t.Fatal("a transient memory error must surface")
	}
	if h.get("t1").State != task.Routed || len(h.eng.byKey) != 0 {
		t.Fatalf("task %+v runs %d", h.get("t1"), len(h.eng.byKey))
	}
	mem.err, mem.text = nil, "- [global] recovered\n"
	h.settle()
	if h.get("t1").State != task.Running || !strings.Contains(h.workerObjective("t1", 1), "recovered") {
		t.Fatalf("task %+v", h.get("t1"))
	}
}

func TestPermanentMemoryErrorOnlyDropsTheSection(t *testing.T) {
	h := newHarness(t, "alpha")
	h.memory = &fakeMemory{err: control.ErrInvalid}
	h.submit("t1", "plain task")
	if obj := h.workerObjective("t1", 1); strings.Contains(obj, "已审核的记忆") {
		t.Fatalf("objective %q", obj)
	}
}

func grantFor(ref, path string) execution.ArtifactGrant {
	return execution.ArtifactGrant{Ref: ref, Path: path, SHA256: strings.Repeat("a", 64), Bytes: 10}
}

func resolver(known map[string]execution.ArtifactGrant) taskflow.RefResolver {
	return func(_ context.Context, _ control.Principal, refs []string) ([]execution.ArtifactGrant, error) {
		out := make([]execution.ArtifactGrant, 0, len(refs))
		for _, r := range refs {
			g, ok := known[r]
			if !ok {
				return nil, control.ErrNotFound
			}
			out = append(out, g)
		}
		return out, nil
	}
}

func TestTaskRefsBecomeGrantsAndAreListedInTheObjective(t *testing.T) {
	h := newHarness(t, "alpha")
	h.refs = resolver(map[string]execution.ArtifactGrant{"art-one@1": grantFor("art-one@1", "notes/one.md"), "art-two@3": grantFor("art-two@3", "two.md")})
	_, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "continue the work", Handle: "alpha", Refs: []string{"art-one@1", "art-two@3"}})
	if err != nil || h.get("t1").State != task.Running {
		t.Fatalf("%v %+v", err, h.get("t1"))
	}
	run := h.eng.byKey["task.t1.1.worker"]
	if len(run.Artifacts) != 2 || run.Artifacts[0].Ref != "art-one@1" || run.Artifacts[1].Ref != "art-two@3" {
		t.Fatalf("grants %+v", run.Artifacts)
	}
	obj := h.workerObjective("t1", 1)
	for _, want := range []string{"handed over with the task", execution.ToolArtifactRead, "ref art-one@1 path notes/one.md", "ref art-two@3 path two.md"} {
		if !strings.Contains(obj, want) {
			t.Fatalf("objective lacks %q:\n%s", want, obj)
		}
	}
}

func TestTaskRefsThatCannotBeResolvedBlockTheTask(t *testing.T) {
	cases := map[string]taskflow.RefResolver{
		"missing resolver": nil,
		"unknown ref":      resolver(nil),
		"wrong ref back": func(context.Context, control.Principal, []string) ([]execution.ArtifactGrant, error) {
			return []execution.ArtifactGrant{grantFor("art-other@1", "x.md")}, nil
		},
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "alpha")
			h.refs = r
			res, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x", Handle: "alpha", Refs: []string{"art-one@1"}})
			if err != nil || res.Task.State != task.Blocked || len(h.eng.byKey) != 0 {
				t.Fatalf("%+v %v runs=%d", res.Task, err, len(h.eng.byKey))
			}
		})
	}
}

func TestResolverFailureIsRetried(t *testing.T) {
	h := newHarness(t, "alpha")
	fail := true
	good := resolver(map[string]execution.ArtifactGrant{"art-one@1": grantFor("art-one@1", "one.md")})
	h.refs = func(ctx context.Context, p control.Principal, refs []string) ([]execution.ArtifactGrant, error) {
		if fail {
			return nil, control.ErrUnavailable
		}
		return good(ctx, p, refs)
	}
	if _, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x", Handle: "alpha", Refs: []string{"art-one@1"}}); err == nil {
		t.Fatal("expected the transient error")
	}
	fail = false
	h.settle()
	if h.get("t1").State != task.Running {
		t.Fatalf("%+v", h.get("t1"))
	}
}

func TestSubmitRejectsBadOriginAndRefs(t *testing.T) {
	h := newHarness(t, "alpha")
	long := strings.Repeat("c", taskflow.MaxOriginBytes+1)
	for name, in := range map[string]taskflow.SubmitInput{
		"long chat":      {ID: "a", Text: "x", Origin: taskflow.Origin{Chat: long}},
		"control user":   {ID: "b", Text: "x", Origin: taskflow.Origin{User: "u\n1"}},
		"bad ref":        {ID: "c", Text: "x", Refs: []string{"no-version"}},
		"duplicate refs": {ID: "d", Text: "x", Refs: []string{"art-one@1", "art-one@1"}},
	} {
		if _, err := h.service().Submit(context.Background(), h.p, in); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestSameIDWithAnotherOriginOrRefsIsAConflict(t *testing.T) {
	h := newHarness(t, "alpha")
	h.refs = resolver(map[string]execution.ArtifactGrant{"art-one@1": grantFor("art-one@1", "one.md")})
	first := taskflow.SubmitInput{ID: "t1", Text: "x", Handle: "alpha", Origin: taskflow.Origin{Chat: "room"}, Refs: []string{"art-one@1"}}
	if _, err := h.service().Submit(context.Background(), h.p, first); err != nil {
		t.Fatal(err)
	}
	if _, err := h.service().Submit(context.Background(), h.p, first); err != nil {
		t.Fatalf("an identical replay is a no-op: %v", err)
	}
	other := first
	other.Origin = taskflow.Origin{Chat: "elsewhere"}
	if _, err := h.service().Submit(context.Background(), h.p, other); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("origin change: %v", err)
	}
	other = first
	other.Refs = nil
	if _, err := h.service().Submit(context.Background(), h.p, other); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("refs change: %v", err)
	}
}

func TestWorkerObjectiveWithEverythingStaysInsideTheRunLimit(t *testing.T) {
	var findings []taskflow.Finding
	for i := 0; i < taskflow.MaxFindings; i++ {
		findings = append(findings, taskflow.Finding{Summary: strings.Repeat("f", taskflow.MaxFindingBytes)})
	}
	var grants []execution.ArtifactGrant
	for i := 0; i < execution.MaxArtifacts; i++ {
		grants = append(grants, grantFor("art-"+strings.Repeat("x", 60)+string(rune('a'+i%26))+"@1", strings.Repeat("p", 200)+"/file.md"))
	}
	obj := taskflow.WorkerObjectiveForTest(strings.Repeat("t", taskflow.MaxTextBytes), findings, grants, strings.Repeat("m", 10000))
	if len(obj) > control.MaxObjectiveBytes {
		t.Fatalf("worker objective is %d bytes", len(obj))
	}
}
