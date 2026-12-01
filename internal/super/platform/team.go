package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/dispatch"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/httpapi"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/router"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// reconcileInterval is how often the background loop drives every scope's
// open tasks.
const reconcileInterval = 3 * time.Second

// teamStore is what the team needs from the durable store. The SQLite store
// implements all of it; a store without it gets no team.
type teamStore interface {
	artifact.Repository
	bot.Repository
	task.Repository
	taskflow.Store
	prompt.Repository
	botmemory.Repository
	handoff.Repository
	handoff.Lineage
	dispatch.UsageLedger
	teamExtras
}

// teamExtras is what wiring the proposal tools, memory recall and handoffs
// needs beyond the repositories of the feature packages.
type teamExtras interface {
	// GetLinkByRun finds the task attempt a Run belongs to.
	GetLinkByRun(ctx context.Context, scope, runID string) (taskflow.Link, error)
	// GetRecall and StoreRecall keep the memory section of a worker attempt;
	// the first stored text wins.
	GetRecall(ctx context.Context, scope, taskID string, attempt int) (string, bool, error)
	StoreRecall(ctx context.Context, scope, taskID string, attempt int, text string, at time.Time) (string, error)
	// BumpProposal counts one proposal of a Run and reports whether it is
	// within max.
	BumpProposal(ctx context.Context, scope, runID, kind string, max int) (bool, error)
	// ListHandoffsWithoutTask returns accepted handoffs whose child task was
	// never created.
	ListHandoffsWithoutTask(ctx context.Context, scope string, limit int) ([]handoff.Handoff, error)
}

// Team wires the bot roster, dispatch and the task flow onto the platform.
// Bots live in the database; how tasks are dispatched comes from the team
// section of platform.json, read afresh on every decision.
type Team struct {
	Bots  *bot.Service
	Tasks *task.Service
	Flow  *taskflow.Service
	// Artifacts holds the versioned files tasks produced; nil when its
	// snapshot directory could not be prepared.
	Artifacts *artifact.Service
	// Prompts holds skills and routines, Memory the bot memories awaiting or
	// past review, Handoffs the audit of bot-proposed handoffs.
	Prompts  *prompt.Service
	Memory   *botmemory.Service
	Handoffs *handoff.Service

	service  *Service
	store    teamStore
	logger   *slog.Logger
	executor execution.Executor // runs the classifier's single model turn
	interval time.Duration      // pause between reconcile passes
	now      func() time.Time   // the clock routines and memories use

	handoffMu sync.Mutex // serializes handoff proposals so sequence numbers are unique

	mu          sync.Mutex
	workspace   string                              // empty directory the classifier runs in
	classifiers map[string]*dispatch.ExecClassifier // by scope, route and allowance
}

// artifactDirectory is where artifact snapshots live under the state directory.
const artifactDirectory = "artifacts"

func newTeam(s *Service, store teamStore, executor execution.Executor, stateDir string) *Team {
	t := &Team{service: s, store: store, logger: s.logger, executor: executor, interval: reconcileInterval, now: time.Now}
	clock := func() time.Time { return t.now() }
	t.Bots = bot.NewService(store, nil, bot.WithProfileCheck(s.profileExists))
	t.Tasks = task.NewService(store, nil)
	t.Prompts = prompt.NewService(store, clock, prompt.WithBotCheck(t.checkWorker))
	t.Memory = botmemory.NewService(store, clock)
	t.Handoffs = handoff.NewService(store, handoffRoster{t}, store, clock)
	s.Engine.Proposals = t
	cfg := taskflow.Config{Tasks: t.Tasks, Engine: s.Engine, Assigner: t, Roster: t, Grants: s.teamGrant, Store: store, Memory: t, Logger: s.logger}
	if arts, err := artifact.NewService(store, filepath.Join(stateDir, artifactDirectory)); err == nil {
		t.Artifacts = arts
		cfg.Artifacts = arts
		cfg.Refs = t.resolveRefs
		s.Engine.Artifacts = ArtifactReader{Service: arts}
	} else {
		s.logger.Warn("Super artifact store unavailable; task files will not be registered", "action", "team.artifacts", "code", "artifacts_unavailable")
	}
	t.Flow, _ = taskflow.New(cfg)
	return t
}

// ArtifactReader adapts the artifact service to the "read bytes by scope and
// reference text" shape the Run engine uses to hand artifacts to a Run. A
// reference outside the scope, unknown, or whose snapshot no longer matches
// its hash is an error.
type ArtifactReader struct{ Service *artifact.Service }

