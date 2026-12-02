package taskflow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

var errCrash = errors.New("simulated crash")

// ---- in-memory task repository (same CAS and scoping rules as the durable one)

type memRepo struct {
	mu          sync.Mutex
	tasks       map[string]task.Task
	events      map[string][]task.Event
	assignments map[string][]task.Assignment
}

func newMemRepo() *memRepo {
	return &memRepo{tasks: map[string]task.Task{}, events: map[string][]task.Event{}, assignments: map[string][]task.Assignment{}}
}

func key(scope, id string) string { return scope + "/" + id }

func (m *memRepo) InsertTask(_ context.Context, t task.Task, e task.Event) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(t.Scope, t.ID)
	if _, ok := m.tasks[k]; ok {
		return task.Task{}, control.ErrConflict
	}
	m.tasks[k], m.events[k] = t, []task.Event{e}
	return t, nil
}

func (m *memRepo) GetTask(_ context.Context, scope, id string) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[key(scope, id)]
	if !ok {
		return task.Task{}, control.ErrNotFound
	}
	return t, nil
}

func (m *memRepo) SaveTask(_ context.Context, expected uint64, next task.Task, e task.Event, a *task.Assignment) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(next.Scope, next.ID)
	old, ok := m.tasks[k]
	if !ok {
		return task.Task{}, control.ErrNotFound
	}
	if old.Version != expected {
		return task.Task{}, control.ErrConflict
	}
	if old.Owner != next.Owner {
		return task.Task{}, control.ErrDenied
	}
	m.tasks[k] = next
	m.events[k] = append(m.events[k], e)
	if a != nil {
		m.assignments[k] = append(m.assignments[k], *a)
	}
	return next, nil
}

func (m *memRepo) TaskEvents(_ context.Context, scope, id string) ([]task.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]task.Event{}, m.events[key(scope, id)]...), nil
}

func (m *memRepo) TaskAssignments(_ context.Context, scope, id string) ([]task.Assignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]task.Assignment{}, m.assignments[key(scope, id)]...), nil
}

