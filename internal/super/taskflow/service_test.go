package taskflow_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

func wantStates(t *testing.T, got []task.State, want ...task.State) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %v, want %v", got, want)
	}
}

func TestHappyPathWithReviewer(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	res := h.submit("t1", "Write the release notes\nfor version 2")
	if res.Clarify || res.Task.State != task.Running || res.Task.Assignee != "alpha" || res.Task.Title != "Write the release notes" {
		t.Fatalf("submit result: %+v", res)
	}
	if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker"}) {
		t.Fatalf("keys: %v", got)
	}
	if h.eng.profiles["task.t1.1.worker"] != "profile-alpha" || !strings.Contains(h.eng.objective("task.t1.1.worker"), "Write the release notes\nfor version 2") {
		t.Fatalf("worker run: profile %q objective %q", h.eng.profiles["task.t1.1.worker"], h.eng.objective("task.t1.1.worker"))
	}
	// The worker is still running: a scan changes nothing.
	h.eng.set("task.t1.1.worker", result{status: control.Running})
	if rep := h.reconcile(); rep.Moved != 0 || h.get("t1").State != task.Running {
		t.Fatalf("scan moved a running task: %+v", rep)
	}
	h.eng.set("task.t1.1.worker", result{status: control.Delivered, text: "THE NOTES"})
	h.reconcile()
	if tk := h.get("t1"); tk.State != task.InReview {
		t.Fatalf("after delivery: %s", tk.State)
	}
	review := h.eng.objective("task.t1.1.review")
	if h.eng.profiles["task.t1.1.review"] != "profile-rev" || !strings.Contains(review, "THE NOTES") || !strings.Contains(review, "Write the release notes") || !strings.Contains(review, `"decision"`) {
		t.Fatalf("review objective: %q", review)
	}
	h.approve("t1", 1)
	h.settle()
	wantStates(t, h.states("t1"), task.Recorded, task.Routed, task.Running, task.NeedsReview, task.InReview, task.Done)
	if h.get("t1").State != task.Done {
		t.Fatal("not done")
	}
}

func TestNeedsClarificationStaysRecorded(t *testing.T) {
	h := newHarness(t, "alpha")
	h.asg.clarify = true
	res := h.submit("t1", "do something vague")
	if !res.Clarify || res.Task.State != task.Recorded || len(h.eng.keys()) != 0 {
		t.Fatalf("result %+v keys %v", res, h.eng.keys())
	}
	calls := h.asg.callCount()
	h.settle()
	if h.asg.callCount() != calls || h.get("t1").State != task.Recorded {
		t.Fatal("Reconcile retried a task that waits for clarification")
	}
	// Same ID with more input resumes it.
	h.asg.clarify = false
	res, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "do something specific", Handle: "alpha"})
	if err != nil || res.Clarify || res.Task.State != task.Running || res.Task.Assignee != "alpha" {
		t.Fatalf("clarified submit: %+v %v", res, err)
	}
	if !strings.Contains(h.eng.objective("task.t1.1.worker"), "do something specific") {
		t.Fatal("the run did not use the clarified text")
	}
}

func TestNoWorkerAtSubmitWaitsToo(t *testing.T) {
	h := newHarness(t)
	res := h.submit("t1", "anything")
	if !res.Clarify || res.Task.State != task.Recorded {
		t.Fatalf("%+v", res)
	}
}

func TestFailureRedispatchesExcludingEveryFailedAssignee(t *testing.T) {
	h := newHarness(t, "alpha", "beta", "gamma")
	h.submit("t1", "build it")
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile()
	tk := h.get("t1")
	if tk.State != task.Running || tk.Attempt != 2 || tk.Assignee != "beta" || tk.Failures != 1 {
		t.Fatalf("after first failure: %+v", tk)
	}
	if got := h.asg.last().excluded; !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Fatalf("excluded %v", got)
	}
	h.eng.set("task.t1.2.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile()
	tk = h.get("t1")
	if tk.State != task.Running || tk.Attempt != 3 || tk.Assignee != "gamma" {
		t.Fatalf("after second failure: %+v", tk)
	}
	if got := h.asg.last().excluded; !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Fatalf("excluded %v", got)
	}
	as := h.assignments("t1")
	if len(as) != 3 || !reflect.DeepEqual(as[2].Excluded, []string{"alpha", "beta"}) || !strings.Contains(h.lastReasonOf(t, "t1", task.Routed), "run failed") {
		t.Fatalf("assignments %+v", as)
	}
	// Distinct Runs, one per attempt.
	if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker", "task.t1.2.worker", "task.t1.3.worker"}) {
		t.Fatalf("keys %v", got)
	}
}

