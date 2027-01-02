package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/channelbridge"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/router"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/verification"
)

const (
	teamScope     = "team-a"
	workerProfile = "worker-profile"
	reviewProfile = "review-profile"
	resultFile    = "result.txt"
	resultText    = "fixture accepted"
)

// teamExecutor stands in for the model. It answers the dispatch classifier,
// worker Runs and review Runs, telling them apart by the request alone, and
// records what it was asked so tests can check the prompts.
type teamExecutor struct {
	mu       sync.Mutex
	pick     string              // handle the classifier answers
	verdicts map[string][]string // task marker -> queued review answers
	classify int
	// classReserve is what the classifier turn reserves (input, output) and
	// classUsage what it reports back; the defaults are 1 and 1 with no usage
	// report, which keeps the reservation charged.
	classReserve [2]int
	classUsage   *execution.Usage
	workerObj    []string
	seen         []seenRequest // worker and review requests, in order
	// workerHook and reviewHook, when set, run inside the matching Run the way
	// the model's tool calls would, and may use the request's proposal sink.
	workerHook func(ctx context.Context, r execution.Request)
	reviewHook func(ctx context.Context, r execution.Request)
}

// seenRequest is what a worker or review Run was handed: its objective, the
// artifact references it may read and what reading each of them returned.
type seenRequest struct {
	review    bool
	objective string
	scope     string
	grants    []execution.ArtifactGrant
	read      map[string]string // ref -> content read through the request's reader
	readErr   error
}

func (x *teamExecutor) record(ctx context.Context, r execution.Request, review bool) {
	s := seenRequest{review: review, objective: r.Objective, scope: r.Scope, grants: r.Artifacts, read: map[string]string{}}
	for _, g := range r.Artifacts {
		data, err := r.ArtifactReader.ReadArtifact(ctx, r.Scope, g.Ref)
		if err != nil {
			s.readErr = err
			continue
		}
		s.read[g.Ref] = string(data)
	}
	x.seen = append(x.seen, s)
}

func (x *teamExecutor) Execute(ctx context.Context, r execution.Request) (execution.Result, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	switch {
	case strings.HasPrefix(r.RunID, "dispatch-"):
		x.classify++
		if r.MaxTurns != 1 || len(r.ReadPaths) != 0 || len(r.WritePaths) != 0 {
			return execution.Result{}, errors.New("classifier request is not a bare single turn")
		}
		inTok, outTok, id := 1, 1, r.AttemptID+".model.1"
		if x.classReserve[1] > 0 {
			inTok, outTok = x.classReserve[0], x.classReserve[1]
		}
		if err := r.Budget.Reserve(ctx, id, inTok, outTok); err != nil {
			return execution.Result{}, err
		}
		if x.classUsage != nil {
			if err := r.Budget.Settle(ctx, id, *x.classUsage, true); err != nil {
				return execution.Result{}, err
			}
		}
		out, _ := json.Marshal(map[string]string{"handle": x.pick, "reason": "fits the responsibility"})
		return execution.Result{Text: string(out), UsageKnown: true}, nil
	case strings.HasPrefix(r.Objective, "Review the result"):
		x.record(ctx, r, true)
		if x.reviewHook != nil {
			x.reviewHook(ctx, r)
		}
		if err := writeResult(r); err != nil {
			return execution.Result{}, err
		}
		verdict := `{"decision":"approve","findings":[]}`
		for marker, queue := range x.verdicts {
			if strings.Contains(r.Objective, marker) && len(queue) > 0 {
				verdict, x.verdicts[marker] = queue[0], queue[1:]
			}
		}
		return execution.Result{Text: verdict, UsageKnown: true, Writes: receipts(r)}, nil
	case strings.HasPrefix(r.Objective, "Task:"):
		x.workerObj = append(x.workerObj, r.Objective)
		x.record(ctx, r, false)
		if x.workerHook != nil {
			x.workerHook(ctx, r)
		}
		if err := writeResult(r); err != nil {
			return execution.Result{}, err
		}
		return execution.Result{Text: "worker finished the task", UsageKnown: true, Writes: receipts(r)}, nil
	}
	return execution.Result{}, errors.New("unexpected request")
}

func (x *teamExecutor) classified() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.classify
}

func writeResult(r execution.Request) error {
	path := filepath.Join(r.Workspace, resultFile)
	// Runs of several tasks share the workspace. Rewriting the same content
	// would empty the file for a moment, while another task registers it.
	if data, err := os.ReadFile(path); err == nil && string(data) == resultText {
		return nil
	}
	return os.WriteFile(path, []byte(resultText), 0o600)
}

