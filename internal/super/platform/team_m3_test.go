package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/httpapi"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/router"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// m3Team is a team with four workers and no reviewer, so a worker's delivery
// completes the task. Tasks name their worker with @handle.
func m3Team(t *testing.T, clock func() time.Time) *teamHarness {
	t.Helper()
	h := newTeamHarnessAt(t, &TeamConfig{Rules: []TeamRule{{Handle: "coder", Keywords: []string{"bug"}}}, Timezone: "Asia/Shanghai"}, clock)
	for _, handle := range []string{"coder", "writer", "tester", "ops"} {
		h.addBot(t, handle, bot.RoleWorker, "Works as the "+handle+" of the team.")
	}
	return h
}

// proposalLog collects what a hook's proposals answered.
type proposalLog struct {
	mu   sync.Mutex
	errs []error
}

func (l *proposalLog) add(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

func (l *proposalLog) all() []error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]error(nil), l.errs...)
}

// objectiveWith returns the worker objectives that contain marker.
func (h *teamHarness) objectiveWith(marker string) []string {
	h.exec.mu.Lock()
	defer h.exec.mu.Unlock()
	var out []string
	for _, o := range h.exec.workerObj {
		if strings.Contains(o, marker) {
			out = append(out, o)
		}
	}
	return out
}

