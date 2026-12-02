package taskflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// maxSteps bounds how far one task is driven in a single call.
const maxSteps = 16

// failedPrefix starts the reason of every Fail this package records. Events
// carry no assignee, so the prefix is how a failure that ended in Blocked
// (budget spent) is told apart from a Block caused by an unknown outcome.
const failedPrefix = "run failed"

// RetriesExhaustedReason starts the block reason of a task whose attempt used
// up its recoverable retries; the last safe code follows in parentheses.
const RetriesExhaustedReason = "可恢复错误重试已用尽"

// Config wires a Service. Every field except Artifacts, Logger and Now is
// required. Without Artifacts a delivered worker Run goes to review without
// its files being registered.
type Config struct {
	Tasks    Tasks
	Engine   Engine
	Assigner Assigner
	Roster   Roster
	Grants   GrantResolver
	Store    Store
	// Artifacts, when set, registers every file a delivered worker Run wrote.
	Artifacts Artifacts
	// Refs resolves the artifact references a task was submitted with. A task
	// carrying references while Refs is nil is blocked.
	Refs RefResolver
	// Memory, when set, adds reviewed memories to every worker objective.
	Memory Memory
	Logger *slog.Logger
	Now    func() time.Time
}

// Service is the task flow.
type Service struct {
	Config
	// locks serializes the drivers of one task inside this process.
	locks keyedLocks
}

// New checks the wiring and returns a Service.
func New(c Config) (*Service, error) {
	if c.Tasks == nil || c.Engine == nil || c.Assigner == nil || c.Roster == nil || c.Grants == nil || c.Store == nil {
		return nil, control.ErrUnavailable
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Service{Config: c}, nil
}

// SubmitInput describes a new task. Handle optionally names the worker, Origin
// the chat and person it came from, and Refs the artifact references
// (id@version) the worker may read.
type SubmitInput struct {
	ID     string
	Text   string
	Handle string
	Origin Origin
	Refs   []string
}

// SubmitResult is the task after Submit has driven it as far as it can go.
// Clarify is true when no worker could be chosen and the task waits in
// Recorded for the requester to submit the same ID again with more input.
type SubmitResult struct {
	Task    task.Task
	Clarify bool
}

// Submit records a task and takes it as far as it can go: assign a worker,
// route, start the worker Run. Submitting an existing ID with the same input
// is a no-op that resumes the task; a task waiting for clarification accepts
// new input under the same ID.
func (s *Service) Submit(ctx context.Context, p control.Principal, in SubmitInput) (SubmitResult, error) {
	if !control.ValidID(p.Scope) || !control.ValidID(p.Owner) || !control.ValidID(in.ID) || len(in.ID) > MaxIDBytes {
		return SubmitResult{}, control.ErrInvalid
	}
	input := Input{TaskID: in.ID, Text: in.Text, Handle: in.Handle, Origin: in.Origin, Refs: slices.Clone(in.Refs)}
	title := titleOf(in.Text)
	if input.Validate() != nil || title == "" {
		return SubmitResult{}, control.ErrInvalid
	}
	// One driver per task at a time: without it a Reconcile pass could pick the
	// new task up between Create and the end of this call and ask the Assigner
	// (a model call, maybe) a second time.
	unlock, err := s.locks.lock(ctx, taskKey(p.Scope, in.ID))
	if err != nil {
		return SubmitResult{}, err
	}
	defer unlock()
	if err := s.recordInput(ctx, p, input); err != nil {
		return SubmitResult{}, err
	}
	t, err := s.Tasks.Create(ctx, p, task.CreateInput{ID: in.ID, Title: title})
	if errors.Is(err, control.ErrConflict) {
		t, err = s.Tasks.Get(ctx, p, in.ID)
	}
	if err != nil {
		return SubmitResult{}, err
	}
	t, _, err = s.drive(ctx, p, t, true)
	res := SubmitResult{Task: t}
	if err != nil {
		return res, err
	}
	if t.State == task.Recorded {
		if stored, gerr := s.Store.GetInput(ctx, p.Scope, t.ID); gerr == nil {
			res.Clarify = stored.Clarify
		}
	}
	return res, nil
}

// recordInput stores the input before the task exists, so a crash never leaves
// a task whose request is lost. A different input for an ID that already has
// one is accepted only while that task waits for clarification (or does not
// exist yet).
func (s *Service) recordInput(ctx context.Context, p control.Principal, in Input) error {
	stored, err := s.Store.InsertInput(ctx, p.Scope, in)
	if err != nil {
		return err
	}
	if stored.sameRequest(in) {
		return nil
	}
	t, err := s.Tasks.Get(ctx, p, in.TaskID)
	switch {
	case errors.Is(err, control.ErrNotFound):
	case err != nil:
		return err
	case t.State != task.Recorded || !stored.Clarify:
		return control.ErrConflict
	}
	return s.Store.UpdateInput(ctx, p.Scope, in)
}

// Report summarizes one Reconcile scan.
type Report struct {
	Examined int // open tasks looked at
	Moved    int // task state transitions made
	Stopped  int // Runs of cancelled tasks that were asked to stop
}

// Reconcile makes one pass over the principal's open tasks: it finishes steps
// a crash interrupted and moves each task along by the state of its Run. The
// caller runs it periodically. A task that cannot move this pass (a Run still
// working, a transient error) is left for the next one; per-task errors are
// joined and do not stop the scan.
func (s *Service) Reconcile(ctx context.Context, p control.Principal) (Report, error) {
	open, err := s.Tasks.ListByState(ctx, p, MaxReconcileTasks, task.Recorded, task.Routed, task.Running, task.NeedsReview, task.InReview)
	if err != nil {
		return Report{}, err
	}
	var rep Report
	var errs []error
	for _, t := range open {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		rep.Examined++
		moved, err := s.reconcileTask(ctx, p, t)
		rep.Moved += moved
		if err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", t.ID, err))
		}
	}
	stopped, err := s.stopCancelled(ctx, p)
	rep.Stopped = stopped
	if err != nil {
		errs = append(errs, err)
	}
	return rep, errors.Join(errs...)
}