// ReadArtifact returns the verified content of the artifact version that ref
// (id@version) names in scope.
func (r ArtifactReader) ReadArtifact(ctx context.Context, scope, ref string) ([]byte, error) {
	if r.Service == nil {
		return nil, artifact.ErrUnavailable
	}
	parsed, err := artifact.ParseRef(ref)
	if err != nil {
		return nil, err
	}
	_, data, err := r.Service.Read(ctx, scope, parsed)
	return data, err
}

// Team returns the bot team, or nil when the store cannot hold one.
func (s *Service) Team() *Team { return s.team }

// profileExists accepts a profile that platform.json defines for the scope.
func (s *Service) profileExists(_ context.Context, p control.Principal, id string) error {
	c, err := s.config.load()
	if err != nil {
		return control.ErrUnavailable
	}
	for _, profile := range c.Profiles {
		if profile.ID == id && contains(profile.Scopes, p.Scope) {
			return nil
		}
	}
	return control.ErrNotFound
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// settings returns the team section, and false when the team is off.
func (t *Team) settings() (TeamConfig, bool) {
	c, err := t.service.config.load()
	if err != nil || c.Team == nil {
		return TeamConfig{}, false
	}
	return *c.Team, true
}

// Assign implements taskflow.Assigner: every enabled bot of the scope is a
// candidate and dispatch picks among the workers.
func (t *Team) Assign(ctx context.Context, p control.Principal, text, explicit string, excluded []string) (task.Assignment, error) {
	cfg, ok := t.settings()
	if !ok {
		return task.Assignment{}, taskflow.ErrNeedsClarification
	}
	bots, err := t.Bots.List(ctx, p, false)
	if err != nil {
		return task.Assignment{}, err
	}
	candidates := make([]dispatch.Candidate, len(bots))
	for i, b := range bots {
		candidates[i] = dispatch.Candidate{Handle: b.Handle, Responsibility: b.Responsibility, Role: string(b.Role)}
	}
	var classifier dispatch.Classifier
	if cfg.usesModel() {
		if c, cerr := t.classifierFor(p.Scope, *cfg.Classifier); cerr == nil {
			classifier = c
		} else {
			t.logger.WarnContext(ctx, "Super dispatch classifier unavailable", "action", "team.classifier", "code", "classifier_unavailable")
		}
	}
	a, err := dispatch.New(classifier, t.logger).Decide(ctx, dispatch.Input{
		Text: text, Explicit: explicit, Candidates: candidates, Excluded: excluded,
		Rules: cfg.rules(), DefaultHandle: cfg.DefaultHandle,
	})
	switch {
	case errors.Is(err, dispatch.ErrNeedsClarification):
		return task.Assignment{}, fmt.Errorf("%w: %w", taskflow.ErrNeedsClarification, err)
	case errors.Is(err, dispatch.ErrNoCandidate):
		return task.Assignment{}, fmt.Errorf("%w: %w", taskflow.ErrNoWorker, err)
	}
	return a, err
}

// classifierFor returns the classifier of a scope for the configured route and
// daily allowance, building it (and the shared empty workspace) on first use or
// after either changed. With a daily allowance its model requests are charged
// to the scope's ledger; without one it is limited to one request per call.
func (t *Team) classifierFor(scope string, c TeamClassifier) (*dispatch.ExecClassifier, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%d", scope, c.Provider, c.Model, c.DailyTokens)
	if cl := t.classifiers[key]; cl != nil {
		return cl, nil
	}
	if t.workspace == "" {
		dir, err := classifierWorkspace()
		if err != nil {
			return nil, err
		}
		t.workspace = dir
	}
	cfg := dispatch.ExecConfig{Executor: t.executor, Provider: c.Provider, Model: c.Model, Workspace: t.workspace}
	if c.DailyTokens > 0 {
		budget, err := dispatch.NewLedgerBudget(t.store, scope, c.DailyTokens, func() time.Time { return t.now() })
		if err != nil {
			return nil, err
		}
		cfg.Budget = budget
	}
	cl, err := dispatch.NewExecClassifier(cfg)
	if err != nil {
		return nil, err
	}
	if t.classifiers == nil {
		t.classifiers = map[string]*dispatch.ExecClassifier{}
	}
	t.classifiers[key] = cl
	return cl, nil
}

// classifierWorkspace makes the private empty directory the classifier's
// executor requires. It cannot live under the Super state directory: the
// executor refuses any workspace inside it. The classifier is given no read
// or write paths, so nothing is ever put there.
func classifierWorkspace() (string, error) {
	dir, err := os.MkdirTemp("", "super-dispatch-")
	if err != nil {
		return "", err
	}
	if err = os.Chmod(dir, 0o700); err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		_ = os.Remove(dir)
		return "", err
	}
	return real, nil
}

