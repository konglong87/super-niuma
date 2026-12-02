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

const (
	rateLimited = string(execution.CodeHTTPRateLimited)
	start       = "2026-12-01T09:00:00Z" // the harness clock until a test advances it
)

func limited() result { return result{status: control.Failed, safe: rateLimited} }

func (h *harness) retries(id string) []taskflow.Retry {
	h.t.Helper()
	rs, err := h.store.Retries(context.Background(), h.p.Scope, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return rs
}

func (h *harness) link(id string, attempt int, kind taskflow.Kind) taskflow.Link {
	h.t.Helper()
	l, err := h.store.GetLink(context.Background(), h.p.Scope, id, attempt, kind)
	if err != nil {
		h.t.Fatal(err)
	}
	return l
}

func (h *harness) runIDOf(key string) string {
	h.t.Helper()
	r, ok := h.eng.byKey[key]
	if !ok {
		h.t.Fatalf("no run for key %q (have %v)", key, h.eng.keys())
	}
	return r.ID
}

func TestWorkerRateLimitRetriesWithBackoffAndCompletes(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "ship it")
	t0, _ := time.Parse(time.RFC3339, start)
	h.eng.set("task.t1.1.worker", limited())
	h.eng.set("task.t1.1.worker.r1", limited())
	h.eng.set("task.t1.1.worker.r2", result{status: control.Delivered, text: "worker output"})
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: approveJSON})

	// The failure is recorded as a retry due in one minute; nothing else happens.
	h.settle()
	tk := h.get("t1")
	rs := h.retries("t1")
	if tk.State != task.Running || tk.Failures != 0 || tk.Attempt != 1 || len(rs) != 1 {
		t.Fatalf("%+v %+v", tk, rs)
	}
	if r := rs[0]; r.N != 1 || r.Attempt != 1 || r.Kind != taskflow.KindWorker || r.SafeCode != rateLimited || !r.DueAt.Equal(t0.Add(taskflow.RetryBackoff1)) || r.RunID != "" {
		t.Fatalf("%+v", r)
	}
	if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker"}) {
		t.Fatalf("a run started before the retry was due: %v", got)
	}

	// Just before the due time still nothing; at it the same attempt gets a new Run.
	h.advance(taskflow.RetryBackoff1 - time.Second)
	h.settle()
	if len(h.eng.keys()) != 1 {
		t.Fatalf("early start: %v", h.eng.keys())
	}
	h.advance(time.Second)
	h.settle()
	if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker", "task.t1.1.worker.r1"}) {
		t.Fatalf("keys %v", got)
	}
	if l := h.link("t1", 1, taskflow.KindWorker); l.RunID != h.runIDOf("task.t1.1.worker.r1") {
		t.Fatalf("link %+v", l)
	}
	if rs = h.retries("t1"); len(rs) != 2 || rs[0].RunID != h.runIDOf("task.t1.1.worker.r1") || rs[1].N != 2 || rs[1].RunID != "" {
		t.Fatalf("%+v", rs)
	}
	// The second retry waits five minutes from the moment it was scheduled.
	if want := t0.Add(taskflow.RetryBackoff1).Add(taskflow.RetryBackoff2); !rs[1].DueAt.Equal(want) {
		t.Fatalf("second retry due %v, want %v", rs[1].DueAt, want)
	}
	h.advance(taskflow.RetryBackoff2)
	h.settle()
	if got := h.get("t1"); got.State != task.Done {
		t.Fatalf("%+v keys %v", got, h.eng.keys())
	}
	if got := h.eng.keys(); len(got) != 4 || got[3] != "task.t1.1.worker.r2" && got[2] != "task.t1.1.worker.r2" {
		t.Fatalf("keys %v", got)
	}
	// No failure was recorded and the bot was never held against: one attempt,
	// one assignment, nobody excluded.
	tk = h.get("t1")
	as := h.assignments("t1")
	if tk.Failures != 0 || tk.Attempt != 1 || len(as) != 1 || len(as[0].Excluded) != 0 {
		t.Fatalf("%+v %+v", tk, as)
	}
	wantStates(t, h.states("t1"), task.Recorded, task.Routed, task.Running, task.NeedsReview, task.InReview, task.Done)
}