func (h *harness) lastReasonOf(t *testing.T, id string, to task.State) string {
	t.Helper()
	evs, _ := h.tasks.Events(context.Background(), h.p, id)
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].To == to {
			return evs[i].Reason
		}
	}
	return ""
}

func TestRetriesExhaustedBlocks(t *testing.T) {
	h := newHarness(t, "alpha", "beta", "gamma", "delta")
	h.submit("t1", "build it")
	for i := 1; i <= task.MaxAttempts; i++ {
		h.eng.set("task.t1."+string(rune('0'+i))+".worker", result{status: control.Failed, safe: workerFault})
	}
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Blocked || tk.Failures != task.MaxAttempts || tk.Attempt != task.MaxAttempts {
		t.Fatalf("%+v", tk)
	}
	// The assigner was asked for the second and third attempts only (initial + 2 redispatches).
	if n := h.asg.callCount(); n != 3 {
		t.Fatalf("assigner calls: %d", n)
	}
	if len(h.eng.keys()) != 3 {
		t.Fatalf("keys %v", h.eng.keys())
	}
}

func TestFailedHistorySurvivesBudgetBlockAndUnblock(t *testing.T) {
	h := newHarness(t, "alpha", "beta", "gamma", "delta")
	h.submit("t1", "build it")
	for _, k := range []string{"1", "2", "3", "4"} {
		h.eng.set("task.t1."+k+".worker", result{status: control.Failed, safe: workerFault})
	}
	h.settle()
	if h.get("t1").State != task.Blocked {
		t.Fatal("not blocked")
	}
	tk := h.get("t1")
	if _, err := h.tasks.Unblock(context.Background(), h.p, "t1", tk.Version, "operator retry", task.Assignment{Assignee: "delta", Candidates: []string{"delta"}, Excluded: []string{}, Basis: task.BasisExplicit}); err != nil {
		t.Fatal(err)
	}
	h.settle() // attempt 4 fails; nobody is left, so the task blocks
	tk = h.get("t1")
	if tk.State != task.Blocked || tk.Attempt != 4 {
		t.Fatalf("%+v", tk)
	}
	got := append([]string{}, h.asg.last().excluded...)
	if !reflect.DeepEqual(got, []string{"alpha", "beta", "gamma", "delta"}) {
		t.Fatalf("excluded after unblock: %v", got)
	}
}

func TestExplicitHandleIsDroppedOnceItHasFailed(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	if _, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x", Handle: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if got := h.asg.last().handle; got != "alpha" {
		t.Fatalf("handle %q", got)
	}
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile()
	if c := h.asg.last(); c.handle != "" || !reflect.DeepEqual(c.excluded, []string{"alpha"}) || h.get("t1").Assignee != "beta" {
		t.Fatalf("redispatch call %+v assignee %s", c, h.get("t1").Assignee)
	}
}

func TestFailureWithNobodyLeftBlocksInsteadOfFailing(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile()
	tk := h.get("t1")
	if tk.State != task.Blocked || tk.Failures != 0 || !strings.Contains(h.lastReason("t1"), "no other worker") {
		t.Fatalf("%+v %q", tk, h.lastReason("t1"))
	}
}

func TestNeedsAttentionBlocksWithoutRedispatch(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "x")
	calls := h.asg.callCount()
	h.eng.set("task.t1.1.worker", result{status: control.NeedsAttention, safe: "lease_lost"})
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Blocked || tk.Failures != 0 || h.asg.callCount() != calls || len(h.eng.keys()) != 1 {
		t.Fatalf("%+v calls %d keys %v", tk, h.asg.callCount(), h.eng.keys())
	}
}

func TestUnknownRunStatusIsNotTreatedAsFailure(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Status("from_the_future")})
	h.settle()
	if h.get("t1").State != task.Blocked || len(h.eng.keys()) != 1 {
		t.Fatalf("%+v", h.get("t1"))
	}
}

func TestCancelledRunCancelsTask(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Cancelled})
	h.settle()
	if h.get("t1").State != task.Cancelled {
		t.Fatalf("%+v", h.get("t1"))
	}
}