// close removes the classifier workspace.
func (t *Team) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.workspace != "" {
		_ = os.Remove(t.workspace)
		t.workspace, t.classifiers = "", nil
	}
}

// Profile implements taskflow.Roster for workers.
func (t *Team) Profile(ctx context.Context, p control.Principal, handle string) (string, error) {
	b, err := t.Bots.Get(ctx, p, handle)
	if errors.Is(err, control.ErrNotFound) || errors.Is(err, control.ErrDenied) || errors.Is(err, control.ErrInvalid) {
		return "", taskflow.ErrUnknownBot
	}
	if err != nil {
		return "", err
	}
	if !b.Enabled || b.Role != bot.RoleWorker {
		return "", taskflow.ErrUnknownBot
	}
	return b.ProfileID, nil
}

// Reviewer implements taskflow.Roster: the enabled reviewer with the smallest
// handle, so the choice is stable.
func (t *Team) Reviewer(ctx context.Context, p control.Principal) (taskflow.Reviewer, error) {
	bots, err := t.Bots.List(ctx, p, false)
	if err != nil {
		return taskflow.Reviewer{}, err
	}
	var best *bot.Bot
	for i := range bots {
		b := &bots[i]
		if b.Enabled && b.Role == bot.RoleReviewer && (best == nil || b.Handle < best.Handle) {
			best = b
		}
	}
	if best == nil {
		return taskflow.Reviewer{}, taskflow.ErrNoReviewer
	}
	return taskflow.Reviewer{Handle: best.Handle, ProfileID: best.ProfileID}, nil
}

// Ready reports whether the scope can take a task: the team is configured and
// at least one worker bot is enabled.
func (t *Team) Ready(ctx context.Context, p control.Principal) (bool, error) {
	if _, ok := t.settings(); !ok {
		return false, nil
	}
	bots, err := t.Bots.List(ctx, p, false)
	if err != nil {
		return false, err
	}
	for _, b := range bots {
		if b.Enabled && b.Role == bot.RoleWorker {
			return true, nil
		}
	}
	return false, nil
}

// Submission is a submitted task after Submit drove it as far as it could.
type Submission = httpapi.Submission

// API is the team as the HTTP API serves it.
func (t *Team) API() *httpapi.Team {
	api := &httpapi.Team{Bots: t.Bots, Tasks: t.Tasks, Submit: t.Submit, SubmitSkill: t.submitSkillHTTP,
		Prompts: t.Prompts, Memories: t.Memory, Handoffs: t.Handoffs}
	if t.Artifacts != nil {
		api.Artifacts = t.Artifacts
	}
	return api
}

// Submit records a task and starts it. It refuses while the team is off.
func (t *Team) Submit(ctx context.Context, p control.Principal, id, text, handle string) (Submission, error) {
	return t.submit(ctx, p, taskflow.SubmitInput{ID: id, Text: text, Handle: handle})
}

func (t *Team) submit(ctx context.Context, p control.Principal, in taskflow.SubmitInput) (Submission, error) {
	if _, ok := t.settings(); !ok {
		return Submission{}, control.ErrUnavailable
	}
	res, err := t.Flow.Submit(ctx, p, in)
	out := Submission{Task: res.Task, Clarify: res.Clarify}
	if err != nil {
		return out, err
	}
	out.UsedLLM, err = t.usedLLM(ctx, p, res.Task)
	return out, err
}

// usedLLM reports whether a model chose the task's current assignee.
func (t *Team) usedLLM(ctx context.Context, p control.Principal, tk task.Task) (bool, error) {
	if tk.Attempt == 0 {
		return false, nil
	}
	as, err := t.Tasks.Assignments(ctx, p, tk.ID)
	if err != nil {
		return false, err
	}
	for _, a := range as {
		if a.Attempt == tk.Attempt {
			return a.Basis == task.BasisLLM, nil
		}
	}
	return false, nil
}

// routerTeam adapts the team to the router's port.
type routerTeam struct{ team *Team }

func (r routerTeam) Ready(ctx context.Context, p control.Principal) (bool, error) {
	return r.team.Ready(ctx, p)
}

func (r routerTeam) SubmitTask(ctx context.Context, p control.Principal, id, text string, o router.Origin) (router.TaskReceipt, error) {
	s, err := r.team.submit(ctx, p, taskflow.SubmitInput{ID: id, Text: text, Origin: taskflow.Origin{Chat: o.Chat, User: o.User}})
	if err != nil {
		return router.TaskReceipt{}, err
	}
	return router.TaskReceipt{Clarify: s.Clarify, UsedLLM: s.UsedLLM}, nil
}