func (m *memRepo) ListTasksByState(_ context.Context, scope, owner string, states []task.State, since time.Time, limit int) ([]task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []task.Task
	for _, t := range m.tasks {
		if t.Scope != scope || t.Owner != owner || t.UpdatedAt.Before(since) {
			continue
		}
		for _, s := range states {
			if t.State == s {
				out = append(out, t)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---- in-memory flow store

type memStore struct {
	mu      sync.Mutex
	inputs  map[string]taskflow.Input
	links   map[string]taskflow.Link  // scope/task/attempt/kind
	runs    map[string]string         // scope/run -> link key
	retries map[string]taskflow.Retry // scope/task/attempt/n
}

func newMemStore() *memStore {
	return &memStore{inputs: map[string]taskflow.Input{}, links: map[string]taskflow.Link{}, runs: map[string]string{}, retries: map[string]taskflow.Retry{}}
}

func retryKey(scope, task string, attempt, n int) string {
	return fmt.Sprintf("%s/%s/%d/%d", scope, task, attempt, n)
}

func (s *memStore) InsertRetry(_ context.Context, scope string, r taskflow.Retry) (taskflow.Retry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := retryKey(scope, r.TaskID, r.Attempt, r.N)
	if old, ok := s.retries[k]; ok {
		return old, nil
	}
	s.retries[k] = r
	return r, nil
}

func (s *memStore) Retries(_ context.Context, scope, id string) ([]taskflow.Retry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []taskflow.Retry
	for k, r := range s.retries {
		if strings.HasPrefix(k, scope+"/"+id+"/") {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Attempt != out[j].Attempt {
			return out[i].Attempt < out[j].Attempt
		}
		return out[i].N < out[j].N
	})
	return out, nil
}

func (s *memStore) StartRetry(_ context.Context, scope, id string, attempt, n int, runID string) (taskflow.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rk := retryKey(scope, id, attempt, n)
	r, ok := s.retries[rk]
	if !ok {
		return taskflow.Link{}, control.ErrNotFound
	}
	lk := linkKey(scope, id, attempt, r.Kind)
	l, ok := s.links[lk]
	if !ok {
		return taskflow.Link{}, control.ErrNotFound
	}
	if r.RunID == runID {
		return l, nil
	}
	if r.RunID != "" {
		return taskflow.Link{}, control.ErrConflict
	}
	if _, used := s.runs[key(scope, runID)]; used {
		return taskflow.Link{}, control.ErrConflict
	}
	delete(s.runs, key(scope, l.RunID))
	l.RunID = runID
	s.links[lk] = l
	s.runs[key(scope, runID)] = lk
	r.RunID = runID
	s.retries[rk] = r
	return l, nil
}

func linkKey(scope, task string, attempt int, kind taskflow.Kind) string {
	return fmt.Sprintf("%s/%s/%d/%s", scope, task, attempt, kind)
}

func (s *memStore) InsertInput(_ context.Context, scope string, in taskflow.Input) (taskflow.Input, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(scope, in.TaskID)
	if old, ok := s.inputs[k]; ok {
		return old, nil
	}
	s.inputs[k] = in
	return in, nil
}

func (s *memStore) UpdateInput(_ context.Context, scope string, in taskflow.Input) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(scope, in.TaskID)
	if _, ok := s.inputs[k]; !ok {
		return control.ErrNotFound
	}
	s.inputs[k] = in
	return nil
}

func (s *memStore) GetInput(_ context.Context, scope, id string) (taskflow.Input, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.inputs[key(scope, id)]
	if !ok {
		return taskflow.Input{}, control.ErrNotFound
	}
	return in, nil
}

func (s *memStore) InsertLink(_ context.Context, scope string, l taskflow.Link) (taskflow.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := linkKey(scope, l.TaskID, l.Attempt, l.Kind)
	if old, ok := s.links[k]; ok {
		return old, nil
	}
	if _, used := s.runs[key(scope, l.RunID)]; used {
		return taskflow.Link{}, control.ErrConflict
	}
	s.links[k] = l
	s.runs[key(scope, l.RunID)] = k
	return l, nil
}

func (s *memStore) GetLink(_ context.Context, scope, id string, attempt int, kind taskflow.Kind) (taskflow.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[linkKey(scope, id, attempt, kind)]
	if !ok {
		return taskflow.Link{}, control.ErrNotFound
	}
	return l, nil
}

func (s *memStore) Links(_ context.Context, scope, id string) ([]taskflow.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []taskflow.Link
	for k, l := range s.links {
		if strings.HasPrefix(k, scope+"/"+id+"/") {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Attempt != out[j].Attempt {
			return out[i].Attempt < out[j].Attempt
		}
		return out[i].Kind == taskflow.KindWorker && out[j].Kind == taskflow.KindReview
	})
	return out, nil
}

func (s *memStore) SetFindings(_ context.Context, scope, id string, attempt int, kind taskflow.Kind, f []taskflow.Finding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := linkKey(scope, id, attempt, kind)
	l, ok := s.links[k]
	if !ok {
		return control.ErrNotFound
	}
	l.Findings = append([]taskflow.Finding{}, f...)
	s.links[k] = l
	return nil
}

// ---- fake Run engine

// result scripts what a Run looks like. A Run nobody scripted stays Running.
type result struct {
	status control.Status
	text   string
	safe   string
	// jobSafe is the safe code of the Run's one job, when it differs from the Run's.
	jobSafe string
	writes  []execution.WriteReceipt
}

type fakeEngine struct {
	mu         sync.Mutex
	n          int
	byKey      map[string]control.Run
	plan       map[string]result // by request key; missing = default
	objectives map[string]string // by request key
	profiles   map[string]string // by request key: the grant's profile
	startCalls int
	versions   map[string]uint64 // by request key; default 1
	cancelErrs []error           // consumed by Cancel, one per call
	cancels    []string          // run ids a Cancel was accepted for
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{byKey: map[string]control.Run{}, plan: map[string]result{}, objectives: map[string]string{}, profiles: map[string]string{}, versions: map[string]uint64{}}
}

// fakeWorkspace is the workspace every fake Run reports in its grant.
const fakeWorkspace = "/work/space"

// workerFault is the safe code of a Failed Run that is the worker's own fault.
const workerFault = string(execution.CodeTimeout)

const approveJSON = `{"decision":"approve","findings":[]}`

func (e *fakeEngine) outcome(key string) result {
	if r, ok := e.plan[key]; ok {
		return r
	}
	return result{status: control.Running}
}

func (e *fakeEngine) StartWith(_ context.Context, p control.Principal, si control.StartInput) (control.Run, bool, error) {
	key, objective, g, in := si.Key, si.Objective, si.Grant, si.Ingress
	arts := slices.SortedFunc(slices.Values(si.Artifacts), func(a, b execution.ArtifactGrant) int { return strings.Compare(a.Ref, b.Ref) })
	e.mu.Lock()
	defer e.mu.Unlock()
	e.startCalls++
	if execution.ValidateArtifactGrants(arts) != nil {
		return control.Run{}, false, control.ErrInvalid
	}
	if in == nil || in.Account != taskflow.IngressAccount || len(in.ContentHash) != 64 {
		return control.Run{}, false, control.ErrInvalid
	}
	if old, ok := e.byKey[key]; ok {
		if old.Objective != objective || !slices.Equal(old.Artifacts, arts) {
			return control.Run{}, false, control.ErrConflict
		}
		return old, false, nil
	}
	e.n++
	r := control.Run{ID: fmt.Sprintf("run-%d", e.n), Scope: p.Scope, Owner: p.Owner, RequestKey: key, Objective: objective, Artifacts: arts, Status: control.Queued}
	e.byKey[key] = r
	e.objectives[key] = objective
	e.profiles[key] = g.ProfileID
	return r, true, nil
}

func (e *fakeEngine) Get(_ context.Context, p control.Principal, id string) (control.Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.byKey {
		if r.ID != id {
			continue
		}
		if r.Scope != p.Scope || r.Owner != p.Owner {
			return control.Run{}, control.ErrDenied
		}
		o := e.outcome(r.RequestKey)
		r.Status, r.SafeCode = o.status, o.safe
		r.Version = e.versions[r.RequestKey] + 1
		r.Grant.Workspace = fakeWorkspace
		r.Jobs = []control.Job{{Spec: control.Node{ID: "n1"}, Status: control.JobSucceeded, SafeCode: o.jobSafe, Result: execution.Result{Text: o.text, Writes: o.writes}}}
		return r, nil
	}
	return control.Run{}, control.ErrNotFound
}

func (e *fakeEngine) Cancel(_ context.Context, _ control.Principal, id string, version uint64) (control.Run, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.cancelErrs) > 0 {
		err := e.cancelErrs[0]
		e.cancelErrs = e.cancelErrs[1:]
		return control.Run{}, err
	}
	for _, r := range e.byKey {
		if r.ID != id {
			continue
		}
		if o := e.outcome(r.RequestKey); control.IsTerminal(o.status) {
			return control.Run{}, control.ErrConflict
		}
		if version != e.versions[r.RequestKey]+1 {
			return control.Run{}, control.ErrConflict
		}
		e.plan[r.RequestKey] = result{status: control.Cancelled, safe: "cancel_requested"}
		e.cancels = append(e.cancels, id)
		return r, nil
	}
	return control.Run{}, control.ErrNotFound
}

func (e *fakeEngine) keys() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.byKey))
	for k := range e.byKey {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (e *fakeEngine) objective(key string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.objectives[key]
}

// artifacts returns the references a Run was started with, in the engine's order.
func (e *fakeEngine) artifacts(key string) []execution.ArtifactGrant {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.byKey[key].Artifacts
}

func (e *fakeEngine) set(key string, r result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.plan[key] = r
}

// ---- fake assigner and roster

type assignCall struct {
	text, handle string
	excluded     []string
}

type fakeAssigner struct {
	mu       sync.Mutex
	workers  []string
	clarify  bool
	calls    []assignCall
	failWith error
	// hook, when set, runs at the start of every Assign, outside the lock.
	hook func()
}

func (a *fakeAssigner) Assign(_ context.Context, _ control.Principal, text, handle string, excluded []string) (task.Assignment, error) {
	if a.hook != nil {
		a.hook()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, assignCall{text, handle, append([]string{}, excluded...)})
	if a.failWith != nil {
		return task.Assignment{}, a.failWith
	}
	if a.clarify {
		return task.Assignment{}, taskflow.ErrNeedsClarification
	}
	var eligible []string
	for _, w := range a.workers {
		skip := false
		for _, x := range excluded {
			skip = skip || x == w
		}
		if !skip {
			eligible = append(eligible, w)
		}
	}
	if len(eligible) == 0 {
		return task.Assignment{}, taskflow.ErrNoWorker
	}
	basis, who, reason := task.BasisRule, eligible[0], "first eligible"
	if handle != "" {
		found := false
		for _, w := range eligible {
			found = found || w == handle
		}
		if !found {
			return task.Assignment{}, fmt.Errorf("bad handle: %w", taskflow.ErrNeedsClarification)
		}
		basis, who, reason = task.BasisExplicit, handle, "named by requester"
	}
	return task.Assignment{Assignee: who, Candidates: eligible, Excluded: excluded, Basis: basis, Reason: reason}, nil
}

func (a *fakeAssigner) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

func (a *fakeAssigner) last() assignCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[len(a.calls)-1]
}