func TestReviewEmptyAnswerRerunsTheReview(t *testing.T) {
	for name, first := range map[string]result{
		"delivered empty":   {status: control.Delivered, text: ""},
		"blank":             {status: control.Delivered, text: " \n\t"},
		"unparseable":       {status: control.Delivered, text: "I think it is fine."},
		"output empty":      {status: control.Failed, safe: string(execution.CodeOutputEmpty)},
		"rate limited":      limited(),
		"line unavailable":  {status: control.Failed, safe: string(execution.CodeUnavailable)},
		"upstream failed":   {status: control.Failed, safe: string(execution.CodeHTTPFailure)},
		"network failed":    {status: control.Failed, safe: string(execution.CodeNetwork)},
		"unparseable json":  {status: control.Delivered, text: `{"decision":"maybe"}`},
		"delivered nothing": {status: control.Delivered},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "alpha")
			h.submit("t1", "x")
			h.deliver("t1", 1)
			h.eng.set("task.t1.1.review", first)
			h.eng.set("task.t1.1.review.r1", result{status: control.Delivered, text: approveJSON})
			h.settle()
			if tk := h.get("t1"); tk.State != task.InReview || len(h.retries("t1")) != 1 {
				t.Fatalf("%+v %+v", tk, h.retries("t1"))
			}
			if r := h.retries("t1")[0]; r.Kind != taskflow.KindReview || strings.Contains(r.SafeCode, " ") {
				t.Fatalf("%+v", r)
			}
			h.advance(taskflow.RetryBackoff1)
			h.settle()
			if tk := h.get("t1"); tk.State != task.Done {
				t.Fatalf("%+v keys %v", tk, h.eng.keys())
			}
			if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.review", "task.t1.1.review.r1", "task.t1.1.worker"}) {
				t.Fatalf("keys %v", got)
			}
			if l := h.link("t1", 1, taskflow.KindReview); l.RunID != h.runIDOf("task.t1.1.review.r1") {
				t.Fatalf("link %+v", l)
			}
		})
	}
}

func TestReviewRetryRecordsASafeCodeNotTheAnswer(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.deliver("t1", 1)
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: "SECRET-LOOKING answer"})
	h.settle()
	rs := h.retries("t1")
	if len(rs) != 1 || rs[0].SafeCode != "review_verdict_invalid" {
		t.Fatalf("%+v", rs)
	}
	empty := newHarness(t, "alpha")
	empty.submit("t1", "x")
	empty.deliver("t1", 1)
	empty.eng.set("task.t1.1.review", result{status: control.Delivered})
	empty.settle()
	if rs = empty.retries("t1"); len(rs) != 1 || rs[0].SafeCode != "review_verdict_empty" {
		t.Fatalf("%+v", rs)
	}
}

func TestRecoverableRetriesAreBoundedAndBlockWithTheLastCode(t *testing.T) {
	t.Run("worker", func(t *testing.T) {
		h := newHarness(t, "alpha", "beta")
		h.submit("t1", "x")
		for _, k := range []string{"", ".r1", ".r2", ".r3"} {
			h.eng.set("task.t1.1.worker"+k, limited())
		}
		h.eng.set("task.t1.1.worker.r3", result{status: control.Failed, safe: string(execution.CodeUnavailable)})
		h.drain()
		tk := h.get("t1")
		if tk.State != task.Blocked || tk.Failures != 0 || tk.Attempt != 1 {
			t.Fatalf("%+v", tk)
		}
		want := taskflow.RetriesExhaustedReason + " (execution_unavailable)"
		if got := h.lastReason("t1"); got != want {
			t.Fatalf("reason %q, want %q", got, want)
		}
		if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker", "task.t1.1.worker.r1", "task.t1.1.worker.r2", "task.t1.1.worker.r3"}) {
			t.Fatalf("keys %v", got)
		}
		if rs := h.retries("t1"); len(rs) != 3 {
			t.Fatalf("%+v", rs)
		}
		// Still not the bot's fault: a person can send it straight back to it.
		if as := h.assignments("t1"); len(as) != 1 || len(as[0].Excluded) != 0 {
			t.Fatalf("%+v", as)
		}
	})
	t.Run("review", func(t *testing.T) {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.deliver("t1", 1)
		h.scriptReview("t1", 1, result{status: control.Delivered})
		h.drain()
		if tk := h.get("t1"); tk.State != task.Blocked {
			t.Fatalf("%+v", tk)
		}
		if got := h.lastReason("t1"); got != taskflow.RetriesExhaustedReason+" (review_verdict_empty)" {
			t.Fatalf("reason %q", got)
		}
		if len(h.retries("t1")) != 3 {
			t.Fatalf("%+v", h.retries("t1"))
		}
	})
	t.Run("the cap is shared by worker and review", func(t *testing.T) {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.eng.set("task.t1.1.worker", limited())
		h.eng.set("task.t1.1.worker.r1", limited())
		h.eng.set("task.t1.1.worker.r2", result{status: control.Delivered, text: "ok"})
		h.scriptReview("t1", 1, limited())
		h.drain()
		if tk := h.get("t1"); tk.State != task.Blocked || len(h.retries("t1")) != 3 {
			t.Fatalf("%+v %+v", tk, h.retries("t1"))
		}
		if got := h.lastReason("t1"); got != taskflow.RetriesExhaustedReason+" ("+rateLimited+")" {
			t.Fatalf("reason %q", got)
		}
	})
}