func receipts(r execution.Request) []execution.WriteReceipt {
	sum := sha256.Sum256([]byte(resultText))
	return []execution.WriteReceipt{{Path: resultFile, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(resultText)), AttemptID: r.AttemptID}}
}

type allowAuthority struct{}

func (allowAuthority) Current(context.Context, control.Principal, control.Grant) error { return nil }

// lockedBuffer collects log output from many goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type teamHarness struct {
	logs      *lockedBuffer
	svc       *Service
	store     *sqlitestore.Store
	exec      *teamExecutor
	router    *router.Service
	p         control.Principal
	root      string
	configDir string
	clock     func() time.Time // the team's clock when a test fixes it; nil is the real one
}

func teamGrantFixture(workspace, profile string) control.Grant {
	return control.Grant{ProfileID: profile, Workspace: workspace, Provider: "fixture-route", Model: "fixture-model", MaxTokens: 10000, TimeoutMS: 10000,
		ExpiresAtMS: time.Now().Add(time.Hour).UnixMilli(), AutoApprove: true,
		Nodes:        []control.Node{{ID: "work", Instruction: "do the work", WritePaths: []string{resultFile}, MaxTurns: 2, MaxOutputTokens: 256}},
		Verification: verification.Policy{Version: "v1", Rules: []verification.Rule{{Path: resultFile, Kind: verification.KindTextContains, Expected: resultText}}},
		Targets:      []control.Target{{ID: "desktop", Provider: control.ProviderDesktop}}}
}