type fakeRoster struct {
	mu       sync.Mutex
	profiles map[string]string
	reviewer *taskflow.Reviewer
}

func (r *fakeRoster) Profile(_ context.Context, _ control.Principal, handle string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.profiles[handle]; ok {
		return p, nil
	}
	return "", taskflow.ErrUnknownBot
}

func (r *fakeRoster) Reviewer(context.Context, control.Principal) (taskflow.Reviewer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reviewer == nil {
		return taskflow.Reviewer{}, taskflow.ErrNoReviewer
	}
	return *r.reviewer, nil
}

// ---- crash injection: the Nth mutation takes effect and then "the process dies"

type crasher struct {
	mu   sync.Mutex
	left int
}

func (c *crasher) hit() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.left == 0 {
		return nil
	}
	c.left--
	if c.left == 0 {
		return errCrash
	}
	return nil
}

func (c *crasher) fired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.left == 0
}

type crashTasks struct {
	taskflow.Tasks
	c *crasher
}

func (t crashTasks) after(v task.Task, err error) (task.Task, error) {
	if err != nil {
		return v, err
	}
	if cerr := t.c.hit(); cerr != nil {
		return task.Task{}, cerr
	}
	return v, nil
}

func (t crashTasks) Create(ctx context.Context, p control.Principal, in task.CreateInput) (task.Task, error) {
	return t.after(t.Tasks.Create(ctx, p, in))
}
func (t crashTasks) Route(ctx context.Context, p control.Principal, id string, v uint64, a task.Assignment) (task.Task, error) {
	return t.after(t.Tasks.Route(ctx, p, id, v, a))
}
func (t crashTasks) Start(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.Start(ctx, p, id, v, r))
}
func (t crashTasks) SubmitForReview(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.SubmitForReview(ctx, p, id, v, r))
}
func (t crashTasks) BeginReview(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.BeginReview(ctx, p, id, v, r))
}
func (t crashTasks) Complete(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.Complete(ctx, p, id, v, r))
}
func (t crashTasks) RequestChanges(ctx context.Context, p control.Principal, id string, v uint64, r string, a task.Assignment) (task.Task, error) {
	return t.after(t.Tasks.RequestChanges(ctx, p, id, v, r, a))
}
func (t crashTasks) Fail(ctx context.Context, p control.Principal, id string, v uint64, r string, a task.Assignment) (task.Task, error) {
	return t.after(t.Tasks.Fail(ctx, p, id, v, r, a))
}
func (t crashTasks) Block(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.Block(ctx, p, id, v, r))
}
func (t crashTasks) Cancel(ctx context.Context, p control.Principal, id string, v uint64, r string) (task.Task, error) {
	return t.after(t.Tasks.Cancel(ctx, p, id, v, r))
}