func TestNewAttemptResetsTheRetryCount(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	changes := result{status: control.Delivered, text: `{"decision":"request_changes","findings":[{"summary":"add tests"}]}`}
	// Attempt 1: two retries, then delivered; the reviewer sends it back.
	h.eng.set("task.t1.1.worker", limited())
	h.eng.set("task.t1.1.worker.r1", limited())
	h.eng.set("task.t1.1.worker.r2", result{status: control.Delivered, text: "v1"})
	h.eng.set("task.t1.1.review", changes)
	// Attempt 2: three retries again - possible only because the count started over.
	for _, k := range []string{"", ".r1", ".r2"} {
		h.eng.set("task.t1.2.worker"+k, limited())
	}
	h.eng.set("task.t1.2.worker.r3", result{status: control.Delivered, text: "v2"})
	h.approve("t1", 2)
	h.drain()
	if tk := h.get("t1"); tk.State != task.Done || tk.Attempt != 2 || tk.Failures != 0 {
		t.Fatalf("%+v keys %v", tk, h.eng.keys())
	}
	var per [3]int
	for _, r := range h.retries("t1") {
		per[r.Attempt]++
	}
	if per[1] != 2 || per[2] != 3 {
		t.Fatalf("retries per attempt %v", per)
	}
	if got := h.eng.keys(); !contains(got, "task.t1.2.worker.r3") || !contains(got, "task.t1.2.review") {
		t.Fatalf("keys %v", got)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestRedispatchResetsTheRetryCountToo(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "x")
	// alpha is limited once, then fails for real; beta (attempt 2) is limited three times.
	h.eng.set("task.t1.1.worker", limited())
	h.eng.set("task.t1.1.worker.r1", result{status: control.Failed, safe: workerFault})
	for _, k := range []string{"", ".r1", ".r2"} {
		h.eng.set("task.t1.2.worker"+k, limited())
	}
	h.eng.set("task.t1.2.worker.r3", result{status: control.Delivered, text: "ok"})
	h.eng.set("task.t1.2.review", result{status: control.Delivered, text: approveJSON})
	h.drain()
	tk := h.get("t1")
	if tk.State != task.Done || tk.Attempt != 2 || tk.Failures != 1 {
		t.Fatalf("%+v keys %v", tk, h.eng.keys())
	}
	// Only the real failure excluded alpha.
	if as := h.assignments("t1"); len(as) != 2 || !reflect.DeepEqual(as[1].Excluded, []string{"alpha"}) || as[1].Assignee != "beta" {
		t.Fatalf("%+v", as)
	}
}

func TestUncertainCodesStillBlockWithoutRetry(t *testing.T) {
	for _, code := range []string{
		string(execution.CodeUnknown), string(execution.CodeBodyRead), string(execution.CodeHTTPUnauthorized), string(execution.CodeHTTPForbidden),
		string(execution.CodeAuthorityRevoked), "execution_failed", "something_new", "",
	} {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: code})
		h.drain()
		if tk := h.get("t1"); tk.State != task.Blocked || len(h.retries("t1")) != 0 || len(h.eng.keys()) != 1 {
			t.Fatalf("worker %q: %+v %+v keys %v", code, tk, h.retries("t1"), h.eng.keys())
		}
		h = newHarness(t, "alpha")
		h.submit("t1", "x")
		h.deliver("t1", 1)
		h.eng.set("task.t1.1.review", result{status: control.Failed, safe: code})
		h.drain()
		if tk := h.get("t1"); tk.State != task.Blocked || len(h.retries("t1")) != 0 || len(h.eng.keys()) != 2 {
			t.Fatalf("review %q: %+v %+v keys %v", code, tk, h.retries("t1"), h.eng.keys())
		}
	}
}

func TestInterruptionOfARecoverableRunStillBlocks(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: rateLimited, jobSafe: control.SafeInterrupted})
	h.drain()
	if tk := h.get("t1"); tk.State != task.Blocked || len(h.retries("t1")) != 0 {
		t.Fatalf("%+v", tk)
	}
}