// reconcileTask drives one listed task unless another driver (a Submit, or
// the previous pass still running) holds it; such a task is left for the next
// pass instead of making this one wait behind a slow step. The task is read
// again once the lock is held, because the listing may be stale: the driver
// that held the lock has usually moved it already.
func (s *Service) reconcileTask(ctx context.Context, p control.Principal, listed task.Task) (int, error) {
	unlock, ok := s.locks.tryLock(taskKey(p.Scope, listed.ID))
	if !ok {
		return 0, nil
	}
	defer unlock()
	t, err := s.Tasks.Get(ctx, p, listed.ID)
	if err != nil {
		return 0, err
	}
	_, moved, err := s.drive(ctx, p, t, false)
	return moved, err
}

// stopCancelled stops the unfinished Run of every task that was cancelled from
// outside (by a person or another component) within CancelWindow. Cancelling a
// task through this package's own steps never leaves a live Run, so only the
// external case needs this. A version conflict means the Run moved on; it is
// looked at again on the next scan.
func (s *Service) stopCancelled(ctx context.Context, p control.Principal) (int, error) {
	since := s.Now().Add(-CancelWindow)
	gone, err := s.Tasks.ListUpdatedSince(ctx, p, since, MaxReconcileTasks, task.Cancelled)
	if err != nil {
		return 0, err
	}
	stopped := 0
	var errs []error
	for _, t := range gone {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		ok, err := s.stopRun(ctx, p, t)
		if ok {
			stopped++
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", t.ID, err))
		}
	}
	return stopped, errors.Join(errs...)
}

