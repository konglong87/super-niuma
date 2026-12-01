package taskflow_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

func TestClarifyTimeoutCancelsAStaleTaskWithAReason(t *testing.T) {
	h := newHarness(t, "alpha")
	h.asg.clarify = true
	if res := h.submit("t1", "something vague"); !res.Clarify {
		t.Fatalf("%+v", res)
	}
	h.asg.clarify = true
	created := h.get("t1").UpdatedAt

	// Just inside the limit: the task keeps waiting.
	h.now = created.Add(taskflow.ClarifyTimeout)
	if rep := h.reconcile(); rep.Moved != 0 || h.get("t1").State != task.Recorded {
		t.Fatalf("expired too early: %+v %s", rep, h.get("t1").State)
	}

	// One second past it, Reconcile cancels the task and says why.
	h.now = created.Add(taskflow.ClarifyTimeout + time.Second)
	if rep := h.reconcile(); rep.Moved != 1 {
		t.Fatalf("report %+v", rep)
	}
	if got := h.get("t1"); got.State != task.Cancelled {
		t.Fatalf("state %s", got.State)
	}
	if got := h.lastReason("t1"); got != "等待澄清超时" {
		t.Fatalf("reason %q", got)
	}
	wantStates(t, h.states("t1"), task.Recorded, task.Cancelled)

	// Nothing more happens, and the model was not asked again.
	calls := h.asg.callCount()
	if rep := h.reconcile(); rep.Moved != 0 || h.asg.callCount() != calls {
		t.Fatalf("a cancelled task moved again: %+v", rep)
	}
}

func TestClarifyTimeoutLeavesOtherTasksAlone(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("running", "do the work")
	h.asg.clarify = true
	h.submit("waiting", "something vague")
	created := h.get("waiting").UpdatedAt

	h.now = created.Add(taskflow.ClarifyTimeout + time.Hour)
	h.reconcile()
	if got := h.get("running").State; got != task.Running {
		t.Fatalf("a running task was touched: %s", got)
	}
	if got := h.get("waiting").State; got != task.Cancelled {
		t.Fatalf("waiting task: %s", got)
	}
}

func TestClarifiedSubmitStillWorksJustBeforeTheTimeout(t *testing.T) {
	h := newHarness(t, "alpha")
	h.asg.clarify = true
	h.submit("t1", "something vague")
	created := h.get("t1").UpdatedAt
	h.now = created.Add(taskflow.ClarifyTimeout - time.Hour)
	h.asg.clarify = false
	res, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "now specific", Handle: "alpha"})
	if err != nil || res.Task.State != task.Running {
		t.Fatalf("%+v %v", res, err)
	}
}

// gate makes the first Assign call announce itself and wait until released.
func gate(h *harness) (entered <-chan struct{}, release func()) {
	in := make(chan struct{})
	out := make(chan struct{})
	var once sync.Once
	h.asg.hook = func() {
		once.Do(func() {
			close(in)
			<-out
		})
	}
	var rel sync.Once
	return in, func() { rel.Do(func() { close(out) }) }
}

// A Reconcile pass that meets a task a Submit is still driving leaves it be.
func TestReconcileSkipsATaskASubmitIsDriving(t *testing.T) {
	h := newHarness(t, "alpha")
	s := h.service()
	entered, release := gate(h)
	defer release()
	ctx := context.Background()

	done := make(chan error, 1)
	go func() {
		_, err := s.Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "build it"})
		done <- err
	}()
	<-entered // Submit has created the task and is inside the Assigner.

	rep, err := s.Reconcile(ctx, h.p)
	if err != nil || rep.Moved != 0 {
		t.Fatalf("reconcile during submit: %+v %v", rep, err)
	}
	if n := h.asg.callCount(); n != 0 {
		t.Fatalf("the assigner finished %d calls while the first was still running", n)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := h.asg.callCount(); n != 1 || h.get("t1").State != task.Running {
		t.Fatalf("assigner calls %d, state %s", n, h.get("t1").State)
	}
	if n := taskflow.LockedTasksForTest(s); n != 0 {
		t.Fatalf("%d lock entries leaked", n)
	}
}

// A Submit that meets a Reconcile pass driving the same task waits for it and
// then finds the task already routed.
func TestSubmitWaitsForAReconcileDrivingTheTask(t *testing.T) {
	h := newHarness(t, "alpha")
	s := h.service()
	ctx := context.Background()
	// The state a crash between recording the input and driving leaves behind.
	in := taskflow.Input{TaskID: "t1", Text: "build it"}
	if _, err := h.store.InsertInput(ctx, h.p.Scope, in); err != nil {
		t.Fatal(err)
	}
	if _, err := h.tasks.Create(ctx, h.p, task.CreateInput{ID: "t1", Title: "build it"}); err != nil {
		t.Fatal(err)
	}
	entered, release := gate(h)
	defer release()

	rdone := make(chan error, 1)
	go func() {
		_, err := s.Reconcile(ctx, h.p)
		rdone <- err
	}()
	<-entered

	sdone := make(chan taskflow.SubmitResult, 1)
	go func() {
		res, err := s.Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "build it"})
		if err != nil {
			t.Error(err)
		}
		sdone <- res
	}()
	// Give the Submit time to reach the lock; it must not reach the Assigner.
	time.Sleep(50 * time.Millisecond)
	if n := h.asg.callCount(); n != 0 {
		t.Fatalf("%d assigner calls finished while the first was held", n)
	}
	release()
	if err := <-rdone; err != nil {
		t.Fatal(err)
	}
	res := <-sdone
	if n := h.asg.callCount(); n != 1 {
		t.Fatalf("assigner called %d times", n)
	}
	if res.Task.State != task.Running || res.Task.Attempt != 1 {
		t.Fatalf("submit result %+v", res.Task)
	}
	if n := taskflow.LockedTasksForTest(s); n != 0 {
		t.Fatalf("%d lock entries leaked", n)
	}
}

// Many submitters and scans of one new task at once classify it once.
func TestConcurrentSubmitAndReconcileAssignOnce(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	s := h.service()
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := s.Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "build it"}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Reconcile(ctx, h.p); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := h.asg.callCount(); n != 1 {
		t.Fatalf("assigner called %d times", n)
	}
	if got := h.get("t1"); got.State != task.Running || got.Attempt != 1 {
		t.Fatalf("task %+v", got)
	}
	if got := h.eng.keys(); len(got) != 1 {
		t.Fatalf("runs %v", got)
	}
	if n := taskflow.LockedTasksForTest(s); n != 0 {
		t.Fatalf("%d lock entries leaked", n)
	}
}

func TestSubmitGivesUpWaitingWhenTheContextEnds(t *testing.T) {
	h := newHarness(t, "alpha")
	s := h.service()
	entered, release := gate(h)
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := s.Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "build it"})
		done <- err
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := s.Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "build it"}); err == nil {
		t.Fatal("a Submit waiting for a held task did not give up")
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := taskflow.LockedTasksForTest(s); n != 0 {
		t.Fatalf("%d lock entries leaked", n)
	}
}
