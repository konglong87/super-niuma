package taskflow_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// scenario scripts a task that goes through every kind of step: the first
// worker fails, the second is sent back by the reviewer, the third is approved.
func scenario(h *harness) {
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: "execution_failed"})
	h.deliver("t1", 2)
	h.eng.set("task.t1.2.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"add tests"}]}`})
	h.deliver("t1", 3)
	h.approve("t1", 3)
}

var scenarioKeys = []string{"task.t1.1.worker", "task.t1.2.review", "task.t1.2.worker", "task.t1.3.review", "task.t1.3.worker"}

// TestCrashAfterAnyStepIsRepairedByReconcile kills the "process" right after
// each mutation in turn (task write, link write, input write, Run start) and
// checks that a fresh Service finishes the task with exactly one Run per
// request key and a gap-free, legal history.
func TestCrashAfterAnyStepIsRepairedByReconcile(t *testing.T) {
	crashes := 0
	for n := 1; n < 200; n++ {
		h := newHarness(t, "alpha", "beta", "gamma")
		scenario(h)
		h.crash.left = n
		ctx := context.Background()
		_, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "ship it"})
		if err != nil && !errors.Is(err, errCrash) {
			t.Fatalf("n=%d: submit: %v", n, err)
		}
		for i := 0; i < 40 && h.get2("t1").State != task.Done; i++ {
			if _, err := h.service().Reconcile(ctx, h.p); err != nil && !errors.Is(err, errCrash) {
				t.Fatalf("n=%d: reconcile: %v", n, err)
			}
			if h.get2("t1").ID == "" {
				// The crash hit before the task row existed; the requester submits again.
				if _, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "ship it"}); err != nil && !errors.Is(err, errCrash) {
					t.Fatalf("n=%d: resubmit: %v", n, err)
				}
			}
		}
		if !h.crash.fired() {
			if n == 1 {
				t.Fatal("no mutation counted")
			}
			break // n is past the last mutation: every earlier step has been exercised
		}
		crashes++
		tk := h.get2("t1")
		if tk.State != task.Done || tk.Attempt != 3 || tk.Failures != 1 || tk.ReviewCycles != 1 {
			t.Fatalf("n=%d: final task %+v", n, tk)
		}
		if got := h.eng.keys(); !reflect.DeepEqual(got, scenarioKeys) {
			t.Fatalf("n=%d: run keys %v", n, got)
		}
		evs, _ := h.tasks.Events(ctx, h.p, "t1")
		for i, e := range evs {
			if e.Seq != uint64(i+1) {
				t.Fatalf("n=%d: event gap at %d", n, i)
			}
		}
		as := h.assignments("t1")
		if len(as) != 3 || !reflect.DeepEqual(as[1].Excluded, []string{"alpha"}) || !reflect.DeepEqual(as[2].Excluded, []string{"alpha"}) {
			t.Fatalf("n=%d: assignments %+v", n, as)
		}
	}
	t.Logf("%d crash points exercised", crashes)
	if crashes < 20 {
		t.Fatalf("only %d crash points exercised", crashes)
	}
}

// get2 is get that tolerates a task that does not exist yet.
func (h *harness) get2(id string) task.Task {
	tk, err := h.tasks.Get(context.Background(), h.p, id)
	if errors.Is(err, control.ErrNotFound) {
		return task.Task{}
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return tk
}