func (h *teamHarness) memories(t *testing.T, state botmemory.State) []botmemory.Entry {
	t.Helper()
	list, err := h.svc.team.Memory.List(context.Background(), h.p, state)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestM3MemoryProposalsReachTheNextTaskOnlyAfterReview(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	log := &proposalLog{}
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		if !strings.Contains(r.Objective, "learn-things") {
			return
		}
		for _, m := range []execution.MemoryProposal{
			{Layer: "global", Text: "Answer in short sentences."},
			{Layer: "bot", Text: "Run gofmt before handing work over."},
			{Layer: "chat", Text: "This room writes dates in UTC."},
			{Layer: "user", Text: "Likes numbered lists."},
		} {
			log.add(r.Proposals.ProposeMemory(ctx, r.Scope, r.RunID, m))
		}
	}
	d := h.say(t, "mem-1", "@coder learn-things")
	h.waitState(t, d.TaskID, task.Done)
	for _, err := range log.all() {
		if err != nil {
			t.Fatalf("proposal refused: %v", err)
		}
	}

	// All four wait as candidates, keyed by the layer's owner, sourced from the task.
	cands := h.memories(t, botmemory.StateCandidate)
	if len(cands) != 4 {
		t.Fatalf("candidates %+v", cands)
	}
	keys := map[botmemory.Layer]string{}
	for _, c := range cands {
		keys[c.Layer] = c.Key
		if c.Source != d.TaskID || c.State != botmemory.StateCandidate {
			t.Fatalf("candidate %+v", c)
		}
	}
	if keys[botmemory.LayerGlobal] != "" || keys[botmemory.LayerBot] != "coder" || keys[botmemory.LayerChat] != "room" || keys[botmemory.LayerUser] != "alice" {
		t.Fatalf("keys %+v", keys)
	}

	// A candidate is not a memory: the next task's objective has no section.
	d2 := h.say(t, "mem-2", "@coder an ordinary task")
	h.waitState(t, d2.TaskID, task.Done)
	if obj := h.objectiveWith("an ordinary task")[0]; strings.Contains(obj, "已审核的记忆") || strings.Contains(obj, "short sentences") {
		t.Fatalf("unreviewed memory leaked into %q", obj)
	}

	// A person approves three and rejects one.
	for _, c := range cands {
		var err error
		if c.Layer == botmemory.LayerUser {
			_, err = h.svc.team.Memory.Reject(ctx, h.p, c.ID, c.Version)
		} else {
			_, err = h.svc.team.Memory.Approve(ctx, h.p, c.ID, c.Version)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	d3 := h.say(t, "mem-3", "@coder the third task")
	h.waitState(t, d3.TaskID, task.Done)
	obj := h.objectiveWith("the third task")[0]
	for _, want := range []string{"已审核的记忆", "[global] Answer in short sentences.", "[bot] Run gofmt before handing work over.", "[chat] This room writes dates in UTC."} {
		if !strings.Contains(obj, want) {
			t.Fatalf("objective lacks %q:\n%s", want, obj)
		}
	}
	if strings.Contains(obj, "numbered lists") {
		t.Fatal("a rejected memory was recalled")
	}
	if strings.Index(obj, "the third task") > strings.Index(obj, "已审核的记忆") {
		t.Fatal("the memory section belongs after the task text")
	}

	// The text a worker attempt was shown is kept: memories archived or added
	// afterwards do not change what a replayed start would build.
	stored, ok, err := h.store.GetRecall(ctx, teamScope, d3.TaskID, 1)
	if err != nil || !ok || !strings.Contains(stored, "Answer in short sentences.") {
		t.Fatalf("stored recall %q %v %v", stored, ok, err)
	}
	for _, e := range h.memories(t, botmemory.StateActive) {
		if _, err := h.svc.team.Memory.Archive(ctx, h.p, e.ID, e.Version); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := h.svc.team.Memory.Add(ctx, h.p, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "A brand new rule.", Active: true}); err != nil {
		t.Fatal(err)
	}
	again, err := h.svc.team.Recall(ctx, h.p, d3.TaskID, 1, "coder", taskflow.Origin{Chat: "room", User: "alice"})
	if err != nil || again != stored {
		t.Fatalf("a replayed recall changed: %q vs %q (%v)", again, stored, err)
	}
	// A new attempt (or task) sees the memories as they are now.
	next, err := h.svc.team.Recall(ctx, h.p, d3.TaskID, 2, "coder", taskflow.Origin{Chat: "room", User: "alice"})
	if err != nil || strings.Contains(next, "short sentences") || !strings.Contains(next, "A brand new rule.") {
		t.Fatalf("next attempt %q %v", next, err)
	}
}

func TestM3MemoryProposalNeedsTheOriginItKeysOn(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	log := &proposalLog{}
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		if strings.Contains(r.Objective, "no-origin") {
			for _, layer := range []string{"chat", "user", "global", "bot"} {
				log.add(r.Proposals.ProposeMemory(ctx, r.Scope, r.RunID, execution.MemoryProposal{Layer: layer, Text: "Fact for " + layer + "."}))
			}
		}
	}
	// A task submitted without a chat or a person behind it (the HTTP path).
	res, err := h.svc.team.Submit(ctx, h.p, "http-origin-less", "@coder no-origin", "")
	if err != nil {
		t.Fatal(err)
	}
	h.waitState(t, res.Task.ID, task.Done)
	errs := log.all()
	if len(errs) != 4 || !errors.Is(errs[0], control.ErrInvalid) || !errors.Is(errs[1], control.ErrInvalid) || errs[2] != nil || errs[3] != nil {
		t.Fatalf("answers %v", errs)
	}
	if got := h.memories(t, botmemory.StateCandidate); len(got) != 2 {
		t.Fatalf("candidates %+v", got)
	}
}

func TestM3ProposalLimitIsPerRun(t *testing.T) {
	h := m3Team(t, nil)
	memory, hand := &proposalLog{}, &proposalLog{}
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		if !strings.Contains(r.Objective, "chatty-run") {
			return
		}
		for i := 0; i < 7; i++ {
			memory.add(r.Proposals.ProposeMemory(ctx, r.Scope, r.RunID, execution.MemoryProposal{Layer: "global", Text: "Distinct fact number " + string(rune('a'+i)) + "."}))
		}
		for i := 0; i < 7; i++ {
			hand.add(r.Proposals.ProposeHandoff(ctx, r.Scope, r.RunID, execution.HandoffProposal{Handle: "writer", Text: "follow-up-" + string(rune('a'+i))}))
		}
	}
	d := h.say(t, "chatty", "@coder chatty-run")
	h.waitState(t, d.TaskID, task.Done)
	for name, l := range map[string]*proposalLog{"memory": memory, "handoff": hand} {
		errs := l.all()
		if len(errs) != 7 {
			t.Fatalf("%s: %d answers", name, len(errs))
		}
		for i, err := range errs {
			if i < execution.MaxProposalsPerKind && err != nil {
				t.Fatalf("%s %d refused: %v", name, i, err)
			}
			if i >= execution.MaxProposalsPerKind && !errors.Is(err, control.ErrCapacity) {
				t.Fatalf("%s %d: %v, want the limit", name, i, err)
			}
		}
	}
	if got := h.memories(t, botmemory.StateCandidate); len(got) != execution.MaxProposalsPerKind {
		t.Fatalf("candidates %d", len(got))
	}
	list, err := h.svc.team.Handoffs.ByParent(context.Background(), h.p, d.TaskID)
	if err != nil || len(list) != execution.MaxProposalsPerKind {
		t.Fatalf("handoffs %d %v", len(list), err)
	}
}