func teamConfigJSON(t *testing.T, root string, team *TeamConfig) string {
	t.Helper()
	var profiles []Profile
	for _, id := range []string{workerProfile, reviewProfile} {
		ws := filepath.Join(root, id)
		if err := os.Mkdir(ws, 0o700); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
		profiles = append(profiles, Profile{ID: id, Name: id, Enabled: true, Scopes: []string{teamScope}, Grant: teamGrantFixture(ws, id)})
	}
	c := Config{Version: ConfigVersion, Workers: 1, Profiles: profiles, Team: team,
		Accounts: []channelbridge.Account{{ID: "hook", Provider: control.ProviderWebhook, Enabled: true}},
		Bindings: []router.Binding{{ID: "chat-binding", Provider: control.ProviderWebhook, Account: "hook", Chat: "room", Sender: "alice", Scope: teamScope, Owner: teamScope, ProfileID: workerProfile, Enabled: true}}}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// newTeamHarness builds the platform on real SQLite with a fake model and
// starts it: engine workers, notice delivery and the reconcile loop.
func newTeamHarness(t *testing.T, team *TeamConfig) *teamHarness {
	t.Helper()
	return newTeamHarnessAt(t, team, nil)
}

// newTeamHarnessAt is newTeamHarness with the team's clock fixed to clock; nil
// keeps the real one.
func newTeamHarnessAt(t *testing.T, team *TeamConfig, clock func() time.Time) *teamHarness {
	t.Helper()
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlitestore.Open(ctx, filepath.Join(root, "state", "team.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	configDir := filepath.Join(root, "config")
	if err := os.Mkdir(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	h := &teamHarness{store: store, root: root, configDir: configDir, clock: clock, exec: &teamExecutor{verdicts: map[string][]string{}}, p: control.Principal{Scope: teamScope, Owner: teamScope}}
	h.boot(t)
	if _, err := h.svc.config.save(teamConfigJSON(t, root, team)); err != nil {
		t.Fatal(err)
	}
	h.svc.start(1)
	return h
}

// boot starts a platform service over the harness's store and configuration the
// way a process start does, with the fake model in place of the real one. Called
// again it is a restart: the old service is closed and the durable state stays.
func (h *teamHarness) boot(t *testing.T) {
	t.Helper()
	if h.svc != nil {
		h.svc.Close()
	}
	// New starts its workers as soon as it finds a configuration, which would
	// let them run with the real executor before the fake is in place; hide the
	// file until it is.
	cfgPath := filepath.Join(h.configDir, ConfigFileName)
	hidden := cfgPath + ".hidden"
	restart := false
	if _, err := os.Stat(cfgPath); err == nil {
		restart = true
		if err := os.Rename(cfgPath, hidden); err != nil {
			t.Fatal(err)
		}
	}
	h.logs = &lockedBuffer{}
	svc := New(h.store, h.configDir, slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(svc.Close)
	if svc.Team() == nil {
		t.Fatal("SQLite store must yield a team")
	}
	svc.Engine.Executor = h.exec
	svc.Engine.Authority = allowAuthority{}
	svc.team.executor = h.exec
	svc.team.interval = 20 * time.Millisecond
	if h.clock != nil {
		svc.team.now = h.clock
	}
	// The real resolver preflights a live model route; this one returns the
	// configured grant unchanged, which is what the platform resolver does
	// after a successful preflight.
	svc.grant = func(_ context.Context, p control.Principal, id string) (control.Grant, error) {
		c, err := svc.config.load()
		if err != nil {
			return control.Grant{}, control.ErrUnavailable
		}
		for _, profile := range c.Profiles {
			if profile.ID == id && profile.Enabled && contains(profile.Scopes, p.Scope) {
				return profile.Grant, nil
			}
		}
		return control.Grant{}, control.ErrNotFound
	}
	h.svc = svc
	h.router = router.New(svc.Engine, func() []router.Binding {
		c, err := svc.config.load()
		if err != nil {
			return nil
		}
		return c.Bindings
	}, svc.Grant, svc.logger, svc.routerOptions()...)
	if restart {
		if err := os.Rename(hidden, cfgPath); err != nil {
			t.Fatal(err)
		}
		svc.start(1)
	}
}

func (h *teamHarness) addBot(t *testing.T, handle string, role bot.Role, duty string) {
	t.Helper()
	profile := workerProfile
	if role == bot.RoleReviewer {
		profile = reviewProfile
	}
	if _, err := h.svc.team.Bots.Create(context.Background(), h.p, bot.CreateInput{Handle: handle, DisplayName: handle, Responsibility: duty, ProfileID: profile, Role: role}); err != nil {
		t.Fatal(err)
	}
}

func (h *teamHarness) say(t *testing.T, message, text string) router.Decision {
	t.Helper()
	d, err := h.router.Handle(context.Background(), router.Envelope{Provider: control.ProviderWebhook, Account: "hook", EventID: "event-" + message, MessageID: message, Chat: "room", Sender: "alice", Text: text, Authenticated: true, ThreadKnown: true})
	if err != nil {
		t.Fatalf("router: %+v %v", d, err)
	}
	return d
}

func (h *teamHarness) waitState(t *testing.T, id string, want task.State) task.Task {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		tk, err := h.svc.team.Tasks.Get(context.Background(), h.p, id)
		if err != nil {
			t.Fatal(err)
		}
		if tk.State == want {
			return tk
		}
		if task.IsTerminal(tk.State) || tk.State == task.Blocked || time.Now().After(deadline) {
			events, _ := h.svc.team.Tasks.Events(context.Background(), h.p, id)
			t.Fatalf("task %s is %s, want %s; events %+v", id, tk.State, want, events)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *teamHarness) assignments(t *testing.T, id string) []task.Assignment {
	t.Helper()
	as, err := h.svc.team.Tasks.Assignments(context.Background(), h.p, id)
	if err != nil {
		t.Fatal(err)
	}
	return as
}

func path(events []task.Event) string {
	var b []string
	for _, e := range events {
		b = append(b, string(e.To))
	}
	return strings.Join(b, ">")
}

func ruleTeam() *TeamConfig {
	return &TeamConfig{Rules: []TeamRule{{Handle: "coder", Keywords: []string{"bug"}}}, Classifier: &TeamClassifier{Model: "fixture-classifier"}}
}

func TestTeamEndToEndRuleAndModelDispatch(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects in the code base.")
	h.addBot(t, "writer", bot.RoleWorker, "Writes documentation and release notes.")
	h.addBot(t, "checker", bot.RoleReviewer, "Reviews finished work.")
	h.exec.pick = "writer"
	ctx := context.Background()

	// A keyword rule decides: no model is asked.
	d := h.say(t, "m-rule", "please fix the bug in the login form")
	if d.Action != router.ActionTask || d.Code != router.CodeAccepted || d.UsedLLM || d.TaskID == "" {
		t.Fatalf("rule decision %+v", d)
	}
	done := h.waitState(t, d.TaskID, task.Done)
	as := h.assignments(t, d.TaskID)
	if len(as) != 1 || as[0].Assignee != "coder" || as[0].Basis != task.BasisRule || as[0].Model != "" || done.Assignee != "coder" {
		t.Fatalf("rule assignment %+v", as)
	}
	events, _ := h.svc.team.Tasks.Events(ctx, h.p, d.TaskID)
	if got := path(events); got != "recorded>routed>running>needs_review>in_review>done" {
		t.Fatalf("rule path %s", got)
	}
	if h.exec.classified() != 0 {
		t.Fatalf("model asked %d times for a rule hit", h.exec.classified())
	}
	links, err := h.store.Links(ctx, teamScope, d.TaskID)
	if err != nil || len(links) != 2 || links[0].Kind != taskflow.KindWorker || links[1].Kind != taskflow.KindReview {
		t.Fatalf("links %+v %v", links, err)
	}
	for _, l := range links {
		r, err := h.svc.Engine.Get(ctx, h.p, l.RunID)
		if err != nil || r.Status != control.Delivered {
			t.Fatalf("run %+v %v", r, err)
		}
	}

	// No rule matches: the model picks among the workers.
	d = h.say(t, "m-llm", "draft the notes for the next version")
	if d.Action != router.ActionTask || !d.UsedLLM || !router.ValidDecision(d) {
		t.Fatalf("model decision %+v", d)
	}
	h.waitState(t, d.TaskID, task.Done)
	as = h.assignments(t, d.TaskID)
	if len(as) != 1 || as[0].Assignee != "writer" || as[0].Basis != task.BasisLLM || as[0].Model != "fixture-classifier" || len(as[0].Candidates) != 2 {
		t.Fatalf("model assignment %+v", as)
	}
	// The reconcile loop may pick the new task up while Submit is still
	// driving it; both then ask the model and the task's CAS keeps one answer.
	asked := h.exec.classified()
	if asked < 1 || asked > 2 {
		t.Fatalf("model asked %d times", asked)
	}

	// A redelivered message resumes the same task and starts nothing new.
	again := h.say(t, "m-llm", "draft the notes for the next version")
	if again.TaskID != d.TaskID || h.exec.classified() != asked {
		t.Fatalf("replay %+v classify=%d", again, h.exec.classified())
	}
	all, err := h.svc.team.Tasks.ListByState(ctx, h.p, task.MaxListTasks, task.States()...)
	if err != nil || len(all) != 2 {
		t.Fatalf("tasks %d %v", len(all), err)
	}
	// Logs carry codes and IDs, never the task text or what the model said.
	logs := h.logs.String()
	if !strings.Contains(logs, "dispatch.decided") {
		t.Fatal("expected dispatch log lines")
	}
	for _, secret := range []string{"login form", "notes for the next version", "fits the responsibility", "worker finished the task"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("log leaks %q", secret)
		}
	}
}

func TestTeamClassifierWorkspace(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	cl, err := h.svc.team.classifierFor("team", TeamClassifier{Model: "m1"})
	if err != nil || cl == nil {
		t.Fatal(err)
	}
	dir := h.svc.team.workspace
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 || !filepath.IsAbs(dir) {
		t.Fatalf("workspace %v %v", fi, err)
	}
	if real, _ := filepath.EvalSymlinks(dir); real != dir {
		t.Fatal("workspace is not canonical")
	}
	if again, _ := h.svc.team.classifierFor("team", TeamClassifier{Model: "m1"}); again != cl {
		t.Fatal("classifier rebuilt for the same route")
	}
	if other, _ := h.svc.team.classifierFor("team", TeamClassifier{Model: "m2"}); other == cl || h.svc.team.workspace != dir {
		t.Fatal("route change must rebuild the classifier in the same workspace")
	}
	h.svc.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("workspace left behind: %v", err)
	}
}

func TestTeamEndToEndReviewRejectionAndExplicitHandle(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects in the code base.")
	h.addBot(t, "writer", bot.RoleWorker, "Writes documentation and release notes.")
	h.addBot(t, "checker", bot.RoleReviewer, "Reviews finished work.")
	h.exec.verdicts["marker-reject"] = []string{`{"decision":"request_changes","findings":[{"summary":"add a regression test"}]}`}
	ctx := context.Background()

	d := h.say(t, "m-reject", "fix the bug marker-reject")
	tk := h.waitState(t, d.TaskID, task.Done)
	if tk.Attempt != 2 || tk.ReviewCycles != 1 {
		t.Fatalf("task after one rejection %+v", tk)
	}
	events, _ := h.svc.team.Tasks.Events(ctx, h.p, d.TaskID)
	if got := path(events); got != "recorded>routed>running>needs_review>in_review>routed>running>needs_review>in_review>done" {
		t.Fatalf("rejection path %s", got)
	}
	h.exec.mu.Lock()
	var second string
	for _, o := range h.exec.workerObj {
		if strings.Contains(o, "marker-reject") && strings.Contains(o, "add a regression test") {
			second = o
		}
	}
	h.exec.mu.Unlock()
	if second == "" {
		t.Fatal("the second worker Run did not carry the review findings")
	}

	// An explicit @handle wins over a matching keyword rule.
	d = h.say(t, "m-explicit", "@writer fix the bug in the docs")
	if d.UsedLLM {
		t.Fatalf("explicit decision %+v", d)
	}
	h.waitState(t, d.TaskID, task.Done)
	as := h.assignments(t, d.TaskID)
	if len(as) != 1 || as[0].Assignee != "writer" || as[0].Basis != task.BasisExplicit {
		t.Fatalf("explicit assignment %+v", as)
	}

	// Naming a reviewer is not a worker: the requester is asked to clarify.
	d = h.say(t, "m-bad-handle", "@checker fix the bug")
	if d.Action != router.ActionClarification || d.Code != router.CodeHandleRequired || d.TaskID == "" {
		t.Fatalf("clarify decision %+v", d)
	}
	if tk, err := h.svc.team.Tasks.Get(ctx, h.p, d.TaskID); err != nil || tk.State != task.Recorded {
		t.Fatalf("clarified task %+v %v", tk, err)
	}
}

func TestTeamFreeTextNeedsConfigAndWorker(t *testing.T) {
	h := newTeamHarness(t, nil)
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects in the code base.")
	if d := h.say(t, "m-off", "fix the bug"); d.Action != router.ActionClarification || d.Code != router.CodeClarification || d.TaskID != "" {
		t.Fatalf("team off %+v", d)
	}
	if _, err := h.svc.team.Submit(context.Background(), h.p, "t-off", "fix the bug", ""); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("submit while team is off: %v", err)
	}

	h2 := newTeamHarness(t, ruleTeam())
	h2.addBot(t, "checker", bot.RoleReviewer, "Reviews finished work.")
	if d := h2.say(t, "m-noworker", "fix the bug"); d.Action != router.ActionClarification || d.Code != router.CodeClarification {
		t.Fatalf("no worker %+v", d)
	}
}

func TestTeamCompletesWithoutReviewer(t *testing.T) {
	h := newTeamHarness(t, &TeamConfig{})
	h.addBot(t, "solo", bot.RoleWorker, "Does everything.")
	d := h.say(t, "m-solo", "tidy up the readme")
	h.waitState(t, d.TaskID, task.Done)
	events, _ := h.svc.team.Tasks.Events(context.Background(), h.p, d.TaskID)
	if last := events[len(events)-1]; last.Reason != "未配置审查，直接完成" {
		t.Fatalf("last event %+v", last)
	}
}

func TestTeamRosterAdapters(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	ctx := context.Background()
	if _, err := h.svc.team.Reviewer(ctx, h.p); !errors.Is(err, taskflow.ErrNoReviewer) {
		t.Fatalf("no reviewer: %v", err)
	}
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects.")
	h.addBot(t, "zed", bot.RoleReviewer, "Reviews.")
	h.addBot(t, "amy", bot.RoleReviewer, "Reviews too.")
	rv, err := h.svc.team.Reviewer(ctx, h.p)
	if err != nil || rv.Handle != "amy" || rv.ProfileID != reviewProfile {
		t.Fatalf("reviewer %+v %v", rv, err)
	}
	amy, _ := h.svc.team.Bots.Get(ctx, h.p, "amy")
	if _, err := h.svc.team.Bots.SetEnabled(ctx, h.p, "amy", amy.Version, false); err != nil {
		t.Fatal(err)
	}
	if rv, _ = h.svc.team.Reviewer(ctx, h.p); rv.Handle != "zed" {
		t.Fatalf("disabled reviewer chosen %+v", rv)
	}
	if id, err := h.svc.team.Profile(ctx, h.p, "coder"); err != nil || id != workerProfile {
		t.Fatalf("worker profile %q %v", id, err)
	}
	for _, handle := range []string{"zed", "amy", "ghost"} {
		if _, err := h.svc.team.Profile(ctx, h.p, handle); !errors.Is(err, taskflow.ErrUnknownBot) {
			t.Fatalf("%s: %v", handle, err)
		}
	}
	// Bots can only use a profile platform.json defines for their scope.
	_, err = h.svc.team.Bots.Create(ctx, h.p, bot.CreateInput{Handle: "rogue", DisplayName: "rogue", Responsibility: "x", ProfileID: "missing", Role: bot.RoleWorker})
	if !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("unknown profile: %v", err)
	}
	// The assigner maps dispatch errors onto the task flow's sentinels.
	if _, err := h.svc.team.Assign(ctx, h.p, "anything", "", []string{"coder"}); !errors.Is(err, taskflow.ErrNoWorker) {
		t.Fatalf("no worker left: %v", err)
	}
	if _, err := h.svc.team.Assign(ctx, h.p, "anything", "ghost", nil); !errors.Is(err, taskflow.ErrNeedsClarification) {
		t.Fatalf("unknown explicit: %v", err)
	}
}

func TestTeamGrantIsStableAndLocalScopeNeedsBinding(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	ctx := context.Background()
	a, err := h.svc.teamGrant(ctx, h.p, workerProfile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.svc.teamGrant(ctx, h.p, workerProfile)
	if err != nil || control.Digest(a) != control.Digest(b) || a.SourceBindingID != "" {
		t.Fatalf("grant not stable or carries a binding: %v", err)
	}

	// Put the profiles and the chat binding in the local scope.
	c, err := h.svc.config.load()
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Profiles {
		c.Profiles[i].Scopes = []string{control.LocalScope}
	}
	c.Bindings[0].Scope, c.Bindings[0].Owner = control.LocalScope, control.LocalOwner
	extra := c.Bindings[0]
	extra.ID, extra.Sender = "a-first-binding", "bob"
	c.Bindings = append(c.Bindings, extra)
	data, _ := json.Marshal(c)
	if _, err := h.svc.config.save(string(data)); err != nil {
		t.Fatal(err)
	}
	local := control.Principal{Scope: control.LocalScope, Owner: control.LocalOwner}
	g1, err := h.svc.teamGrant(ctx, local, workerProfile)
	if err != nil || g1.SourceBindingID != "a-first-binding" || g1.SourceBindingHash != control.Digest(extra) {
		t.Fatalf("local grant %+v %v", g1.SourceBindingID, err)
	}
	g2, _ := h.svc.teamGrant(ctx, local, workerProfile)
	if control.Digest(g1) != control.Digest(g2) {
		t.Fatal("local grant hash changes between calls")
	}
	// The real store accepts the Run, and replaying the same key is idempotent.
	in := &control.Ingress{Account: taskflow.IngressAccount, EventID: "e1", MessageID: "e1", ContentHash: strings.Repeat("a", 64)}
	r1, created, err := h.svc.Engine.Start(ctx, local, "task.t1.1.worker", "Task:\nx", "", g1, in)
	if err != nil || !created {
		t.Fatalf("local start %v", err)
	}
	r2, created, err := h.svc.Engine.Start(ctx, local, "task.t1.1.worker", "Task:\nx", "", g2, in)
	if err != nil || created || r2.ID != r1.ID {
		t.Fatalf("replay created=%v err=%v", created, err)
	}
	// Without the binding source the store refuses a local Run.
	if _, _, err := h.svc.Engine.Start(ctx, local, "task.t2.1.worker", "Task:\ny", "", a, &control.Ingress{Account: taskflow.IngressAccount, EventID: "e2", MessageID: "e2", ContentHash: strings.Repeat("b", 64)}); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("local run without binding: %v", err)
	}
	// No binding routes the reviewer profile: the grant is denied, which
	// blocks the task instead of retrying.
	if _, err := h.svc.teamGrant(ctx, local, reviewProfile); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("local grant without binding: %v", err)
	}
}

func TestTeamReconcileLoopStopsOnClose(t *testing.T) {
	h := newTeamHarness(t, ruleTeam())
	h.addBot(t, "coder", bot.RoleWorker, "Fixes defects.")
	// Record a task without driving it; only the loop can move it on. The input
	// comes first, as in Submit: the loop blocks a task that has none.
	if _, err := h.store.InsertInput(context.Background(), teamScope, taskflow.Input{TaskID: "loop-task", Text: "fix the bug"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.team.Tasks.Create(context.Background(), h.p, task.CreateInput{ID: "loop-task", Title: "loop"}); err != nil {
		t.Fatal(err)
	}
	h.waitState(t, "loop-task", task.Done)
	stopped := make(chan struct{})
	go func() { h.svc.Close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not stop the reconcile loop")
	}
}