// stopRun asks the engine to cancel the newest Run linked to the task if it is
// still live. It reports whether a Cancel was accepted.
func (s *Service) stopRun(ctx context.Context, p control.Principal, t task.Task) (bool, error) {
	links, err := s.Store.Links(ctx, p.Scope, t.ID)
	if err != nil || len(links) == 0 {
		return false, err
	}
	r, err := s.Engine.Get(ctx, p, links[len(links)-1].RunID)
	if errors.Is(err, control.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if control.IsTerminal(r.Status) || r.Status == control.Cancelling {
		return false, nil
	}
	_, err = s.Engine.Cancel(ctx, p, r.ID, r.Version)
	if errors.Is(err, control.ErrConflict) {
		return false, nil
	}
	return err == nil, err
}

// drive applies steps until the task is waiting on something outside this
// package. force makes a task waiting for clarification try to assign again.
func (s *Service) drive(ctx context.Context, p control.Principal, t task.Task, force bool) (task.Task, int, error) {
	moved := 0
	for i := 0; i < maxSteps; i++ {
		next, changed, err := s.step(ctx, p, t, force)
		t = next
		if err != nil {
			return t, moved, err
		}
		if !changed {
			return t, moved, nil
		}
		moved++
	}
	return t, moved, nil
}

func (s *Service) step(ctx context.Context, p control.Principal, t task.Task, force bool) (task.Task, bool, error) {
	switch t.State {
	case task.Recorded:
		return s.stepRecorded(ctx, p, t, force)
	case task.Routed:
		return s.stepRouted(ctx, p, t)
	case task.Running:
		return s.stepRunning(ctx, p, t)
	case task.NeedsReview:
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.BeginReview(ctx, p, t.ID, t.Version, "review started")
		})
	case task.InReview:
		return s.stepInReview(ctx, p, t)
	}
	return t, false, nil
}

// apply runs one task transition. A conflict because another driver already
// moved the task is not an error: the fresh copy is returned and the next step
// works from it. A conflict with the task unchanged is a refused write and is
// reported.
func (s *Service) apply(ctx context.Context, p control.Principal, t task.Task, f func() (task.Task, error)) (task.Task, bool, error) {
	next, err := f()
	if errors.Is(err, control.ErrConflict) {
		cur, gerr := s.Tasks.Get(ctx, p, t.ID)
		if gerr != nil {
			return t, false, gerr
		}
		if cur.Version == t.Version {
			// Nobody else moved the task: the write was refused, not raced.
			return t, false, err
		}
		s.Logger.DebugContext(ctx, "Super task step lost a race", "task", t.ID, "state", cur.State)
		return cur, false, nil
	}
	if err != nil {
		return t, false, err
	}
	return next, true, nil
}

func (s *Service) block(ctx context.Context, p control.Principal, t task.Task, reason string) (task.Task, bool, error) {
	s.Logger.InfoContext(ctx, "Super task blocked", "task", t.ID, "attempt", t.Attempt, "reason", reason)
	return s.apply(ctx, p, t, func() (task.Task, error) { return s.Tasks.Block(ctx, p, t.ID, t.Version, reason) })
}

func isNoAssignee(err error) bool {
	return errors.Is(err, ErrNeedsClarification) || errors.Is(err, ErrNoWorker)
}

// permanent reports errors that retrying the same step cannot fix.
func permanent(err error) bool {
	return errors.Is(err, control.ErrInvalid) || errors.Is(err, control.ErrDenied) || errors.Is(err, control.ErrConflict) || errors.Is(err, control.ErrNotFound)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// assign asks the Assigner for a worker other than the excluded ones. An
// explicit handle that has itself been excluded is dropped, so a worker the
// requester named and that failed does not stall the task.
func (s *Service) assign(ctx context.Context, p control.Principal, in Input, excluded []string) (task.Assignment, error) {
	if len(excluded) > task.MaxHandles {
		return task.Assignment{}, ErrNoWorker
	}
	handle := in.Handle
	if contains(excluded, handle) {
		handle = ""
	}
	a, err := s.Assigner.Assign(ctx, p, in.Text, handle, append([]string{}, excluded...))
	if err != nil {
		return task.Assignment{}, err
	}
	if contains(excluded, a.Assignee) {
		return task.Assignment{}, ErrNoWorker
	}
	a.Excluded = append([]string{}, excluded...)
	return a, nil
}

// failedAssignees lists every assignee whose attempt ended in a definite
// failure, in order of failure.
func (s *Service) failedAssignees(ctx context.Context, p control.Principal, t task.Task) ([]string, error) {
	events, err := s.Tasks.Events(ctx, p, t.ID)
	if err != nil {
		return nil, err
	}
	assignments, err := s.Tasks.Assignments(ctx, p, t.ID)
	if err != nil {
		return nil, err
	}
	byAttempt := map[int]string{}
	for _, a := range assignments {
		byAttempt[a.Attempt] = a.Assignee
	}
	out := []string{}
	add := func(attempt int) {
		if who := byAttempt[attempt]; who != "" && !contains(out, who) {
			out = append(out, who)
		}
	}
	for _, e := range events {
		switch {
		case e.From == task.Running && e.To == task.Routed:
			// Entering Routed numbers the new attempt; the failed one is the previous.
			add(e.Attempt - 1)
		case e.From == task.Running && e.To == task.Blocked && strings.HasPrefix(e.Reason, failedPrefix):
			add(e.Attempt)
		}
	}
	return out, nil
}

func (s *Service) stepRecorded(ctx context.Context, p control.Principal, t task.Task, force bool) (task.Task, bool, error) {
	in, err := s.Store.GetInput(ctx, p.Scope, t.ID)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "task input missing")
	}
	if err != nil {
		return t, false, err
	}
	if in.Clarify && !force {
		if s.Now().Sub(t.UpdatedAt) > ClarifyTimeout {
			return s.expireClarify(ctx, p, t)
		}
		return t, false, nil
	}
	a, err := s.assign(ctx, p, in, nil)
	if isNoAssignee(err) {
		if !in.Clarify {
			in.Clarify = true
			if uerr := s.Store.UpdateInput(ctx, p.Scope, in); uerr != nil {
				return t, false, uerr
			}
		}
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	return s.apply(ctx, p, t, func() (task.Task, error) { return s.Tasks.Route(ctx, p, t.ID, t.Version, a) })
}