func TestM3ReviewerProposalsAreRefused(t *testing.T) {
	h := m3Team(t, nil)
	h.addBot(t, "checker", bot.RoleReviewer, "Reviews finished work.")
	memory, hand := &proposalLog{}, &proposalLog{}
	h.exec.reviewHook = func(ctx context.Context, r execution.Request) {
		memory.add(r.Proposals.ProposeMemory(ctx, r.Scope, r.RunID, execution.MemoryProposal{Layer: "global", Text: "A reviewer's idea."}))
		hand.add(r.Proposals.ProposeHandoff(ctx, r.Scope, r.RunID, execution.HandoffProposal{Handle: "writer", Text: "reviewer follow-up"}))
	}
	d := h.say(t, "rev", "@coder reviewed work")
	h.waitState(t, d.TaskID, task.Done)
	if m, p := memory.all(), hand.all(); len(m) != 1 || !errors.Is(m[0], control.ErrDenied) || len(p) != 1 || !errors.Is(p[0], control.ErrDenied) {
		t.Fatalf("answers %v %v", m, p)
	}
	if got := h.memories(t, botmemory.StateCandidate); len(got) != 0 {
		t.Fatalf("candidates %+v", got)
	}
	if list, err := h.svc.team.Handoffs.ByParent(context.Background(), h.p, d.TaskID); err != nil || len(list) != 0 {
		t.Fatalf("handoffs %+v %v", list, err)
	}
	// A Run no task owns is refused too.
	if err := h.svc.team.ProposeMemory(context.Background(), teamScope, "run-nobody", execution.MemoryProposal{Layer: "global", Text: "x"}); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown run: %v", err)
	}
}