func TestTurnLimitIsTheBotsFailure(t *testing.T) {
	h := newHarness(t, "alpha", "beta")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", result{status: control.Failed, safe: "execution_turn_limit"})
	h.settle()
	tk := h.get("t1")
	if tk.Failures != 1 || tk.Attempt != 2 || tk.Assignee != "beta" || len(h.retries("t1")) != 0 {
		t.Fatalf("%+v", tk)
	}
}

// ---- crash windows and restarts

// The retry is due and the engine has the new Run, but the link was never
// moved: the next pass finds the Run by its key and links it, and no second
// Run exists.
func TestCrashAfterTheRetryRunStartedButBeforeItWasLinked(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", limited())
	h.eng.set("task.t1.1.worker.r1", result{status: control.Delivered, text: "ok"})
	h.eng.set("task.t1.1.review", result{status: control.Delivered, text: approveJSON})
	h.settle()
	h.advance(taskflow.RetryBackoff1)

	h.crash.left = 1 // the engine's StartWith is the first mutation of the due step
	if _, err := h.service().Reconcile(context.Background(), h.p); !errors.Is(err, errCrash) {
		t.Fatalf("no crash: %v", err)
	}
	if rs := h.retries("t1"); len(rs) != 1 || rs[0].RunID != "" {
		t.Fatalf("%+v", rs)
	}
	failedRun := h.runIDOf("task.t1.1.worker")
	if l := h.link("t1", 1, taskflow.KindWorker); l.RunID != failedRun {
		t.Fatalf("link already moved: %+v", l)
	}
	if got := h.eng.keys(); len(got) != 2 {
		t.Fatalf("keys %v", got)
	}

	h.settle()
	if l := h.link("t1", 1, taskflow.KindWorker); l.RunID != h.runIDOf("task.t1.1.worker.r1") {
		t.Fatalf("not linked: %+v", l)
	}
	if rs := h.retries("t1"); len(rs) != 1 || rs[0].RunID != h.runIDOf("task.t1.1.worker.r1") {
		t.Fatalf("%+v", rs)
	}
	if tk := h.get("t1"); tk.State != task.Done {
		t.Fatalf("%+v", tk)
	}
	if got := h.eng.keys(); len(got) != 3 {
		t.Fatalf("duplicate runs: %v", got)
	}
}

// The failure was seen but the process died before the retry was recorded, and
// again right after it was recorded but before its time: nothing is lost and
// nothing starts early.
func TestCrashAroundRecordingTheRetry(t *testing.T) {
	for left := 1; left <= 2; left++ {
		h := newHarness(t, "alpha")
		h.submit("t1", "x")
		h.eng.set("task.t1.1.worker", limited())
		h.eng.set("task.t1.1.worker.r1", result{status: control.Delivered, text: "ok"})
		h.eng.set("task.t1.1.review", result{status: control.Delivered, text: approveJSON})
		h.crash.left = left
		_, _ = h.service().Reconcile(context.Background(), h.p)
		h.crash.left = 0
		h.settle()
		if len(h.eng.keys()) != 1 || len(h.retries("t1")) != 1 {
			t.Fatalf("left=%d: keys %v retries %+v", left, h.eng.keys(), h.retries("t1"))
		}
		h.advance(taskflow.RetryBackoff1)
		h.settle()
		if tk := h.get("t1"); tk.State != task.Done || len(h.eng.keys()) != 3 {
			t.Fatalf("left=%d: %+v keys %v", left, tk, h.eng.keys())
		}
	}
}

// A restarted process (a fresh Service over the same durable state) neither
// starts a retry early, nor starts it twice, nor forgets it.
func TestRestartDoesNotRepeatOrLoseARetry(t *testing.T) {
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	h.eng.set("task.t1.1.worker", limited())
	h.settle()
	for i := 0; i < 5; i++ { // five restarts while the retry waits
		h.reconcile()
	}
	if len(h.eng.keys()) != 1 || len(h.retries("t1")) != 1 {
		t.Fatalf("keys %v retries %+v", h.eng.keys(), h.retries("t1"))
	}
	h.advance(taskflow.RetryBackoff1)
	calls := 0
	for i := 0; i < 5; i++ { // the first restart after the due time starts the Run, the rest find it
		h.reconcile()
		if i == 0 {
			calls = h.eng.startCalls
		}
	}
	if got := h.eng.keys(); !reflect.DeepEqual(got, []string{"task.t1.1.worker", "task.t1.1.worker.r1"}) {
		t.Fatalf("keys %v", got)
	}
	if h.eng.startCalls != calls {
		t.Fatalf("Runs were started again after the retry started: %d then %d", calls, h.eng.startCalls)
	}
	if rs := h.retries("t1"); len(rs) != 1 || rs[0].RunID == "" {
		t.Fatalf("%+v", rs)
	}
}