// expireClarify cancels a task that has waited too long for its requester. The
// event reason says why.
func (s *Service) expireClarify(ctx context.Context, p control.Principal, t task.Task) (task.Task, bool, error) {
	s.Logger.InfoContext(ctx, "Super task clarification expired", "task", t.ID)
	return s.apply(ctx, p, t, func() (task.Task, error) {
		return s.Tasks.Cancel(ctx, p, t.ID, t.Version, ClarifyExpiredReason)
	})
}

func (s *Service) stepRouted(ctx context.Context, p control.Principal, t task.Task) (task.Task, bool, error) {
	l, err := s.Store.GetLink(ctx, p.Scope, t.ID, t.Attempt, KindWorker)
	if errors.Is(err, control.ErrNotFound) {
		var blocked string
		l, blocked, err = s.startWorker(ctx, p, t, 0)
		if blocked != "" {
			return s.block(ctx, p, t, blocked)
		}
	}
	if err != nil {
		return t, false, err
	}
	return s.apply(ctx, p, t, func() (task.Task, error) {
		return s.Tasks.Start(ctx, p, t.ID, t.Version, "worker run "+l.RunID+" started")
	})
}

// startWorker starts the worker Run of the current attempt and links it. A
// non-zero retry starts retry number retry of the attempt instead: the same
// work under its own request key. A non-empty blocked is the reason the task
// cannot be started at all.
func (s *Service) startWorker(ctx context.Context, p control.Principal, t task.Task, retry int) (Link, string, error) {
	in, err := s.Store.GetInput(ctx, p.Scope, t.ID)
	if errors.Is(err, control.ErrNotFound) {
		return Link{}, "task input missing", nil
	}
	if err != nil {
		return Link{}, "", err
	}
	links, err := s.Store.Links(ctx, p.Scope, t.ID)
	if err != nil {
		return Link{}, "", err
	}
	profile, err := s.Roster.Profile(ctx, p, t.Assignee)
	if errors.Is(err, ErrUnknownBot) {
		return Link{}, "assignee is no longer on the roster", nil
	}
	if err != nil {
		return Link{}, "", err
	}
	review := latestReview(links, t.Attempt)
	var findings []Finding
	var previous refSet
	if review != nil {
		findings = review.Findings
		// A reworked attempt gets the files of the result the review judged.
		if previous, err = s.attemptRefs(ctx, p, t.ID, review.Attempt); err != nil {
			return Link{}, "", err
		}
	}
	given, blocked, err := s.givenRefs(ctx, p, in)
	if blocked != "" || err != nil {
		return Link{}, blocked, err
	}
	memory, err := s.recall(ctx, p, t, in)
	if err != nil {
		return Link{}, "", err
	}
	refs := mergeRefs(given, previous)
	return s.startRun(ctx, p, t, KindWorker, retry, profile, workerObjective(in.Text, findings, refs, memory), refs.Grants)
}