func TestM3AcceptedHandoffRunsTheChildWithTheFiles(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	a := h.say(t, "files", "@coder produce-files")
	h.waitState(t, a.TaskID, task.Done)
	arts, err := h.svc.team.Artifacts.List(ctx, teamScope, a.TaskID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("artifacts %+v %v", arts, err)
	}
	ref := arts[0].Ref.String()

	log := &proposalLog{}
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		if strings.Contains(r.Objective, "pass-it-on") {
			// Twice: a job retried by the engine makes the same proposal again.
			for i := 0; i < 2; i++ {
				log.add(r.Proposals.ProposeHandoff(ctx, r.Scope, r.RunID, execution.HandoffProposal{Handle: "writer", Text: "continue from the attached file", Refs: []string{ref}}))
			}
		}
	}
	b := h.say(t, "parent", "@coder pass-it-on")
	h.waitState(t, b.TaskID, task.Done)
	if errs := log.all(); len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("answers %v", errs)
	}

	list, err := h.svc.team.Handoffs.ByParent(ctx, h.p, b.TaskID)
	if err != nil || len(list) != 1 {
		t.Fatalf("handoffs %+v %v", list, err)
	}
	rec := list[0]
	if rec.State != handoff.StateAccepted || rec.From != "coder" || rec.To != "writer" || rec.Seq != 1 || rec.ChildTask != handoff.ChildTaskID(b.TaskID, 1) || len(rec.Refs) != 1 || rec.Refs[0] != ref {
		t.Fatalf("record %+v", rec)
	}
	child := h.waitState(t, rec.ChildTask, task.Done)
	as := h.assignments(t, child.ID)
	if len(as) != 1 || as[0].Assignee != "writer" || as[0].Basis != task.BasisExplicit {
		t.Fatalf("child assignment %+v", as)
	}
	if h.exec.classified() != 0 {
		t.Fatal("a handoff must not ask a model who takes the task")
	}
	// The child's Run was given the file by reference and could read it.
	h.exec.mu.Lock()
	var seen *seenRequest
	for i := range h.exec.seen {
		if strings.Contains(h.exec.seen[i].objective, "continue from the attached file") {
			seen = &h.exec.seen[i]
		}
	}
	h.exec.mu.Unlock()
	if seen == nil || len(seen.grants) != 1 || seen.grants[0].Ref != ref || seen.readErr != nil || seen.read[ref] != resultText || seen.scope != teamScope {
		t.Fatalf("child request %+v", seen)
	}
	if !strings.Contains(seen.objective, "ref "+ref+" path "+resultFile) || !strings.Contains(seen.objective, execution.ToolArtifactRead) {
		t.Fatalf("child objective %q", seen.objective)
	}
	// The child keeps the chat and person of its parent, and can be found from either side.
	in, err := h.store.GetInput(ctx, teamScope, child.ID)
	if err != nil || in.Origin != (taskflow.Origin{Chat: "room", User: "alice"}) || in.Handle != "writer" {
		t.Fatalf("child input %+v %v", in, err)
	}
	if byChild, err := h.svc.team.Handoffs.ByChild(ctx, h.p, child.ID); err != nil || byChild.ID != rec.ID {
		t.Fatalf("by child %+v %v", byChild, err)
	}
	// The same proposal made twice was recorded once.
	if list, _ = h.svc.team.Handoffs.ByParent(ctx, h.p, b.TaskID); len(list) != 1 {
		t.Fatalf("duplicate proposal recorded: %+v", list)
	}
	// Once the task is over, its Run can no longer propose anything.
	if err := h.svc.team.ProposeMemory(ctx, teamScope, mustRunOf(t, h, b.TaskID), execution.MemoryProposal{Layer: "global", Text: "Too late."}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("proposal after the task finished: %v", err)
	}
}

func mustRunOf(t *testing.T, h *teamHarness, taskID string) string {
	t.Helper()
	links, err := h.store.Links(context.Background(), teamScope, taskID)
	if err != nil || len(links) == 0 {
		t.Fatalf("links %v %v", links, err)
	}
	return links[0].RunID
}