type crashStore struct {
	taskflow.Store
	c *crasher
}

func (s crashStore) InsertInput(ctx context.Context, scope string, in taskflow.Input) (taskflow.Input, error) {
	out, err := s.Store.InsertInput(ctx, scope, in)
	if err == nil {
		err = s.c.hit()
	}
	return out, err
}
func (s crashStore) UpdateInput(ctx context.Context, scope string, in taskflow.Input) error {
	if err := s.Store.UpdateInput(ctx, scope, in); err != nil {
		return err
	}
	return s.c.hit()
}
func (s crashStore) InsertLink(ctx context.Context, scope string, l taskflow.Link) (taskflow.Link, error) {
	out, err := s.Store.InsertLink(ctx, scope, l)
	if err == nil {
		err = s.c.hit()
	}
	return out, err
}
func (s crashStore) InsertRetry(ctx context.Context, scope string, r taskflow.Retry) (taskflow.Retry, error) {
	out, err := s.Store.InsertRetry(ctx, scope, r)
	if err == nil {
		err = s.c.hit()
	}
	return out, err
}
func (s crashStore) StartRetry(ctx context.Context, scope, id string, attempt, n int, runID string) (taskflow.Link, error) {
	out, err := s.Store.StartRetry(ctx, scope, id, attempt, n, runID)
	if err == nil {
		err = s.c.hit()
	}
	return out, err
}
func (s crashStore) SetFindings(ctx context.Context, scope, id string, attempt int, kind taskflow.Kind, f []taskflow.Finding) error {
	if err := s.Store.SetFindings(ctx, scope, id, attempt, kind, f); err != nil {
		return err
	}
	return s.c.hit()
}