// givenRefs resolves the references the task was submitted with. A non-empty
// blocked is the reason the task cannot be started at all.
func (s *Service) givenRefs(ctx context.Context, p control.Principal, in Input) (refSet, string, error) {
	if len(in.Refs) == 0 {
		return refSet{}, "", nil
	}
	if s.Refs == nil {
		return refSet{}, "task files are unavailable", nil
	}
	grants, err := s.Refs(ctx, p, in.Refs)
	if permanent(err) {
		return refSet{}, "task files not found", nil
	}
	if err != nil {
		return refSet{}, "", err
	}
	if len(grants) != len(in.Refs) || execution.ValidateArtifactGrants(grants) != nil {
		return refSet{}, "task files not found", nil
	}
	for i, g := range grants {
		if g.Ref != in.Refs[i] {
			return refSet{}, "task files not found", nil
		}
	}
	return refSet{Grants: grants, Handed: true}, "", nil
}

// recall is the reviewed-memory text of the current attempt, empty when no
// Memory is configured or it has nothing for this task.
func (s *Service) recall(ctx context.Context, p control.Principal, t task.Task, in Input) (string, error) {
	if s.Memory == nil {
		return "", nil
	}
	text, err := s.Memory.Recall(ctx, p, t.ID, t.Attempt, t.Assignee, in.Origin)
	if permanent(err) {
		s.Logger.WarnContext(ctx, "Super memory recall skipped", "task", t.ID, "attempt", t.Attempt)
		return "", nil
	}
	return clean(text), err
}

// latestReview is the newest change request of a reviewer made before the
// given attempt; it stays in force until a later review replaces it.
func latestReview(links []Link, before int) *Link {
	var best *Link
	for i := range links {
		l := &links[i]
		if l.Kind == KindReview && l.Attempt < before && len(l.Findings) > 0 && (best == nil || l.Attempt > best.Attempt) {
			best = l
		}
	}
	return best
}

// startRun starts (or finds, by request key) the Run of one attempt and kind
// and records the link. It is the only place Runs are created. A non-zero
// retry is the number of a scheduled retry: its key ends in ".r<retry>" and the
// link of the attempt is moved to the new Run together with the retry record.
func (s *Service) startRun(ctx context.Context, p control.Principal, t task.Task, kind Kind, retry int, profile, objective string, artifacts []execution.ArtifactGrant) (Link, string, error) {
	g, err := s.Grants(ctx, p, profile)
	if permanent(err) {
		return Link{}, "grant refused for the profile", nil
	}
	if err != nil {
		return Link{}, "", err
	}
	key := "task." + t.ID + "." + strconv.Itoa(t.Attempt) + "." + string(kind)
	if retry > 0 {
		key += ".r" + strconv.Itoa(retry)
	}
	run, _, err := s.Engine.StartWith(ctx, p, control.StartInput{Key: key, Objective: objective, Grant: g, Ingress: ingress(p.Scope, key, objective), Artifacts: artifacts})
	if permanent(err) {
		return Link{}, "run refused to start", nil
	}
	if err != nil {
		return Link{}, "", err
	}
	var l Link
	if retry > 0 {
		l, err = s.Store.StartRetry(ctx, p.Scope, t.ID, t.Attempt, retry, run.ID)
	} else {
		l, err = s.Store.InsertLink(ctx, p.Scope, Link{TaskID: t.ID, Attempt: t.Attempt, Kind: kind, RunID: run.ID, CreatedAt: s.Now().UTC().Truncate(time.Millisecond)})
	}
	if errors.Is(err, control.ErrConflict) {
		return Link{}, "run already linked elsewhere", nil
	}
	if err != nil {
		return Link{}, "", err
	}
	return l, "", nil
}

// ingress identifies a task-driven Run in the engine's replay table. The scope
// is hashed in because that table is shared by every scope.
func ingress(scope, key, objective string) *control.Ingress {
	id := sha256.Sum256([]byte(scope + "\x00" + key))
	content := sha256.Sum256([]byte(key + "\x00" + objective))
	name := hex.EncodeToString(id[:])
	return &control.Ingress{Account: IngressAccount, EventID: name, MessageID: name, ContentHash: hex.EncodeToString(content[:])}
}