// Kill the process after every mutation of a task that needs a worker retry and
// a review retry (the retries of an attempt are numbered across both kinds, so
// the review one is r2): a fresh Service always finishes it with one Run per key.
func TestCrashAfterAnyStepOfARetryingTask(t *testing.T) {
	want := []string{"task.t1.1.review", "task.t1.1.review.r2", "task.t1.1.worker", "task.t1.1.worker.r1"}
	crashes := 0
	for n := 1; n < 200; n++ {
		h := newHarness(t, "alpha")
		h.eng.set("task.t1.1.worker", limited())
		h.eng.set("task.t1.1.worker.r1", result{status: control.Delivered, text: "ok"})
		h.eng.set("task.t1.1.review", result{status: control.Delivered})
		h.eng.set("task.t1.1.review.r2", result{status: control.Delivered, text: approveJSON})
		h.crash.left = n
		ctx := context.Background()
		_, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "ship it"})
		if err != nil && !errors.Is(err, errCrash) {
			t.Fatalf("n=%d: submit: %v", n, err)
		}
		for i := 0; i < 60 && h.get2("t1").State != task.Done; i++ {
			if _, err := h.service().Reconcile(ctx, h.p); err != nil && !errors.Is(err, errCrash) {
				t.Fatalf("n=%d: reconcile: %v", n, err)
			}
			if h.get2("t1").ID == "" {
				if _, err := h.service().Submit(ctx, h.p, taskflow.SubmitInput{ID: "t1", Text: "ship it"}); err != nil && !errors.Is(err, errCrash) {
					t.Fatalf("n=%d: resubmit: %v", n, err)
				}
			}
			h.advance(taskflow.RetryBackoff1)
		}
		if !h.crash.fired() {
			if n == 1 {
				t.Fatal("no mutation counted")
			}
			break
		}
		crashes++
		tk := h.get2("t1")
		if tk.State != task.Done || tk.Attempt != 1 || tk.Failures != 0 {
			t.Fatalf("n=%d: final task %+v keys %v retries %+v now %v", n, tk, h.eng.keys(), h.retries("t1"), h.now)
		}
		if got := h.eng.keys(); !reflect.DeepEqual(got, want) {
			t.Fatalf("n=%d: run keys %v", n, got)
		}
		rs := h.retries("t1")
		if len(rs) != 2 || rs[0].RunID != h.runIDOf("task.t1.1.worker.r1") || rs[1].RunID != h.runIDOf("task.t1.1.review.r2") {
			t.Fatalf("n=%d: retries %+v", n, rs)
		}
		if l := h.link("t1", 1, taskflow.KindReview); l.RunID != rs[1].RunID {
			t.Fatalf("n=%d: review link %+v", n, l)
		}
	}
	t.Logf("%d crash points exercised", crashes)
	if crashes < 15 {
		t.Fatalf("only %d crash points exercised", crashes)
	}
}

func TestBackoffIsOneFiveFifteenMinutes(t *testing.T) {
	if taskflow.RetryBackoff1 != time.Minute || taskflow.RetryBackoff2 != 5*time.Minute || taskflow.RetryBackoff3 != 15*time.Minute || taskflow.MaxRecoverableRetries != 3 {
		t.Fatal("backoff constants changed")
	}
	h := newHarness(t, "alpha")
	h.submit("t1", "x")
	t0, _ := time.Parse(time.RFC3339, start)
	for _, k := range []string{"", ".r1", ".r2"} {
		h.eng.set("task.t1.1.worker"+k, limited())
	}
	for i, d := range []time.Duration{taskflow.RetryBackoff1, taskflow.RetryBackoff2, taskflow.RetryBackoff3} {
		h.settle()
		rs := h.retries("t1")
		if len(rs) != i+1 {
			t.Fatalf("step %d: %+v", i, rs)
		}
		if got := rs[i].DueAt.Sub(rs[i].CreatedAt); got != d {
			t.Fatalf("retry %d waits %v, want %v", i+1, got, d)
		}
		if i == 0 && !rs[0].CreatedAt.Equal(t0) {
			t.Fatalf("created %v", rs[0].CreatedAt)
		}
		h.advance(d)
	}
	_ = fmt.Sprint
}