func TestPendingRunStatesWait(t *testing.T) {
	for _, st := range []control.Status{control.Queued, control.AwaitingApproval, control.Running, control.Verifying, control.DeliveryPending, control.Cancelling} {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.eng.set("task.t1.1.worker", result{status: st})
		if rep := h.reconcile(); rep.Moved != 0 || h.get("t1").State != task.Running {
			t.Fatalf("%s moved the task to %s", st, h.get("t1").State)
		}
	}
}

func TestNoReviewerCompletesDirectly(t *testing.T) {
	h := newHarness(t, "alpha")
	h.roster.reviewer = nil
	h.submit("t1", "x")
	h.deliver("t1", 1)
	h.settle()
	wantStates(t, h.states("t1"), task.Recorded, task.Routed, task.Running, task.NeedsReview, task.InReview, task.Done)
	if !strings.Contains(h.lastReason("t1"), "未配置审查") || len(h.eng.keys()) != 1 {
		t.Fatalf("reason %q keys %v", h.lastReason("t1"), h.eng.keys())
	}
}

func TestReviewChangesCarryFeedbackIntoNextWorkerRun(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "build it")
	h.deliver("t1", 1)
	long := strings.Repeat("é", 249) // 498 bytes, under the per-finding limit
	var findings []string
	for i := 0; i < 10; i++ {
		findings = append(findings, `{"summary":"`+long+`"}`)
	}
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: `{"decision":"request_changes","findings":[` + strings.Join(findings, ",") + `]}`})
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Running || tk.Attempt != 2 || tk.ReviewCycles != 1 || tk.Failures != 0 {
		t.Fatalf("after change request: %+v", tk)
	}
	obj := h.eng.objective("task.t1.2.worker")
	if !strings.Contains(obj, "build it") || !strings.Contains(obj, "1. "+long) {
		t.Fatalf("feedback missing from %q", obj)
	}
	if fb := obj[strings.Index(obj, "Address every point"):]; len(fb) > taskflow.MaxFeedbackBytes+100 || !strings.HasSuffix(obj, "[truncated]") {
		t.Fatalf("feedback not truncated: %d bytes", len(fb))
	}
	links, _ := h.store.Links(context.Background(), h.p.Scope, "t1")
	var stored int
	for _, l := range links {
		if l.Kind == taskflow.KindReview && l.Attempt == 1 {
			stored = len(l.Findings)
		}
	}
	if stored != 10 {
		t.Fatalf("stored findings: %d", stored)
	}
	// A failed second attempt keeps the findings for the third.
	h.eng.set("task.t1.2.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile()
	if !strings.Contains(h.eng.objective("task.t1.3.worker"), "1. "+long) || h.get("t1").Assignee != "beta" {
		t.Fatalf("findings lost after a failure: %+v", h.get("t1"))
	}
	h.deliver("t1", 3)
	h.approve("t1", 3)
	h.settle()
	if h.get("t1").State != task.Done {
		t.Fatalf("%+v", h.get("t1"))
	}
}

func TestChangeRequestsAreBounded(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	changes := result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"fix it"}]}`}
	for a := 1; a <= 4; a++ {
		h.deliver("t1", a)
		h.eng.set(fmt.Sprintf("task.t1.%d.review", a), changes)
	}
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Blocked || tk.ReviewCycles != task.MaxReviewCycles || tk.Attempt != task.MaxReviewCycles+1 {
		t.Fatalf("%+v", tk)
	}
}

// A verdict that cannot be used is asked for again; once the retries of the
// attempt are spent the task blocks.
func TestInvalidVerdictBlocks(t *testing.T) {
	for name, text := range map[string]string{
		"prose":       "Looks good to me!",
		"fenced":      "```json\n" + approveJSON + "\n```",
		"unknown":     `{"decision":"maybe"}`,
		"extra field": `{"decision":"approve","score":9}`,
		"trailing":    approveJSON + approveJSON,
		"empty ask":   `{"decision":"request_changes","findings":[]}`,
		"too many":    `{"decision":"request_changes","findings":[` + strings.Repeat(`{"summary":"a"},`, 10) + `{"summary":"a"}]}`,
		"too long":    `{"decision":"request_changes","findings":[{"summary":"` + strings.Repeat("a", 501) + `"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "alpha")
			h.submit("t1", "x")
			h.deliver("t1", 1)
			h.scriptReview("t1", 1, result{status: control.Delivered, text: text})
			h.drain()
			if tk := h.get("t1"); tk.State != task.Blocked || !strings.Contains(h.lastReason("t1"), taskflow.RetriesExhaustedReason+" (review_verdict_invalid)") {
				t.Fatalf("%+v %q", tk, h.lastReason("t1"))
			}
		})
	}
}