type crashEngine struct {
	taskflow.Engine
	c *crasher
}

func (e crashEngine) StartWith(ctx context.Context, p control.Principal, in control.StartInput) (control.Run, bool, error) {
	r, created, err := e.Engine.StartWith(ctx, p, in)
	if err == nil {
		err = e.c.hit()
	}
	return r, created, err
}

// ---- harness

var alice = control.Principal{Scope: "team", Owner: "alice"}

type harness struct {
	t      *testing.T
	p      control.Principal
	tasks  *task.Service
	store  *memStore
	eng    *fakeEngine
	asg    *fakeAssigner
	roster *fakeRoster
	crash  *crasher
	arts   *fakeArtifacts // nil unless a test wants artifact registration
	now    time.Time      // the flow's clock; zero means 09:00 on the day of the tasks
	refs   taskflow.RefResolver
	memory taskflow.Memory
}

// newHarness builds a flow with the given worker handles, a reviewer bot, and
// a crasher that is off until armed.
func newHarness(t *testing.T, workers ...string) *harness {
	t.Helper()
	clock := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	h := &harness{
		t: t, p: alice,
		tasks: task.NewService(newMemRepo(), func() time.Time { return clock.Add(time.Duration(n.Add(1)) * time.Second) }),
		store: newMemStore(), eng: newFakeEngine(),
		asg:    &fakeAssigner{workers: workers},
		roster: &fakeRoster{profiles: map[string]string{}, reviewer: &taskflow.Reviewer{Handle: "rev", ProfileID: "profile-rev"}},
		crash:  &crasher{},
	}
	for _, w := range workers {
		h.roster.profiles[w] = "profile-" + w
	}
	return h
}