func (r routerTeam) SubmitSkill(ctx context.Context, p control.Principal, id, name, text string, o router.Origin) (router.TaskReceipt, error) {
	s, err := r.team.submitSkill(ctx, p, id, name, text, "", taskflow.Origin{Chat: o.Chat, User: o.User})
	if err != nil {
		return router.TaskReceipt{}, err
	}
	return router.TaskReceipt{Clarify: s.Clarify, UsedLLM: s.UsedLLM}, nil
}

// routerOptions are the options every router the platform builds gets.
func (s *Service) routerOptions() []router.Option {
	if s.team == nil {
		return nil
	}
	return []router.Option{router.WithTeam(routerTeam{s.team})}
}

// teamGrant is the taskflow grant resolver. It returns the profile's grant
// exactly as platform.json defines it, so the same task attempt always gets
// the same grant hash while the configuration is unchanged. A local-scope Run
// without a work order must name its source binding; the enabled binding with
// the smallest ID that routes the scope to this profile is used, again so a
// replay sees the same grant. Without one the grant is denied.
func (s *Service) teamGrant(ctx context.Context, p control.Principal, profileID string) (control.Grant, error) {
	g, err := s.grant(ctx, p, profileID)
	if err != nil || p.Scope != control.LocalScope {
		return g, err
	}
	c, err := s.config.load()
	if err != nil {
		return control.Grant{}, control.ErrUnavailable
	}
	b, ok := sourceBinding(c, p, profileID)
	if !ok {
		return control.Grant{}, control.ErrDenied
	}
	g.SourceBindingID, g.SourceBindingHash = b.ID, control.Digest(b)
	return g, nil
}

func sourceBinding(c Config, p control.Principal, profileID string) (router.Binding, bool) {
	enabled := map[string]string{}
	for _, a := range c.Accounts {
		if a.Enabled {
			enabled[a.ID] = a.Provider
		}
	}
	var found []router.Binding
	for _, b := range c.Bindings {
		if b.Enabled && b.Scope == p.Scope && b.Owner == p.Owner && b.ProfileID == profileID && enabled[b.Account] == b.Provider {
			found = append(found, b)
		}
	}
	if len(found) == 0 {
		return router.Binding{}, false
	}
	sort.Slice(found, func(i, j int) bool { return found[i].ID < found[j].ID })
	return found[0], true
}

// teamScopes are the scopes the configuration can hold tasks in: every
// profile scope and every binding scope. Their owner is the scope itself, as
// the configuration requires.
func teamScopes(c Config) []string {
	set := map[string]bool{}
	for _, p := range c.Profiles {
		for _, scope := range p.Scopes {
			set[scope] = true
		}
	}
	for _, b := range c.Bindings {
		set[b.Scope] = true
	}
	out := make([]string, 0, len(set))
	for scope := range set {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}

// reconcileLoop drives every scope's open tasks until ctx ends. Errors are
// logged as safe codes only: no task text, model output or error strings.
func (t *Team) reconcileLoop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		t.reconcileAll(ctx)
		t.fireRoutines(ctx)
		t.repairHandoffs(ctx)
		timer.Reset(t.interval)
	}
}

// reconcileAll makes one Reconcile pass over every configured scope and every
// scope the database holds an open task in.
func (t *Team) reconcileAll(ctx context.Context) {
	c, err := t.service.config.load()
	if err != nil {
		return
	}
	for _, scope := range t.reconcileScopes(ctx, c) {
		if ctx.Err() != nil {
			return
		}
		rep, err := t.Flow.Reconcile(ctx, control.Principal{Scope: scope, Owner: scope})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			t.logger.WarnContext(ctx, "Super task reconcile incomplete", "action", "team.reconcile", "scope", scope, "code", reconcileCode(err), "examined", rep.Examined, "moved", rep.Moved)
			continue
		}
		if rep.Moved > 0 || rep.Stopped > 0 {
			t.logger.InfoContext(ctx, "Super tasks reconciled", "action", "team.reconcile", "scope", scope, "examined", rep.Examined, "moved", rep.Moved, "stopped", rep.Stopped)
		}
	}
}

func reconcileCode(err error) string {
	switch {
	case errors.Is(err, control.ErrConflict):
		return "conflict"
	case errors.Is(err, control.ErrDenied):
		return "denied"
	case errors.Is(err, control.ErrNotFound):
		return "not_found"
	case errors.Is(err, control.ErrInvalid):
		return "invalid"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	default:
		return "unavailable"
	}
}