func TestReviewRunTrouble(t *testing.T) {
	for name, tc := range map[string]struct {
		res  result
		want task.State
	}{
		"failed":          {result{status: control.Failed}, task.Blocked},
		"needs attention": {result{status: control.NeedsAttention}, task.Blocked},
		"cancelled":       {result{status: control.Cancelled}, task.Cancelled},
		"still running":   {result{status: control.Running}, task.InReview},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "alpha", "beta")
			h.submit("t1", "x")
			h.deliver("t1", 1)
			h.eng.set("task.t1.1.review", tc.res)
			h.settle()
			if h.get("t1").State != tc.want || len(h.eng.keys()) != 2 {
				t.Fatalf("%+v keys %v", h.get("t1"), h.eng.keys())
			}
		})
	}
}

func TestAssigneeMissingFromRosterBlocks(t *testing.T) {
	h := newHarness(t, "alpha")
	delete(h.roster.profiles, "alpha")
	res := h.submit("t1", "x")
	if res.Task.State != task.Blocked || len(h.eng.keys()) != 0 {
		t.Fatalf("%+v", res.Task)
	}
}

func TestRefusedGrantOrRunBlocks(t *testing.T) {
	h := newHarness(t, "alpha")
	s, _ := taskflow.New(taskflow.Config{
		Tasks: h.tasks, Engine: h.eng, Assigner: h.asg, Roster: h.roster, Store: h.store,
		Grants: func(context.Context, control.Principal, string) (control.Grant, error) {
			return control.Grant{}, control.ErrDenied
		},
	})
	res, err := s.Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x"})
	if err != nil || res.Task.State != task.Blocked {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestTransientErrorsLeaveTaskForNextScan(t *testing.T) {
	h := newHarness(t, "alpha")
	flaky := errors.New("backend down")
	s, _ := taskflow.New(taskflow.Config{
		Tasks: h.tasks, Engine: h.eng, Assigner: h.asg, Roster: h.roster, Store: h.store,
		Grants: func(context.Context, control.Principal, string) (control.Grant, error) { return control.Grant{}, flaky },
	})
	res, err := s.Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x"})
	if !errors.Is(err, flaky) || res.Task.State != task.Routed {
		t.Fatalf("%+v %v", res, err)
	}
	h.settle()
	if h.get("t1").State != task.Running || len(h.eng.keys()) != 1 {
		t.Fatalf("did not recover: %+v", h.get("t1"))
	}
}

func TestSubmitIsIdempotent(t *testing.T) {
	h := newHarness(t, "alpha")
	first := h.submit("t1", "same request")
	second := h.submit("t1", "same request")
	if second.Task.ID != first.Task.ID || second.Task.State != task.Running || second.Task.Attempt != 1 || len(h.eng.keys()) != 1 || h.eng.startCalls != 1 {
		t.Fatalf("%+v %+v keys %v starts %d", first.Task, second.Task, h.eng.keys(), h.eng.startCalls)
	}
	if len(h.assignments("t1")) != 1 || !reflect.DeepEqual(h.states("t1"), []task.State{task.Recorded, task.Routed, task.Running}) {
		t.Fatalf("history %v", h.states("t1"))
	}
	h.deliver("t1", 1)
	h.approve("t1", 1)
	h.settle()
	third := h.submit("t1", "same request")
	if third.Task.State != task.Done {
		t.Fatalf("%+v", third.Task)
	}
	if _, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "a different request"}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("changed input accepted: %v", err)
	}
	other := control.Principal{Scope: h.p.Scope, Owner: "bob"}
	if _, err := h.service().Submit(context.Background(), other, taskflow.SubmitInput{ID: "t1", Text: "same request"}); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("another owner could resume the task: %v", err)
	}
}