// service builds a Service over the shared state; every call is a "fresh
// process" that has only the durable state.
func (h *harness) service() *taskflow.Service {
	h.t.Helper()
	var arts taskflow.Artifacts
	if h.arts != nil {
		arts = crashArtifacts{h.arts, h.crash}
	}
	s, err := taskflow.New(taskflow.Config{
		Artifacts: arts,
		Refs:      h.refs,
		Memory:    h.memory,
		Tasks:     crashTasks{h.tasks, h.crash},
		Engine:    crashEngine{h.eng, h.crash},
		Assigner:  h.asg,
		Roster:    h.roster,
		Grants: func(_ context.Context, _ control.Principal, profile string) (control.Grant, error) {
			return control.Grant{ProfileID: profile}, nil
		},
		Store: crashStore{h.store, h.crash},
		Now: func() time.Time {
			if !h.now.IsZero() {
				return h.now
			}
			return time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
		},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *harness) submit(id, text string) taskflow.SubmitResult {
	h.t.Helper()
	res, err := h.service().Submit(context.Background(), h.p, taskflow.SubmitInput{ID: id, Text: text})
	if err != nil {
		h.t.Fatalf("submit: %v", err)
	}
	return res
}

func (h *harness) reconcile() taskflow.Report {
	h.t.Helper()
	rep, err := h.service().Reconcile(context.Background(), h.p)
	if err != nil {
		h.t.Fatalf("reconcile: %v", err)
	}
	return rep
}

// settle reconciles until two scans in a row move nothing: a step that starts
// a Run moves no task, and the scan after it is the one that follows the Run.
func (h *harness) settle() {
	h.t.Helper()
	quiet := 0
	for i := 0; i < 20; i++ {
		if h.reconcile().Moved != 0 {
			quiet = 0
		} else if quiet++; quiet == 2 {
			return
		}
	}
	h.t.Fatal("task flow did not settle")
}

func (h *harness) get(id string) task.Task {
	h.t.Helper()
	tk, err := h.tasks.Get(context.Background(), h.p, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return tk
}

func (h *harness) states(id string) []task.State {
	h.t.Helper()
	evs, err := h.tasks.Events(context.Background(), h.p, id)
	if err != nil {
		h.t.Fatal(err)
	}
	out := make([]task.State, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.To)
	}
	return out
}

func (h *harness) assignments(id string) []task.Assignment {
	h.t.Helper()
	a, err := h.tasks.Assignments(context.Background(), h.p, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

func (h *harness) lastReason(id string) string {
	h.t.Helper()
	evs, _ := h.tasks.Events(context.Background(), h.p, id)
	return evs[len(evs)-1].Reason
}

// deliver scripts the worker Run of an attempt to succeed.
func (h *harness) deliver(id string, attempt int) {
	h.eng.set(fmt.Sprintf("task.%s.%d.worker", id, attempt), result{status: control.Delivered, text: "worker output"})
}

// approve scripts the review Run of an attempt to approve.
func (h *harness) approve(id string, attempt int) {
	h.eng.set(fmt.Sprintf("task.%s.%d.review", id, attempt), result{status: control.Delivered, text: approveJSON})
}

// advance moves the flow's clock forward; the first call starts from the
// default 09:00.
func (h *harness) advance(d time.Duration) {
	if h.now.IsZero() {
		h.now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	}
	h.now = h.now.Add(d)
}

// drain settles, then lets every pending retry fall due, until nothing moves.
func (h *harness) drain() {
	h.t.Helper()
	for i := 0; i < 8; i++ {
		h.settle()
		h.advance(taskflow.RetryBackoff3 + time.Second)
	}
	h.settle()
}

// scriptReview scripts the review Run of an attempt and all of its retries to
// the same outcome.
func (h *harness) scriptReview(id string, attempt int, r result) {
	base := fmt.Sprintf("task.%s.%d.review", id, attempt)
	h.eng.set(base, r)
	for n := 1; n <= taskflow.MaxRecoverableRetries; n++ {
		h.eng.set(fmt.Sprintf("%s.r%d", base, n), r)
	}
}