type outcome int

const (
	pending   outcome = iota // the Run is still working or waiting
	succeeded                // delivered: the one definite success
	failed                   // failed: the one definite failure
	cancelled                // stopped on request
	unknown                  // needs_attention or anything else: outcome not known
)

// classify maps a Run status to what the task flow may conclude from it.
// Only Delivered proves success and only Failed proves failure; a Run that
// needs attention may or may not have done its work and is never retried
// automatically.
func classify(st control.Status) outcome {
	switch st {
	case control.Delivered:
		return succeeded
	case control.Failed:
		return failed
	case control.Cancelled:
		return cancelled
	case control.NeedsAttention:
		return unknown
	case control.AwaitingApproval, control.Queued, control.Running, control.Verifying, control.DeliveryPending, control.Cancelling:
		return pending
	}
	return unknown
}

// run fetches the Run a link points to. A Run that cannot be found is not
// recoverable here; the caller blocks the task.
func (s *Service) run(ctx context.Context, p control.Principal, l Link) (control.Run, error) {
	return s.Engine.Get(ctx, p, l.RunID)
}

func (s *Service) stepRunning(ctx context.Context, p control.Principal, t task.Task) (task.Task, bool, error) {
	l, err := s.Store.GetLink(ctx, p.Scope, t.ID, t.Attempt, KindWorker)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "worker run link missing")
	}
	if err != nil {
		return t, false, err
	}
	rs, err := s.attemptRetries(ctx, p, t)
	if err != nil {
		return t, false, err
	}
	if pending := pendingRetry(rs); pending != nil && pending.Kind == KindWorker {
		return s.resumeWorkerRetry(ctx, p, t, *pending)
	}
	r, err := s.run(ctx, p, l)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "worker run not found")
	}
	if err != nil {
		return t, false, err
	}
	switch classify(r.Status) {
	case succeeded:
		if blocked, err := s.registerArtifacts(ctx, p, t, r); blocked != "" {
			return s.block(ctx, p, t, blocked)
		} else if err != nil {
			return t, false, err
		}
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.SubmitForReview(ctx, p, t.ID, t.Version, "worker run "+r.ID+" delivered")
		})
	case failed:
		if recoverableRun(r, KindWorker) {
			return s.scheduleRetry(ctx, p, t, KindWorker, r.SafeCode, rs)
		}
		if !botFailed(r) {
			return s.block(ctx, p, t, interrupted(r))
		}
		return s.redispatch(ctx, p, t, r)
	case cancelled:
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.Cancel(ctx, p, t.ID, t.Version, "worker run "+r.ID+" cancelled")
		})
	case unknown:
		return s.block(ctx, p, t, "worker run "+r.ID+" needs attention: outcome unknown")
	}
	return t, false, nil
}

// interrupted is the block reason for a failure that is not the bot's.
func interrupted(r control.Run) string {
	reason := "worker run " + r.ID + " 执行被中断，需人工确认"
	if r.SafeCode != "" && control.ValidID(r.SafeCode) {
		reason += " (" + r.SafeCode + ")"
	}
	return reason
}

func (s *Service) reasonFor(r control.Run) string {
	reason := failedPrefix + ": " + r.ID
	if r.SafeCode != "" {
		reason += " (" + r.SafeCode + ")"
	}
	return reason
}

// redispatch records the definite failure of the running attempt and, while
// the failure budget lasts, assigns another worker. Every assignee that has
// failed this task is excluded.
func (s *Service) redispatch(ctx context.Context, p control.Principal, t task.Task, r control.Run) (task.Task, bool, error) {
	reason := s.reasonFor(r)
	if t.Failures+1 >= task.MaxAttempts {
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.Fail(ctx, p, t.ID, t.Version, reason, task.Assignment{})
		})
	}
	failedBefore, err := s.failedAssignees(ctx, p, t)
	if err != nil {
		return t, false, err
	}
	excluded := failedBefore
	if !contains(excluded, t.Assignee) {
		excluded = append(excluded, t.Assignee)
	}
	in, err := s.Store.GetInput(ctx, p.Scope, t.ID)
	if err != nil {
		return t, false, err
	}
	a, err := s.assign(ctx, p, in, excluded)
	if isNoAssignee(err) {
		return s.block(ctx, p, t, "worker run "+r.ID+" failed and no other worker is eligible")
	}
	if err != nil {
		return t, false, err
	}
	return s.apply(ctx, p, t, func() (task.Task, error) { return s.Tasks.Fail(ctx, p, t.ID, t.Version, reason, a) })
}

