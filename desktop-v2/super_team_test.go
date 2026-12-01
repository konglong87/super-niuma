package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super"
	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/platform"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/verification"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

type teamFixture struct {
	a     *app
	team  *platform.Team
	store *sqlitestore.Store
	p     control.Principal
	root  string
}

// newTeamFixture opens the Super bridge on a temporary state directory (a real
// platform over real SQLite) and, when configured, writes platform.json with
// one profile and a keyword rule after the platform started. The platform then
// has no workers and no background loop, so nothing runs a model.
func newTeamFixture(t *testing.T, configured bool) *teamFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(super.StateDirectoryEnv, filepath.Join(root, "super"))
	a := &app{}
	t.Cleanup(a.superWorkOrders.close)
	if _, err = a.GetSuperPlatform(); err != nil {
		t.Fatal(err)
	}
	f := &teamFixture{a: a, team: a.superWorkOrders.platform.Team(), p: localSuperPrincipal(), root: root}
	var ok bool
	if f.store, ok = a.superWorkOrders.store.(*sqlitestore.Store); !ok || f.team == nil {
		t.Fatal("requires real SQLite and a team")
	}
	if configured {
		f.writeConfig(t, &platform.TeamConfig{Rules: []platform.TeamRule{{Handle: "coder", Keywords: []string{"bug"}}}})
	}
	return f
}