func TestSubmitRejectsBadInput(t *testing.T) {
	h := newHarness(t, "alpha")
	for name, in := range map[string]taskflow.SubmitInput{
		"empty text":   {ID: "t1", Text: "  \n "},
		"huge text":    {ID: "t1", Text: strings.Repeat("a", taskflow.MaxTextBytes+1)},
		"bad id":       {ID: "has space", Text: "x"},
		"long id":      {ID: strings.Repeat("a", taskflow.MaxIDBytes+1), Text: "x"},
		"bad handle":   {ID: "t1", Text: "x", Handle: "no good"},
		"invalid utf8": {ID: "t1", Text: "\xff\xfe"},
		"nul":          {ID: "t1", Text: "a\x00b"},
	} {
		if _, err := h.service().Submit(context.Background(), h.p, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(h.eng.keys()) != 0 {
		t.Fatal("a run started for invalid input")
	}
}

func TestReconcileIgnoresClosedTasks(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("done", "x")
	h.deliver("done", 1)
	h.approve("done", 1)
	h.settle()
	h.submit("blocked", "y")
	h.eng.set("task.blocked.1.worker", result{status: control.NeedsAttention})
	h.settle()
	calls, keys := h.asg.callCount(), len(h.eng.keys())
	if rep := h.reconcile(); rep.Examined != 0 || h.asg.callCount() != calls || len(h.eng.keys()) != keys {
		t.Fatalf("%+v", rep)
	}
}

func TestScopesAndOwnersStayApart(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	other := control.Principal{Scope: "elsewhere", Owner: "alice"}
	rep, err := h.service().Reconcile(context.Background(), other)
	if err != nil || rep.Examined != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
}

func TestNewRequiresEveryDependency(t *testing.T) {
	if _, err := taskflow.New(taskflow.Config{}); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("%v", err)
	}
}

// refusingTasks refuses every Start the way a stale clock or a broken guard would.
type refusingTasks struct{ taskflow.Tasks }

func (refusingTasks) Start(context.Context, control.Principal, string, uint64, string) (task.Task, error) {
	return task.Task{}, control.ErrConflict
}

func TestRefusedTransitionIsReportedNotSwallowed(t *testing.T) {
	h := newHarness(t, "alpha")
	s, _ := taskflow.New(taskflow.Config{
		Tasks: refusingTasks{h.tasks}, Engine: h.eng, Assigner: h.asg, Roster: h.roster, Store: h.store,
		Grants: func(context.Context, control.Principal, string) (control.Grant, error) { return control.Grant{}, nil },
	})
	if _, err := s.Submit(context.Background(), h.p, taskflow.SubmitInput{ID: "t1", Text: "x"}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("a refused write vanished: %v", err)
	}
	// One bad task does not stop the scan of the others.
	h.submit("t2", "y")
	rep, err := s.Reconcile(context.Background(), h.p)
	if !errors.Is(err, control.ErrConflict) || rep.Examined != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
}

func TestFailureNotAttributableToTheBotBlocksWithoutRedispatch(t *testing.T) {
	for _, code := range []string{control.SafeInterrupted, "lease_lost", string(execution.CodeUnknown), string(execution.CodeBodyRead), "", "something_new"} {
		h := newHarness(t, "alpha", "beta")
		h.submit("t1", "x")
		calls := h.asg.callCount()
		h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: code})
		h.settle()
		tk := h.get("t1")
		if tk.State != task.Blocked || tk.Failures != 0 || h.asg.callCount() != calls || len(h.eng.keys()) != 1 {
			t.Fatalf("%q: %+v calls %d keys %v", code, tk, h.asg.callCount(), h.eng.keys())
		}
		if r := h.lastReason("t1"); !strings.Contains(r, "执行被中断，需人工确认") {
			t.Fatalf("%q: reason %q", code, r)
		}
		// The bot is not held against: a person can send the task straight back to it.
		as := h.assignments("t1")
		if len(as) != 1 || len(as[0].Excluded) != 0 {
			t.Fatalf("%q: assignments %+v", code, as)
		}
	}
}

func TestBotFailuresAfterAnInterruptionStillExcludeOnlyThoseBots(t *testing.T) {
	h := newHarness(t, "alpha", "beta", "gamma")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: workerFault})
	h.reconcile() // alpha failed on its own: beta takes over
	h.eng.set("task.t1.2.worker", result{status: control.Failed, safe: control.SafeInterrupted})
	h.settle()
	tk := h.get("t1")
	if tk.State != task.Blocked || tk.Failures != 1 {
		t.Fatalf("%+v", tk)
	}
	tk, _ = h.tasks.Get(context.Background(), h.p, "t1")
	if _, err := h.tasks.Unblock(context.Background(), h.p, "t1", tk.Version, "operator", task.Assignment{Assignee: "beta", Candidates: []string{"beta"}, Excluded: []string{"alpha"}, Basis: task.BasisExplicit}); err != nil {
		t.Fatal(err)
	}
	h.eng.set("task.t1.3.worker", result{status: control.Failed, safe: workerFault})
	h.settle()
	if got := h.asg.last().excluded; !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Fatalf("excluded %v: the interrupted run must not have excluded anyone extra", got)
	}
}