func (s *Service) stepInReview(ctx context.Context, p control.Principal, t task.Task) (task.Task, bool, error) {
	l, err := s.Store.GetLink(ctx, p.Scope, t.ID, t.Attempt, KindReview)
	if errors.Is(err, control.ErrNotFound) {
		return s.startReview(ctx, p, t, 0)
	}
	if err != nil {
		return t, false, err
	}
	rs, err := s.attemptRetries(ctx, p, t)
	if err != nil {
		return t, false, err
	}
	if pending := pendingRetry(rs); pending != nil && pending.Kind == KindReview {
		return s.resumeReviewRetry(ctx, p, t, *pending)
	}
	r, err := s.run(ctx, p, l)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "review run not found")
	}
	if err != nil {
		return t, false, err
	}
	switch classify(r.Status) {
	case succeeded:
		return s.settleReview(ctx, p, t, l, r, rs)
	case failed:
		if recoverableRun(r, KindReview) {
			return s.scheduleRetry(ctx, p, t, KindReview, r.SafeCode, rs)
		}
		return s.block(ctx, p, t, "review run "+r.ID+" failed")
	case cancelled:
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.Cancel(ctx, p, t.ID, t.Version, "review run "+r.ID+" cancelled")
		})
	case unknown:
		return s.block(ctx, p, t, "review run "+r.ID+" needs attention: outcome unknown")
	}
	return t, false, nil
}

// startReview starts the reviewer's Run, or completes the task when no
// reviewer is configured. A non-zero retry starts that retry of the attempt.
func (s *Service) startReview(ctx context.Context, p control.Principal, t task.Task, retry int) (task.Task, bool, error) {
	rv, err := s.Roster.Reviewer(ctx, p)
	if errors.Is(err, ErrNoReviewer) {
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.Complete(ctx, p, t.ID, t.Version, "未配置审查，直接完成")
		})
	}
	if err != nil {
		return t, false, err
	}
	wl, err := s.Store.GetLink(ctx, p.Scope, t.ID, t.Attempt, KindWorker)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "worker run link missing")
	}
	if err != nil {
		return t, false, err
	}
	wr, err := s.run(ctx, p, wl)
	if errors.Is(err, control.ErrNotFound) {
		return s.block(ctx, p, t, "worker run not found")
	}
	if err != nil {
		return t, false, err
	}
	in, err := s.Store.GetInput(ctx, p.Scope, t.ID)
	if err != nil {
		return t, false, err
	}
	refs, err := s.runRefs(ctx, p, t.ID, wr)
	if err != nil {
		return t, false, err
	}
	_, blocked, err := s.startRun(ctx, p, t, KindReview, retry, rv.ProfileID, reviewObjective(in.Text, workerResult(wr), refs), refs.Grants)
	if blocked != "" {
		return s.block(ctx, p, t, "review "+blocked)
	}
	// The review Run now exists; the next step follows it.
	return t, false, err
}