func (f *teamFixture) writeConfig(t *testing.T, team *platform.TeamConfig) {
	t.Helper()
	workspace := filepath.Join(f.root, "workspace")
	if err := os.MkdirAll(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	grant := control.Grant{ProfileID: "worker", Workspace: workspace, Provider: "fixture-route", Model: "fixture-model", MaxTokens: 10000, TimeoutMS: 10000,
		ExpiresAtMS: time.Now().Add(time.Hour).UnixMilli(), AutoApprove: true,
		Nodes:        []control.Node{{ID: "work", Instruction: "do the work", WritePaths: []string{"result.txt"}, MaxTurns: 2, MaxOutputTokens: 256}},
		Verification: verification.Policy{Version: "v1", Rules: []verification.Rule{{Path: "result.txt", Kind: verification.KindTextContains, Expected: "ok"}}},
		Targets:      []control.Target{{ID: "desktop", Provider: control.ProviderDesktop}}}
	data, err := json.Marshal(platform.Config{Version: platform.ConfigVersion, Workers: 1, Team: team,
		Profiles: []platform.Profile{{ID: "worker", Name: "worker", Enabled: true, Scopes: []string{control.LocalScope}, Grant: grant}}})
	if err != nil {
		t.Fatal(err)
	}
	directory, err := super.StateDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(directory, platform.ConfigFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *teamFixture) bot(t *testing.T, handle string) BotView {
	t.Helper()
	b, err := f.a.CreateSuperBot(BotInput{Handle: handle, DisplayName: strings.ToUpper(handle), Responsibility: "Works on " + handle + " things.", ProfileID: "worker", Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// task writes a task the way the platform would have left it: its request is
// stored, then it is routed and moved to state, with assignee as its bot.
func (f *teamFixture) task(t *testing.T, id, text, assignee string, state task.State) task.Task {
	t.Helper()
	ctx := context.Background()
	if _, err := f.store.InsertInput(ctx, f.p.Scope, taskflow.Input{TaskID: id, Text: text}); err != nil {
		t.Fatal(err)
	}
	tk, err := f.team.Tasks.Create(ctx, f.p, task.CreateInput{ID: id, Title: "title of " + id})
	if err != nil {
		t.Fatal(err)
	}
	if state == task.Recorded {
		return tk
	}
	if state == task.Waiting || state == task.Cancelled && assignee == "" {
		next := map[task.State]func() (task.Task, error){
			task.Waiting:   func() (task.Task, error) { return f.team.Tasks.Wait(ctx, f.p, id, tk.Version, "wait") },
			task.Cancelled: func() (task.Task, error) { return f.team.Tasks.Cancel(ctx, f.p, id, tk.Version, "cancel") },
		}[state]
		if tk, err = next(); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	a := task.Assignment{Assignee: assignee, Candidates: []string{assignee}, Excluded: []string{}, Basis: task.BasisRule, Reason: "fixture"}
	if tk, err = f.team.Tasks.Route(ctx, f.p, id, tk.Version, a); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		reach task.State
		do    func() (task.Task, error)
	}{
		{task.Running, func() (task.Task, error) { return f.team.Tasks.Start(ctx, f.p, id, tk.Version, "start") }},
		{task.NeedsReview, func() (task.Task, error) { return f.team.Tasks.SubmitForReview(ctx, f.p, id, tk.Version, "review") }},
		{task.InReview, func() (task.Task, error) { return f.team.Tasks.BeginReview(ctx, f.p, id, tk.Version, "begin") }},
		{task.Done, func() (task.Task, error) { return f.team.Tasks.Complete(ctx, f.p, id, tk.Version, "done") }},
	}
	order := map[task.State]int{task.Routed: 0, task.Running: 1, task.NeedsReview: 2, task.InReview: 3, task.Done: 4}
	switch state {
	case task.Blocked:
		if tk, err = f.team.Tasks.Block(ctx, f.p, id, tk.Version, "run failed: fixture"); err != nil {
			t.Fatal(err)
		}
	case task.Cancelled:
		if tk, err = f.team.Tasks.Cancel(ctx, f.p, id, tk.Version, "cancel"); err != nil {
			t.Fatal(err)
		}
	default:
		for _, s := range steps {
			if order[s.reach] > order[state] {
				break
			}
			if tk, err = s.do(); err != nil {
				t.Fatal(err)
			}
		}
	}
	return tk
}

func wantTeamErr(t *testing.T, err, want error) {
	t.Helper()
	if err != want { // identity: the page matches the exact fixed text
		t.Fatalf("error %v, want %v", err, want)
	}
}

func TestSuperTeamOffReportsNotReady(t *testing.T) {
	f := newTeamFixture(t, false)
	snap, err := f.a.GetSuperTeam()
	if err != nil || snap.Ready || len(snap.Bots) != 0 || len(snap.Counts) != len(task.States()) {
		t.Fatalf("snapshot %+v %v", snap, err)
	}
	for st, n := range snap.Counts {
		if n != 0 {
			t.Fatalf("count %s %d", st, n)
		}
	}
	if _, err = f.a.SubmitSuperTask("key-1", "fix the bug", "", ""); err != errTeamUnavailable {
		t.Fatalf("submit with the team off: %v", err)
	}
	// Nothing was written for the refused submission.
	if list, err := f.a.ListSuperTasks(nil, 0); err != nil || len(list) != 0 || list == nil {
		t.Fatalf("tasks %+v %v", list, err)
	}
}

// plainStore is the real store without one method of the team's contract, so
// the platform finds no team tables in it.
type plainStore struct{ *sqlitestore.Store }

func (plainStore) GetLinkByRun() {}

func TestSuperTeamMissingIsUnavailable(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(super.StateDirectoryEnv, filepath.Join(root, "super"))
	a := &app{}
	// A store that offers the run engine but no team tables.
	a.superWorkOrders.openStore = func(ctx context.Context, path string) (superWorkOrderStore, error) {
		real, err := sqlitestore.Open(ctx, path)
		if err != nil {
			return nil, err
		}
		return plainStore{real}, nil
	}
	t.Cleanup(a.superWorkOrders.close)
	_, err = a.GetSuperTeam()
	wantTeamErr(t, err, errTeamUnavailable)
	_, err = a.GetSuperAudit("", 10)
	wantTeamErr(t, err, errTeamUnavailable)
}

func TestSuperTeamClosedBridgeIsUnavailable(t *testing.T) {
	f := newTeamFixture(t, true)
	f.a.superWorkOrders.close()
	_, err := f.a.GetSuperTeam()
	wantTeamErr(t, err, errTeamUnavailable)
}

func TestSuperTeamBotsAndSnapshot(t *testing.T) {
	f := newTeamFixture(t, true)
	ctx := context.Background()
	coder := f.bot(t, "coder")
	if coder.Activity != botIdle || coder.Current != nil || !coder.Enabled || coder.Version != 1 || coder.Role != "worker" {
		t.Fatalf("new bot %+v", coder)
	}
	f.bot(t, "writer")
	f.bot(t, "tester")
	f.task(t, "t-running", "a", "coder", task.Running)
	f.task(t, "t-blocked", "b", "writer", task.Blocked)
	f.task(t, "t-routed", "c", "tester", task.Routed)
	f.task(t, "t-done", "d", "tester", task.Done)
	f.task(t, "t-clarify", "e", "", task.Recorded)
	if err := f.store.UpdateInput(ctx, f.p.Scope, taskflow.Input{TaskID: "t-clarify", Text: "e", Clarify: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.team.Memory.Propose(ctx, f.p, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "a note", TaskID: "t-done"}); err != nil {
		t.Fatal(err)
	}
	snap, err := f.a.GetSuperTeam()
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Ready || len(snap.Bots) != 3 || snap.Bots[0].Handle != "coder" {
		t.Fatalf("snapshot %+v", snap)
	}
	got := map[string]BotView{}
	for _, b := range snap.Bots {
		got[b.Handle] = b
	}
	if b := got["coder"]; b.Activity != botWorking || b.Current == nil || b.Current.TaskID != "t-running" || b.Current.State != "running" || b.Current.Title != "title of t-running" {
		t.Fatalf("coder %+v", b)
	}
	if b := got["writer"]; b.Activity != botBlocked || b.Current == nil || b.Current.TaskID != "t-blocked" {
		t.Fatalf("writer %+v", b)
	}
	if b := got["tester"]; b.Activity != botWaiting || b.Current == nil || b.Current.TaskID != "t-routed" {
		t.Fatalf("tester %+v", b)
	}
	wantCounts := map[string]int{"running": 1, "blocked": 1, "routed": 1, "done": 1, "recorded": 1}
	for _, st := range task.States() {
		if snap.Counts[string(st)] != wantCounts[string(st)] {
			t.Fatalf("counts %+v", snap.Counts)
		}
	}
	if snap.Inbox != (TeamInbox{MemoryCandidates: 1, Blocked: 1, Clarify: 1}) {
		t.Fatalf("inbox %+v", snap.Inbox)
	}

	// Edit and switch off.
	upd, err := f.a.UpdateSuperBot("coder", 1, BotInput{DisplayName: "Coder 2", Responsibility: "Fixes bugs.", ProfileID: "worker", Role: "worker"})
	if err != nil || upd.DisplayName != "Coder 2" || upd.Version != 2 || upd.Activity != botWorking || upd.Current == nil {
		t.Fatalf("update %+v %v", upd, err)
	}
	off, err := f.a.SetSuperBotEnabled("coder", 2, false)
	if err != nil || off.Enabled || off.Version != 3 {
		t.Fatalf("disable %+v %v", off, err)
	}
	if on, err := f.a.SetSuperBotEnabled("coder", 3, true); err != nil || !on.Enabled {
		t.Fatalf("enable %+v %v", on, err)
	}
	// Errors are the fixed texts.
	_, err = f.a.UpdateSuperBot("coder", 1, BotInput{DisplayName: "x", Responsibility: "y", ProfileID: "worker", Role: "worker"})
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.UpdateSuperBot("nobody", 1, BotInput{DisplayName: "x", Responsibility: "y", ProfileID: "worker", Role: "worker"})
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.SetSuperBotEnabled("nobody", 1, true)
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.CreateSuperBot(BotInput{Handle: "coder", DisplayName: "dup", Responsibility: "dup", ProfileID: "worker", Role: "worker"})
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.CreateSuperBot(BotInput{Handle: "Bad Handle", DisplayName: "x", Responsibility: "y", ProfileID: "worker", Role: "worker"})
	wantTeamErr(t, err, errTeamInvalid)
	_, err = f.a.CreateSuperBot(BotInput{Handle: "ghost", DisplayName: "x", Responsibility: "y", ProfileID: "missing-profile", Role: "worker"})
	wantTeamErr(t, err, errTeamInvalid)
	_, err = f.a.CreateSuperBot(BotInput{Handle: "ghost", DisplayName: "x", Responsibility: "y", ProfileID: "worker", Role: "boss"})
	wantTeamErr(t, err, errTeamInvalid)
}

func TestSuperTeamBotRosterCapacity(t *testing.T) {
	f := newTeamFixture(t, true)
	for i := 0; i < 32; i++ {
		f.bot(t, fmt.Sprintf("bot-%02d", i))
	}
	_, err := f.a.CreateSuperBot(BotInput{Handle: "one-too-many", DisplayName: "x", Responsibility: "y", ProfileID: "worker", Role: "worker"})
	wantTeamErr(t, err, errTeamCapacity)
}

func TestSuperTeamTasksListAndDetail(t *testing.T) {
	f := newTeamFixture(t, true)
	ctx := context.Background()
	f.bot(t, "coder")
	f.bot(t, "writer")
	long := strings.Repeat("界", 2000) // 6000 bytes
	for i, id := range []string{"t-1", "t-2", "t-3", "t-4"} {
		state := []task.State{task.Running, task.Blocked, task.Done, task.Recorded}[i]
		f.task(t, id, "text "+id, "coder", state)
		time.Sleep(3 * time.Millisecond)
	}
	f.task(t, "t-long", long, "coder", task.Routed)

	all, err := f.a.ListSuperTasks(nil, 0)
	if err != nil || len(all) != 5 || all[0].ID != "t-long" || all[4].ID != "t-1" {
		t.Fatalf("all %+v %v", all, err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].UpdatedAt > all[i-1].UpdatedAt {
			t.Fatalf("not newest first: %+v", all)
		}
	}
	if _, perr := time.Parse(time.RFC3339, all[0].UpdatedAt); perr != nil || all[0].State != "routed" || all[0].Assignee != "coder" {
		t.Fatalf("view %+v %v", all[0], perr)
	}
	if two, err := f.a.ListSuperTasks(nil, 2); err != nil || len(two) != 2 || two[0].ID != "t-long" || two[1].ID != "t-4" {
		t.Fatalf("limit 2: %+v %v", two, err)
	}
	if only, err := f.a.ListSuperTasks([]string{"blocked", "done"}, 10); err != nil || len(only) != 2 || only[0].ID != "t-3" || only[1].ID != "t-2" {
		t.Fatalf("filtered: %+v %v", only, err)
	}
	if none, err := f.a.ListSuperTasks([]string{"cancelled"}, 10); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("none: %+v %v", none, err)
	}
	if capped, err := f.a.ListSuperTasks(nil, 100000); err != nil || len(capped) != 5 {
		t.Fatalf("capped: %+v %v", capped, err)
	}
	_, err = f.a.ListSuperTasks([]string{"nonsense"}, 10)
	wantTeamErr(t, err, errTeamInvalid)

	// Detail: a long request is cut and flagged; collections are never null.
	d, err := f.a.GetSuperTask("t-long")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Text) > superTaskTextMax || !d.TextTruncated || !strings.HasPrefix(long, d.Text) || d.Text == "" || d.Clarify {
		t.Fatalf("text %d truncated=%v clarify=%v", len(d.Text), d.TextTruncated, d.Clarify)
	}
	if d.Task.ID != "t-long" || len(d.Assignments) != 1 || d.Assignments[0].Assignee != "coder" || d.Assignments[0].Basis != "rule" || len(d.Events) != 2 ||
		d.Artifacts == nil || d.HandoffsOut == nil || d.HandoffIn != nil {
		t.Fatalf("detail %+v", d)
	}
	if d.Events[0].To != "recorded" || d.Events[0].From != "" || d.Events[1].From != "recorded" || d.Events[1].To != "routed" || d.Events[1].Seq != 2 {
		t.Fatalf("events %+v", d.Events)
	}
	short, err := f.a.GetSuperTask("t-1")
	if err != nil || short.Text != "text t-1" || short.TextTruncated {
		t.Fatalf("short %+v %v", short, err)
	}
	if _, err = f.a.GetSuperTask("no-such-task"); err != errTeamUnknown {
		t.Fatalf("unknown: %v", err)
	}
	if _, err = f.a.GetSuperTask("bad id"); err != errTeamInvalid {
		t.Fatalf("invalid: %v", err)
	}

	// Clarify, artifacts and handoffs on both sides.
	if err = f.store.UpdateInput(ctx, f.p.Scope, taskflow.Input{TaskID: "t-4", Text: "text t-4", Clarify: true}); err != nil {
		t.Fatal(err)
	}
	if d, err = f.a.GetSuperTask("t-4"); err != nil || !d.Clarify {
		t.Fatalf("clarify %+v %v", d, err)
	}
	work := filepath.Join(f.root, "artifact-work")
	if err = os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work, "out.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	receipt := execution.WriteReceipt{Path: "out.txt", SHA256: hex.EncodeToString(sum[:]), Bytes: 5, AttemptID: "exec-1"}
	if _, err = f.team.Artifacts.Register(ctx, artifact.RegisterInput{Scope: f.p.Scope, TaskID: "t-1", Attempt: 1, Producer: "coder", WorkRoot: work, Receipt: receipt}); err != nil {
		t.Fatal(err)
	}
	if d, err = f.a.GetSuperTask("t-1"); err != nil || len(d.Artifacts) != 1 || d.Artifacts[0].Path != "out.txt" || d.Artifacts[0].Bytes != 5 || d.Artifacts[0].Version != 1 || d.Artifacts[0].Ref == "" {
		t.Fatalf("artifacts %+v %v", d.Artifacts, err)
	}
	h, err := f.team.Handoffs.Propose(ctx, f.p, handoff.Proposal{ParentTask: "t-1", From: "coder", To: "writer", Text: "please document", Refs: []string{}, Seq: 1})
	if err != nil || h.State != handoff.StateAccepted {
		t.Fatalf("handoff %+v %v", h, err)
	}
	f.task(t, h.ChildTask, "child request", "writer", task.Routed)
	parent, err := f.a.GetSuperTask("t-1")
	if err != nil || len(parent.HandoffsOut) != 1 || parent.HandoffsOut[0].To != "writer" || parent.HandoffsOut[0].Text != "please document" || parent.HandoffsOut[0].Refs == nil || parent.HandoffIn != nil {
		t.Fatalf("parent %+v %v", parent, err)
	}
	child, err := f.a.GetSuperTask(h.ChildTask)
	if err != nil || child.HandoffIn == nil || child.HandoffIn.ParentTask != "t-1" || child.HandoffIn.From != "coder" || child.HandoffIn.State != "accepted" {
		t.Fatalf("child %+v %v", child, err)
	}
}

func TestSuperTeamSubmit(t *testing.T) {
	f := newTeamFixture(t, true)
	f.bot(t, "coder")
	f.bot(t, "writer")
	// Free text with no rule hit: the task waits for a bot to be named.
	s, err := f.a.SubmitSuperTask("key-1", "tidy up the readme", "", "")
	if err != nil || !s.Clarify || s.UsedLLM || s.Task.State != "recorded" || s.Task.Title == "" || s.Task.ID == "" {
		t.Fatalf("submit %+v %v", s, err)
	}
	again, err := f.a.SubmitSuperTask("key-1", "tidy up the readme", "", "")
	if err != nil || again.Task.ID != s.Task.ID || !again.Clarify {
		t.Fatalf("replay %+v %v", again, err)
	}
	if list, _ := f.a.ListSuperTasks(nil, 0); len(list) != 1 {
		t.Fatalf("replay made %d tasks", len(list))
	}
	if other, err := f.a.SubmitSuperTask("key-2", "tidy up the readme", "", ""); err != nil || other.Task.ID == s.Task.ID {
		t.Fatalf("other key %+v %v", other, err)
	}
	d, err := f.a.GetSuperTask(s.Task.ID)
	if err != nil || !d.Clarify || d.Text != "tidy up the readme" {
		t.Fatalf("detail %+v %v", d, err)
	}
	// A skill expands around the text; it needs to exist and be enabled.
	pr, err := f.a.CreateSuperPrompt(PromptInput{Name: "polish", Kind: "skill", Body: "Polish this carefully."})
	if err != nil {
		t.Fatal(err)
	}
	sk, err := f.a.SubmitSuperTask("key-3", "the intro", "", "polish")
	if err != nil || !sk.Clarify {
		t.Fatalf("skill %+v %v", sk, err)
	}
	if d, err = f.a.GetSuperTask(sk.Task.ID); err != nil || !strings.HasPrefix(d.Text, "Polish this carefully.") || !strings.HasSuffix(d.Text, "the intro") {
		t.Fatalf("skill text %q %v", d.Text, err)
	}
	if _, err = f.a.SetSuperPromptEnabled(pr.ID, pr.Version, false); err != nil {
		t.Fatal(err)
	}
	_, err = f.a.SubmitSuperTask("key-4", "the intro", "", "polish")
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.SubmitSuperTask("key-5", "the intro", "", "no-such-skill")
	wantTeamErr(t, err, errTeamUnknown)
	// Bad requests.
	for name, call := range map[string]func() error{
		"key with a space": func() error { _, e := f.a.SubmitSuperTask("bad key", "text", "", ""); return e },
		"empty key":        func() error { _, e := f.a.SubmitSuperTask("", "text", "", ""); return e },
		"empty text":       func() error { _, e := f.a.SubmitSuperTask("key-6", "", "", ""); return e },
		"bad handle":       func() error { _, e := f.a.SubmitSuperTask("key-7", "text", "Bad Handle", ""); return e },
		"oversize text": func() error {
			_, e := f.a.SubmitSuperTask("key-8", strings.Repeat("x", taskflow.MaxTextBytes+1), "", "")
			return e
		},
	} {
		if err := call(); err != errTeamInvalid {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestSuperTeamCancelAndUnblock(t *testing.T) {
	f := newTeamFixture(t, true)
	f.bot(t, "coder")
	f.bot(t, "writer")
	blocked := f.task(t, "t-blocked", "fix the bug", "coder", task.Blocked)
	// Stale version, unknown task, a task that is not blocked.
	_, err := f.a.UnblockSuperTask("t-blocked", blocked.Version+1)
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.UnblockSuperTask("nope", 1)
	wantTeamErr(t, err, errTeamUnknown)
	running := f.task(t, "t-running", "x", "coder", task.Running)
	_, err = f.a.UnblockSuperTask("t-running", running.Version)
	wantTeamErr(t, err, errTeamConflict)

	// "fix the bug" hits the keyword rule for coder, who is eligible: the
	// dispatch ran again on the stored text and the task is routed.
	out, err := f.a.UnblockSuperTask("t-blocked", blocked.Version)
	if err != nil || out.State != "routed" || out.Assignee != "coder" || out.Version != blocked.Version+1 || out.Attempt != blocked.Attempt+1 {
		t.Fatalf("unblock %+v %v", out, err)
	}
	d, err := f.a.GetSuperTask("t-blocked")
	if err != nil || len(d.Assignments) != 2 || d.Assignments[1].Basis != "rule" || d.Events[len(d.Events)-1].To != "routed" {
		t.Fatalf("detail %+v %v", d, err)
	}

	// A task whose only candidate failed it has nobody to go to.
	f2 := newTeamFixture(t, true)
	f2.bot(t, "coder")
	running2 := f2.task(t, "t-solo", "anything", "coder", task.Running)
	solo, err := f2.team.Tasks.Block(context.Background(), f2.p, "t-solo", running2.Version, "run failed: fixture")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f2.a.UnblockSuperTask("t-solo", solo.Version)
	wantTeamErr(t, err, errTeamNoBot)
	if cur, _ := f2.a.GetSuperTask("t-solo"); cur.Task.State != "blocked" || cur.Task.Version != solo.Version {
		t.Fatalf("moved %+v", cur.Task)
	}

	// Cancel.
	_, err = f.a.CancelSuperTask("t-running", running.Version+5)
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.CancelSuperTask("t-running", 0)
	wantTeamErr(t, err, errTeamInvalid)
	c, err := f.a.CancelSuperTask("t-running", running.Version)
	if err != nil || c.State != "cancelled" || c.Version != running.Version+1 {
		t.Fatalf("cancel %+v %v", c, err)
	}
	_, err = f.a.CancelSuperTask("t-running", c.Version)
	wantTeamErr(t, err, errTeamConflict) // already finished
	_, err = f.a.CancelSuperTask("nope", 1)
	wantTeamErr(t, err, errTeamUnknown)
}

func TestSuperTeamPrompts(t *testing.T) {
	f := newTeamFixture(t, true)
	f.bot(t, "coder")
	skill, err := f.a.CreateSuperPrompt(PromptInput{Name: "polish", Kind: "skill", Body: "Polish."})
	if err != nil || skill.Kind != "skill" || !skill.Enabled || skill.Version != 1 || skill.ID == "" || skill.LastSlot != "" {
		t.Fatalf("skill %+v %v", skill, err)
	}
	routine, err := f.a.CreateSuperPrompt(PromptInput{Name: "daily-check", Kind: "routine", BotHandle: "coder", Body: "Check the build.", Schedule: "0 9 * * *"})
	if err != nil || routine.BotHandle != "coder" || routine.Schedule != "0 9 * * *" {
		t.Fatalf("routine %+v %v", routine, err)
	}
	list, err := f.a.ListSuperPrompts()
	if err != nil || len(list) != 2 || list[0].Name != "daily-check" || list[1].Name != "polish" {
		t.Fatalf("list %+v %v", list, err)
	}
	upd, err := f.a.UpdateSuperPrompt(skill.ID, 1, PromptInput{Body: "Polish more.", BotHandle: "coder"})
	if err != nil || upd.Body != "Polish more." || upd.BotHandle != "coder" || upd.Version != 2 || upd.Name != "polish" {
		t.Fatalf("update %+v %v", upd, err)
	}
	off, err := f.a.SetSuperPromptEnabled(skill.ID, 2, false)
	if err != nil || off.Enabled {
		t.Fatalf("disable %+v %v", off, err)
	}
	if list, _ = f.a.ListSuperPrompts(); len(list) != 2 {
		t.Fatalf("disabled prompts must still be listed: %+v", list)
	}
	// The editor needs the whole body, up to the platform's limit.
	big := strings.Repeat("a", prompt8K)
	if v, err := f.a.UpdateSuperPrompt(skill.ID, 3, PromptInput{Body: big}); err != nil || v.Body != big {
		t.Fatalf("big body %d %v", len(v.Body), err)
	}
	_, err = f.a.UpdateSuperPrompt(skill.ID, 1, PromptInput{Body: "stale"})
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.UpdateSuperPrompt("nope", 1, PromptInput{Body: "x"})
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.SetSuperPromptEnabled("nope", 1, true)
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.CreateSuperPrompt(PromptInput{Name: "polish", Kind: "skill", Body: "dup"})
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.CreateSuperPrompt(PromptInput{Name: "bad-cron", Kind: "routine", BotHandle: "coder", Body: "x", Schedule: "not a cron"})
	wantTeamErr(t, err, errTeamInvalid)
	_, err = f.a.CreateSuperPrompt(PromptInput{Name: "no-bot", Kind: "routine", BotHandle: "ghost", Body: "x", Schedule: "0 9 * * *"})
	if err == nil {
		t.Fatal("routine for an unknown bot accepted")
	}
	_, err = f.a.CreateSuperPrompt(PromptInput{Name: "Bad Name", Kind: "skill", Body: "x"})
	wantTeamErr(t, err, errTeamInvalid)
}

// prompt8K is the longest prompt body the platform accepts.
const prompt8K = 8 * 1024

func TestSuperTeamMemories(t *testing.T) {
	f := newTeamFixture(t, true)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, _, err := f.team.Memory.Propose(ctx, f.p, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: fmt.Sprintf("note %d", i), TaskID: "t-src"}); err != nil {
			t.Fatal(err)
		}
	}
	cand, err := f.a.ListSuperMemories("")
	if err != nil || len(cand) != 3 || cand[0].State != "candidate" || cand[0].Source != "t-src" || cand[0].Layer != "global" || cand[0].Version != 1 {
		t.Fatalf("candidates %+v %v", cand, err)
	}
	ok, err := f.a.ApproveSuperMemory(cand[0].ID, cand[0].Version)
	if err != nil || ok.State != "active" || ok.Version != 2 {
		t.Fatalf("approve %+v %v", ok, err)
	}
	rej, err := f.a.RejectSuperMemory(cand[1].ID, cand[1].Version)
	if err != nil || rej.State != "rejected" {
		t.Fatalf("reject %+v %v", rej, err)
	}
	arch, err := f.a.ArchiveSuperMemory(ok.ID, ok.Version)
	if err != nil || arch.State != "archived" {
		t.Fatalf("archive %+v %v", arch, err)
	}
	for state, want := range map[string]int{"candidate": 1, "active": 0, "rejected": 1, "archived": 1} {
		if list, err := f.a.ListSuperMemories(state); err != nil || len(list) != want || list == nil {
			t.Fatalf("%s: %+v %v", state, list, err)
		}
	}
	_, err = f.a.ListSuperMemories("everything")
	wantTeamErr(t, err, errTeamInvalid)
	_, err = f.a.ApproveSuperMemory(cand[2].ID, 99)
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.ApproveSuperMemory(cand[1].ID, rej.Version) // rejected stays rejected
	wantTeamErr(t, err, errTeamConflict)
	_, err = f.a.RejectSuperMemory("mem-nope", 1)
	wantTeamErr(t, err, errTeamUnknown)
	_, err = f.a.ArchiveSuperMemory("bad id", 1)
	wantTeamErr(t, err, errTeamInvalid)

	added, err := f.a.AddSuperMemory(MemoryInput{Layer: "bot", Key: "coder", Text: "  prefers   tabs ", Active: true})
	if err != nil || added.State != "active" || added.Text != "prefers tabs" || added.Key != "coder" || added.Source != "" {
		t.Fatalf("add %+v %v", added, err)
	}
	_, err = f.a.AddSuperMemory(MemoryInput{Layer: "planet", Text: "x"})
	wantTeamErr(t, err, errTeamInvalid)
	_, err = f.a.AddSuperMemory(MemoryInput{Layer: "global", Text: strings.Repeat("x", botmemory.MaxTextBytes+1)})
	wantTeamErr(t, err, errTeamInvalid)
}

func TestSuperTeamMemoryCapacity(t *testing.T) {
	f := newTeamFixture(t, true)
	for i := 0; i < botmemory.MaxCandidatesPerScope; i++ {
		if _, err := f.a.AddSuperMemory(MemoryInput{Layer: "global", Text: fmt.Sprintf("note %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.a.AddSuperMemory(MemoryInput{Layer: "global", Text: "one too many"})
	wantTeamErr(t, err, errTeamCapacity)
}

func TestSuperTeamAuditTimeline(t *testing.T) {
	f := newTeamFixture(t, true)
	f.bot(t, "coder")
	for i := 0; i < 4; i++ {
		f.task(t, fmt.Sprintf("t-%d", i), "x", "coder", task.Running)
	}
	if _, err := f.a.AddSuperMemory(MemoryInput{Layer: "global", Text: "remember this"}); err != nil {
		t.Fatal(err)
	}
	var all []AuditItemView
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 50 {
			t.Fatal("paging does not end")
		}
		page, err := f.a.GetSuperAudit(cursor, 5)
		if err != nil || page.Items == nil || len(page.Items) == 0 || len(page.Items) > 5 {
			t.Fatalf("page %+v %v", page, err)
		}
		all = append(all, page.Items...)
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	// 4 tasks x (recorded, routed, running) events + 4 assignments + 1 memory.
	if len(all) != 17 {
		t.Fatalf("%d items: %+v", len(all), all)
	}
	kinds := map[string]int{}
	for i, it := range all {
		kinds[it.Kind]++
		if _, err := time.Parse(time.RFC3339, it.At); err != nil {
			t.Fatalf("item %d time %q", i, it.At)
		}
		if i > 0 && it.At > all[i-1].At {
			t.Fatalf("item %d is newer than its predecessor", i)
		}
	}
	if kinds["task_event"] != 12 || kinds["assignment"] != 4 || kinds["memory"] != 1 {
		t.Fatalf("kinds %v", kinds)
	}
	first, err := f.a.GetSuperAudit("", 0)
	if err != nil || len(first.Items) != 17 || first.Next != "" {
		t.Fatalf("default page %d next %q %v", len(first.Items), first.Next, err)
	}
	_, err = f.a.GetSuperAudit("not-a-cursor", 10)
	wantTeamErr(t, err, errTeamInvalid)
}

func TestSafeSuperTeamErrorHidesUnderlyingText(t *testing.T) {
	secret := errors.New(`sqlite: no such table at /var/state/super.db`)
	for _, c := range []struct {
		in   error
		want error
	}{
		{control.ErrNotFound, errTeamUnknown},
		{artifact.ErrNotFound, errTeamUnknown},
		{control.ErrConflict, errTeamConflict},
		{control.ErrCapacity, errTeamCapacity},
		{control.ErrInvalid, errTeamInvalid},
		{workorder.ErrInvalidInput, errTeamInvalid},
		{platform.ErrNoEligibleBot, errTeamNoBot},
		{control.ErrUnavailable, errTeamUnavailable},
		{workorder.ErrUnavailable, errTeamUnavailable},
		{control.ErrDenied, control.ErrDenied},
		{control.ErrResourceBusy, control.ErrResourceBusy},
		{context.DeadlineExceeded, context.DeadlineExceeded},
		{context.Canceled, context.Canceled},
		{secret, errTeamUnavailable},
		{fmt.Errorf("%w: %v", control.ErrConflict, secret), errTeamConflict},
		{fmt.Errorf("wrapped: %w", fmt.Errorf("%s: %w", secret, control.ErrNotFound)), errTeamUnknown},
	} {
		if got := superTeamError(c.in); got != c.want {
			t.Fatalf("%v -> %v, want %v", c.in, got, c.want)
		}
	}
	if superTeamError(nil) != nil {
		t.Fatal("nil became an error")
	}
	// The bridge's own mapper keeps the team texts instead of flattening them.
	for _, e := range []error{errTeamUnknown, errTeamConflict, errTeamCapacity, errTeamInvalid, errTeamNoBot, errTeamUnavailable} {
		if got, _, ok := safeSuperPlatformError(e); !ok || got != e {
			t.Fatalf("bridge mapped %v to %v", e, got)
		}
	}
}

// TestSuperTeamViewsAreSnakeCase walks every exported view type: each JSON name
// is lowercase snake_case and every time is a string.
func TestSuperTeamViewsAreSnakeCase(t *testing.T) {
	name := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		if rt == reflect.TypeOf(time.Time{}) {
			t.Fatalf("a time.Time crosses into the webview")
		}
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag == "" || !name.MatchString(tag) {
				t.Fatalf("%s.%s has json name %q", rt.Name(), f.Name, tag)
			}
			walk(f.Type)
		}
	}
	for _, v := range []any{TeamSnapshot{}, BotView{}, BotInput{}, TaskView{}, TaskDetail{}, TaskSubmission{}, PromptView{}, PromptInput{}, MemoryView{}, MemoryInput{}, AuditPageView{}} {
		walk(reflect.TypeOf(v))
	}
	if len(seen) < 15 {
		t.Fatalf("walked %d types", len(seen))
	}
}