func TestM3OutOfBoundsHandoffsAreRefusedAndKept(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	log := &proposalLog{}
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		propose := func(handle, text string) {
			log.add(r.Proposals.ProposeHandoff(ctx, r.Scope, r.RunID, execution.HandoffProposal{Handle: handle, Text: text}))
		}
		switch {
		case strings.Contains(r.Objective, "root-step"):
			propose("coder", "hand it to myself") // self
			propose("writer", "step-two")
		case strings.Contains(r.Objective, "step-two"):
			propose("coder", "back to the start") // the root's bot again
			propose("tester", "step-three")
		case strings.Contains(r.Objective, "step-three"):
			propose("ops", "step-four") // a third hop
		}
	}
	root := h.say(t, "chain", "@coder root-step")
	h.waitState(t, root.TaskID, task.Done)

	child := func(parent string, accepted bool) handoff.Handoff {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			list, err := h.svc.team.Handoffs.ByParent(ctx, h.p, parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) == 2 {
				for _, rec := range list {
					if (rec.State == handoff.StateAccepted) == accepted {
						return rec
					}
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("handoffs of %s: %+v", parent, list)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// Each hop: one proposal over the line, kept with its reason, no task; one fine.
	selfRec := child(root.TaskID, false)
	if selfRec.Reason != handoff.ReasonSelfHandoff || selfRec.To != "coder" {
		t.Fatalf("self handoff %+v", selfRec)
	}
	two := child(root.TaskID, true)
	h.waitState(t, two.ChildTask, task.Done)
	cycle := child(two.ChildTask, false)
	if cycle.Reason != handoff.ReasonCycle {
		t.Fatalf("cycle %+v", cycle)
	}
	three := child(two.ChildTask, true)
	h.waitState(t, three.ChildTask, task.Done)
	deep := func() handoff.Handoff {
		deadline := time.Now().Add(10 * time.Second)
		for {
			list, err := h.svc.team.Handoffs.ByParent(ctx, h.p, three.ChildTask)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) == 1 {
				return list[0]
			}
			if time.Now().After(deadline) {
				t.Fatal("no handoff from the third task")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if deep.State != handoff.StateRejected || deep.Reason != handoff.ReasonDepthExceeded || deep.Depth != 3 {
		t.Fatalf("deep handoff %+v", deep)
	}
	for _, rec := range []handoff.Handoff{selfRec, cycle, deep} {
		if _, err := h.svc.team.Tasks.Get(ctx, h.p, rec.ChildTask); !errors.Is(err, control.ErrNotFound) {
			t.Fatalf("a refused handoff made a task: %+v %v", rec, err)
		}
	}
	for _, err := range log.all() {
		if err != nil {
			t.Fatalf("a refused handoff is still a recorded proposal, got %v", err)
		}
	}
}

func TestM3HandoffChildMissingAfterACrashIsCreatedByTheRepairPass(t *testing.T) {
	h := m3Team(t, nil)
	ctx := context.Background()
	d := h.say(t, "crash", "@coder parent-work")
	h.waitState(t, d.TaskID, task.Done)
	// The handoff was recorded and the process stopped before its task existed.
	rec, err := h.svc.team.Handoffs.Propose(ctx, h.p, handoff.Proposal{ParentTask: d.TaskID, From: "coder", To: "writer", Text: "orphaned follow-up", Refs: []string{}, Seq: 1})
	if err != nil || rec.State != handoff.StateAccepted {
		t.Fatalf("%+v %v", rec, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := h.svc.team.Tasks.Get(ctx, h.p, rec.ChildTask); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the repair pass never created the child task")
		}
		time.Sleep(10 * time.Millisecond)
	}
	child := h.waitState(t, rec.ChildTask, task.Done)
	in, err := h.store.GetInput(ctx, teamScope, child.ID)
	if err != nil || in.Text != "orphaned follow-up" || in.Handle != "writer" || in.Origin != (taskflow.Origin{Chat: "room", User: "alice"}) {
		t.Fatalf("child input %+v %v", in, err)
	}
}

// fakeClock is a settable clock the team and the test share.
type fakeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = t
}

func shanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// settleLoop lets the background loops make several passes.
func settleLoop() { time.Sleep(300 * time.Millisecond) }

func (h *teamHarness) allTasks(t *testing.T) []task.Task {
	t.Helper()
	list, err := h.svc.team.Tasks.ListByState(context.Background(), h.p, task.MaxListTasks, task.States()...)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func newRoutine(t *testing.T, h *teamHarness, schedule string) prompt.Prompt {
	t.Helper()
	pr, err := h.svc.team.Prompts.Create(context.Background(), h.p, prompt.CreateInput{Name: "daily-check", Kind: prompt.KindRoutine, BotHandle: "coder", Body: "run the daily check", Schedule: schedule})
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func TestM3RoutineFiresOncePerSlotAndSurvivesARestart(t *testing.T) {
	loc := shanghai(t)
	clock := &fakeClock{at: time.Date(2026, 12, 2, 9, 0, 0, 0, loc)}
	h := m3Team(t, clock.now)
	ctx := context.Background()
	pr := newRoutine(t, h, "30 9 * * *")

	// Before the slot nothing happens.
	settleLoop()
	if got := h.allTasks(t); len(got) != 0 {
		t.Fatalf("tasks before the slot: %+v", got)
	}

	// 09:31 in Shanghai is 01:31 UTC: the 09:30 slot is due, read in the team's zone.
	clock.set(time.Date(2026, 12, 2, 9, 31, 0, 0, loc))
	deadline := time.Now().Add(10 * time.Second)
	for len(h.allTasks(t)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the routine did not fire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	first := h.allTasks(t)[0]
	slot := time.Date(2026, 12, 2, 9, 30, 0, 0, loc)
	if first.ID != routineTaskID(pr.ID, slot) {
		t.Fatalf("task %s is not the slot's task", first.ID)
	}
	h.waitState(t, first.ID, task.Done)
	as := h.assignments(t, first.ID)
	if len(as) != 1 || as[0].Assignee != "coder" || as[0].Basis != task.BasisExplicit {
		t.Fatalf("assignment %+v", as)
	}
	if objs := h.objectiveWith("run the daily check"); len(objs) != 1 {
		t.Fatalf("worker ran %d times", len(objs))
	}
	got, err := h.svc.team.Prompts.Get(ctx, h.p, pr.ID)
	if err != nil || !got.LastSlot.Equal(slot) {
		t.Fatalf("last slot %v %v", got.LastSlot, err)
	}

	// More passes and then a restart: still one task, one run.
	settleLoop()
	h.boot(t)
	settleLoop()
	if tasks := h.allTasks(t); len(tasks) != 1 || len(h.objectiveWith("run the daily check")) != 1 {
		t.Fatalf("tasks %d, runs %d after the restart", len(tasks), len(h.objectiveWith("run the daily check")))
	}

	// The next day's slot is a new task.
	clock.set(time.Date(2026, 12, 3, 9, 45, 0, 0, loc))
	deadline = time.Now().Add(10 * time.Second)
	for len(h.allTasks(t)) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the next day's slot did not fire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	settleLoop()
	if tasks := h.allTasks(t); len(tasks) != 2 || tasks[0].ID == tasks[1].ID {
		t.Fatalf("tasks %+v", tasks)
	}
}

func TestM3RoutineSubmittedButNotMarkedIsMarkedNotRepeated(t *testing.T) {
	loc := shanghai(t)
	clock := &fakeClock{at: time.Date(2026, 12, 2, 9, 0, 0, 0, loc)}
	h := m3Team(t, clock.now)
	ctx := context.Background()
	pr := newRoutine(t, h, "30 9 * * *")
	slot := time.Date(2026, 12, 2, 9, 30, 0, 0, loc)

	// The task of the slot exists, but the slot was never marked: the state a
	// process stopping between the two steps leaves behind.
	id := routineTaskID(pr.ID, slot)
	if _, err := h.svc.team.Flow.Submit(ctx, h.p, taskflow.SubmitInput{ID: id, Text: pr.Body, Handle: pr.BotHandle}); err != nil {
		t.Fatal(err)
	}
	clock.set(time.Date(2026, 12, 2, 9, 31, 0, 0, loc))
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := h.svc.team.Prompts.Get(ctx, h.p, pr.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.LastSlot.Equal(slot) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slot was never marked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.waitState(t, id, task.Done)
	settleLoop()
	if tasks := h.allTasks(t); len(tasks) != 1 || len(h.objectiveWith("run the daily check")) != 1 {
		t.Fatalf("tasks %d, runs %d", len(h.allTasks(t)), len(h.objectiveWith("run the daily check")))
	}
}

func TestM3DisabledRoutineAndTeamOffDoNotFire(t *testing.T) {
	loc := shanghai(t)
	clock := &fakeClock{at: time.Date(2026, 12, 2, 9, 0, 0, 0, loc)}
	h := m3Team(t, clock.now)
	ctx := context.Background()
	pr := newRoutine(t, h, "30 9 * * *")
	if _, err := h.svc.team.Prompts.SetEnabled(ctx, h.p, pr.ID, pr.Version, false); err != nil {
		t.Fatal(err)
	}
	clock.set(time.Date(2026, 12, 2, 9, 31, 0, 0, loc))
	settleLoop()
	if got := h.allTasks(t); len(got) != 0 {
		t.Fatalf("a disabled routine fired: %+v", got)
	}
}

func TestM3SkillCommandSubmitsWithoutAskingAModel(t *testing.T) {
	h := newTeamHarness(t, &TeamConfig{Rules: []TeamRule{{Handle: "coder", Keywords: []string{"bug"}}}, Classifier: &TeamClassifier{Model: "fixture-classifier"}})
	for _, handle := range []string{"coder", "writer"} {
		h.addBot(t, handle, bot.RoleWorker, "Works as the "+handle+".")
	}
	h.exec.pick = "coder"
	ctx := context.Background()
	if _, err := h.svc.team.Prompts.Create(ctx, h.p, prompt.CreateInput{Name: "weekly-report", Kind: prompt.KindSkill, BotHandle: "writer", Body: "Write the weekly report. Keep it short."}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.team.Prompts.Create(ctx, h.p, prompt.CreateInput{Name: "plain-skill", Kind: prompt.KindSkill, Body: "Be careful."}); err != nil {
		t.Fatal(err)
	}

	d1 := h.say(t, "skill-1", "/skill weekly-report summarize the sprint")
	d := d1
	if d.Action != router.ActionTask || d.Code != router.CodeAccepted || d.UsedLLM || d.TaskID == "" {
		t.Fatalf("decision %+v", d)
	}
	h.waitState(t, d.TaskID, task.Done)
	as := h.assignments(t, d.TaskID)
	if len(as) != 1 || as[0].Assignee != "writer" || as[0].Basis != task.BasisExplicit {
		t.Fatalf("assignment %+v", as)
	}
	objs := h.objectiveWith("summarize the sprint")
	if len(objs) != 1 || !strings.Contains(objs[0], "Write the weekly report. Keep it short."+prompt.ExpandSeparator+"summarize the sprint") {
		t.Fatalf("objective %q", objs)
	}
	if h.exec.classified() != 0 {
		t.Fatal("a skill bound to a bot must not ask a model")
	}
	in, err := h.store.GetInput(ctx, teamScope, d.TaskID)
	if err != nil || in.Origin != (taskflow.Origin{Chat: "room", User: "alice"}) || in.Handle != "writer" {
		t.Fatalf("input %+v %v", in, err)
	}

	// A skill without a bot is dispatched like any task: rules first.
	d = h.say(t, "skill-2", "/skill plain-skill fix the bug")
	h.waitState(t, d.TaskID, task.Done)
	if as = h.assignments(t, d.TaskID); len(as) != 1 || as[0].Assignee != "coder" || as[0].Basis != task.BasisRule {
		t.Fatalf("unbound skill assignment %+v", as)
	}

	// A redelivered message is the same task.
	if again := h.say(t, "skill-1", "/skill weekly-report summarize the sprint"); again.TaskID != d1.TaskID {
		t.Fatalf("replay %+v, want task %s", again, d1.TaskID)
	}

	// Unknown, disabled and malformed skill commands start nothing.
	pr, _ := h.svc.team.Prompts.GetByName(ctx, h.p, "plain-skill")
	if _, err := h.svc.team.Prompts.SetEnabled(ctx, h.p, pr.ID, pr.Version, false); err != nil {
		t.Fatal(err)
	}
	before := len(h.allTasks(t))
	for _, text := range []string{"/skill no-such-skill hello", "/skill plain-skill hello", "/skill weekly-report"} {
		d, err := h.router.Handle(ctx, router.Envelope{Provider: control.ProviderWebhook, Account: "hook", EventID: "event-" + text, MessageID: "m-" + text, Chat: "room", Sender: "alice", Text: text, Authenticated: true, ThreadKnown: true})
		if err == nil || d.TaskID != "" {
			t.Fatalf("%q: %+v %v", text, d, err)
		}
	}
	if len(h.allTasks(t)) != before {
		t.Fatal("a refused skill command created a task")
	}
}

// apiDo sends one request through the real HTTP handler over the team.
func (h *teamHarness) apiDo(t *testing.T, method, path, body, key string) *httptest.ResponseRecorder {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	api := httpapi.NewHandler(httpapi.Config{Service: workorder.NewService(h.store, logger), AllowedHost: artifactHost, Logger: logger, Team: h.svc.team.API()})
	r := httptest.NewRequest(method, "http://"+artifactHost+path, strings.NewReader(body))
	r.Header.Set(httpapi.RequestHeader, httpapi.RequestHeaderValue)
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(httpapi.IdempotencyHeader, key)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	return w
}

func TestM3HTTPSkillAndMemoryReviewEndToEnd(t *testing.T) {
	h := m3Team(t, nil)
	base := "/api/super/v1/scopes/" + teamScope
	ctx := context.Background()

	// Create a skill, submit a task that uses it, and the worker gets the expanded text.
	w := h.apiDo(t, http.MethodPost, base+"/prompts", `{"name":"triage","kind":"skill","bot_handle":"tester","body":"Triage the report below."}`, "k-skill")
	if w.Code != http.StatusCreated {
		t.Fatalf("create skill %d %s", w.Code, w.Body)
	}
	w = h.apiDo(t, http.MethodPost, base+"/tasks", `{"skill":"triage","text":"login fails on step two"}`, "k-task")
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body)
	}
	var sub httpapi.Submission
	if err := json.Unmarshal(w.Body.Bytes(), &sub); err != nil || sub.Clarify || sub.UsedLLM {
		t.Fatalf("submission %s %v", w.Body, err)
	}
	h.waitState(t, sub.Task.ID, task.Done)
	if as := h.assignments(t, sub.Task.ID); len(as) != 1 || as[0].Assignee != "tester" || as[0].Basis != task.BasisExplicit {
		t.Fatalf("assignment %+v", as)
	}
	if objs := h.objectiveWith("login fails on step two"); len(objs) != 1 || !strings.Contains(objs[0], "Triage the report below."+prompt.ExpandSeparator+"login fails on step two") {
		t.Fatalf("objective %q", objs)
	}
	// An HTTP task has no chat or person: it cannot key a chat or user memory.
	if in, err := h.store.GetInput(ctx, teamScope, sub.Task.ID); err != nil || in.Origin != (taskflow.Origin{}) {
		t.Fatalf("input %+v %v", in, err)
	}
	if w = h.apiDo(t, http.MethodPost, base+"/tasks", `{"skill":"no-such-skill","text":"x"}`, "k-task-2"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown skill %d %s", w.Code, w.Body)
	}

	// A bot proposes a memory, a person approves it over HTTP, the next task is reminded of it.
	h.exec.workerHook = func(ctx context.Context, r execution.Request) {
		if strings.Contains(r.Objective, "teach-me") {
			_ = r.Proposals.ProposeMemory(ctx, r.Scope, r.RunID, execution.MemoryProposal{Layer: "bot", Text: "Reproduce before fixing."})
		}
	}
	d := h.say(t, "teach", "@tester teach-me")
	h.waitState(t, d.TaskID, task.Done)
	w = h.apiDo(t, http.MethodGet, base+"/memories", "", "")
	var cands struct{ Items []botmemory.Entry }
	if err := json.Unmarshal(w.Body.Bytes(), &cands); err != nil || len(cands.Items) != 1 || cands.Items[0].Key != "tester" || cands.Items[0].Source != d.TaskID {
		t.Fatalf("candidates %s %v", w.Body, err)
	}
	e := cands.Items[0]
	if w = h.apiDo(t, http.MethodPost, base+"/memories/"+e.ID+"/approve", `{"version":`+strconv.FormatUint(e.Version, 10)+`}`, "k-approve"); w.Code != http.StatusOK {
		t.Fatalf("approve %d %s", w.Code, w.Body)
	}
	next := h.say(t, "after", "@tester after the review")
	h.waitState(t, next.TaskID, task.Done)
	if obj := h.objectiveWith("after the review")[0]; !strings.Contains(obj, "[bot] Reproduce before fixing.") {
		t.Fatalf("objective %q", obj)
	}
	// Another bot is not reminded of a bot-layer memory that belongs to tester.
	other := h.say(t, "other", "@writer something else")
	h.waitState(t, other.TaskID, task.Done)
	if obj := h.objectiveWith("something else")[0]; strings.Contains(obj, "Reproduce before fixing.") {
		t.Fatalf("a bot memory crossed to another bot: %q", obj)
	}
}