// settleReview turns a delivered review Run into a task transition.
// A delivered Run without a usable verdict (no text at all, or text that does
// not parse) is asked again, within the attempt's recoverable retries.
func (s *Service) settleReview(ctx context.Context, p control.Principal, t task.Task, l Link, r control.Run, rs []Retry) (task.Task, bool, error) {
	text, ok := verdictText(r)
	if !ok {
		return s.scheduleRetry(ctx, p, t, KindReview, codeVerdictInvalid, rs)
	}
	if strings.TrimSpace(text) == "" {
		return s.scheduleRetry(ctx, p, t, KindReview, codeVerdictEmpty, rs)
	}
	v, err := parseVerdict(text)
	if err != nil {
		return s.scheduleRetry(ctx, p, t, KindReview, codeVerdictInvalid, rs)
	}
	if v.Approve {
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.Complete(ctx, p, t.ID, t.Version, "review approved by run "+r.ID)
		})
	}
	if err = s.Store.SetFindings(ctx, p.Scope, t.ID, l.Attempt, KindReview, v.Findings); err != nil {
		return t, false, err
	}
	reason := fmt.Sprintf("review run %s requested changes (%d findings)", r.ID, len(v.Findings))
	if t.ReviewCycles >= task.MaxReviewCycles {
		return s.apply(ctx, p, t, func() (task.Task, error) {
			return s.Tasks.RequestChanges(ctx, p, t.ID, t.Version, reason, task.Assignment{})
		})
	}
	excluded, err := s.failedAssignees(ctx, p, t)
	if err != nil {
		return t, false, err
	}
	in, err := s.Store.GetInput(ctx, p.Scope, t.ID)
	if err != nil {
		return t, false, err
	}
	a, err := s.assign(ctx, p, in, excluded)
	if isNoAssignee(err) {
		return s.block(ctx, p, t, "changes requested and no worker is eligible")
	}
	if err != nil {
		return t, false, err
	}
	return s.apply(ctx, p, t, func() (task.Task, error) { return s.Tasks.RequestChanges(ctx, p, t.ID, t.Version, reason, a) })
}

// attemptRetries is the recoverable retries of the current attempt, in order.
func (s *Service) attemptRetries(ctx context.Context, p control.Principal, t task.Task) ([]Retry, error) {
	all, err := s.Store.Retries(ctx, p.Scope, t.ID)
	if err != nil {
		return nil, err
	}
	var out []Retry
	for _, r := range all {
		if r.Attempt == t.Attempt {
			out = append(out, r)
		}
	}
	return out, nil
}

// pendingRetry is the newest retry when its Run has not been started yet, else
// nil. Only the newest can be pending: the next retry is scheduled from the
// Run the previous one started.
func pendingRetry(rs []Retry) *Retry {
	if len(rs) == 0 || rs[len(rs)-1].RunID != "" {
		return nil
	}
	return &rs[len(rs)-1]
}

// scheduleRetry records that the Run of the given kind failed for a reason
// worth another try and when the new Run may start; the task stays where it is
// and a later step starts the Run. The recoverable retries of an attempt are
// capped; past the cap the task is blocked. Recording the same retry twice is
// harmless, so a crash right after it only repeats this step.
func (s *Service) scheduleRetry(ctx context.Context, p control.Principal, t task.Task, kind Kind, code string, rs []Retry) (task.Task, bool, error) {
	n := len(rs) + 1
	if n > MaxRecoverableRetries {
		reason := RetriesExhaustedReason
		if control.ValidID(code) {
			reason += " (" + code + ")"
		}
		return s.block(ctx, p, t, reason)
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	due := now.Add(retryDelay(n))
	if _, err := s.Store.InsertRetry(ctx, p.Scope, Retry{TaskID: t.ID, Attempt: t.Attempt, N: n, Kind: kind, SafeCode: code, DueAt: due, CreatedAt: now}); err != nil {
		return t, false, err
	}
	s.Logger.InfoContext(ctx, "Super task retry scheduled", "task", t.ID, "attempt", t.Attempt, "kind", string(kind), "retry", n, "code", code, "due", due)
	return t, false, nil
}

// resumeWorkerRetry starts the worker Run of a scheduled retry once it is due.
func (s *Service) resumeWorkerRetry(ctx context.Context, p control.Principal, t task.Task, r Retry) (task.Task, bool, error) {
	if s.Now().Before(r.DueAt) {
		return t, false, nil
	}
	_, blocked, err := s.startWorker(ctx, p, t, r.N)
	if blocked != "" {
		return s.block(ctx, p, t, blocked)
	}
	return t, false, err
}

// resumeReviewRetry starts the review Run of a scheduled retry once it is due.
func (s *Service) resumeReviewRetry(ctx context.Context, p control.Principal, t task.Task, r Retry) (task.Task, bool, error) {
	if s.Now().Before(r.DueAt) {
		return t, false, nil
	}
	return s.startReview(ctx, p, t, r.N)
}