func (h *harness) cancelExternally(id string) {
	h.t.Helper()
	tk := h.get(id)
	if _, err := h.tasks.Cancel(context.Background(), h.p, id, tk.Version, "operator cancelled"); err != nil {
		h.t.Fatal(err)
	}
}

func TestExternalCancelStopsTheLiveRunAndIsReentrant(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.cancelExternally("t1")
	rep := h.reconcile()
	if rep.Stopped != 1 || !reflect.DeepEqual(h.eng.cancels, []string{"run-1"}) {
		t.Fatalf("%+v cancels %v", rep, h.eng.cancels)
	}
	// The Run is stopped now; further scans do nothing.
	for i := 0; i < 3; i++ {
		if rep = h.reconcile(); rep.Stopped != 0 || len(h.eng.cancels) != 1 {
			t.Fatalf("scan %d: %+v cancels %v", i, rep, h.eng.cancels)
		}
	}
	if h.get("t1").State != task.Cancelled {
		t.Fatal("task left cancelled")
	}
}

func TestExternalCancelRetriesAfterAVersionConflict(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.cancelExternally("t1")
	h.eng.cancelErrs = []error{control.ErrConflict}
	if rep := h.reconcile(); rep.Stopped != 0 || len(h.eng.cancels) != 0 {
		t.Fatalf("conflict counted: %+v", rep)
	}
	if rep := h.reconcile(); rep.Stopped != 1 || len(h.eng.cancels) != 1 {
		t.Fatalf("not retried: %+v", rep)
	}
	// A Run whose version moved between Get and Cancel is the same case.
	h2 := newHarness(t, "alpha")
	h2.submit("t1", "x")
	h2.cancelExternally("t1")
	h2.eng.versions["task.t1.1.worker"] = 7
	if rep := h2.reconcile(); rep.Stopped != 1 {
		t.Fatalf("fresh version not used: %+v", rep)
	}
}

func TestExternalCancelOfAnotherFailureIsReported(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.cancelExternally("t1")
	h.eng.cancelErrs = []error{errors.New("engine down")}
	if _, err := h.service().Reconcile(context.Background(), h.p); err == nil {
		t.Fatal("engine failure hidden")
	}
	if rep := h.reconcile(); rep.Stopped != 1 {
		t.Fatalf("not retried: %+v", rep)
	}
}

func TestExternalCancelTargetsTheNewestRunOnly(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.deliver("t1", 1)
	h.eng.set("task.t1.1.review", result{status: control.Running})
	h.reconcile() // in review, worker run delivered, review run live
	h.cancelExternally("t1")
	rep := h.reconcile()
	if rep.Stopped != 1 || !reflect.DeepEqual(h.eng.cancels, []string{"run-2"}) {
		t.Fatalf("%+v cancels %v", rep, h.eng.cancels)
	}
}

func TestExternalCancelLeavesFinishedRunsAndOldTasksAlone(t *testing.T) {
	for name, st := range map[string]control.Status{"delivered": control.Delivered, "failed": control.Failed, "cancelled": control.Cancelled, "attention": control.NeedsAttention, "stopping": control.Cancelling} {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.cancelExternally("t1")
		h.eng.set("task.t1.1.worker", result{status: st})
		if rep := h.reconcile(); rep.Stopped != 0 || len(h.eng.cancels) != 0 {
			t.Fatalf("%s: %+v", name, rep)
		}
	}
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.cancelExternally("t1")
	h.now = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC) // two days later
	if rep := h.reconcile(); rep.Stopped != 0 || len(h.eng.cancels) != 0 {
		t.Fatalf("cancelled long ago: %+v", rep)
	}
	// A task cancelled before any Run existed has nothing to stop.
	h3 := newHarness(t, "alpha")
	h3.asg.clarify = true
	h3.submit("t2", "y")
	h3.cancelExternally("t2")
	if rep := h3.reconcile(); rep.Stopped != 0 {
		t.Fatalf("%+v", rep)
	}
	// Another scope's tasks are not this principal's business.
	h4 := newHarness(t, "alpha")
	h4.submit("t1", "x")
	h4.cancelExternally("t1")
	rep, err := h4.service().Reconcile(context.Background(), control.Principal{Scope: "elsewhere", Owner: "alice"})
	if err != nil || rep.Stopped != 0 || len(h4.eng.cancels) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
}
