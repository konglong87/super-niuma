package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/platform"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

// Team errors are fixed texts the page matches on. Nothing from the storage,
// the model or the filesystem ever reaches the webview: every failure of a team
// method is one of these, one of the existing platform texts (authority denied,
// workspace occupied) or a deadline/cancellation of the request.
var (
	errTeamUnknown     = errors.New("Super team item not found")
	errTeamConflict    = errors.New("Super team revision conflict")
	errTeamCapacity    = errors.New("Super team capacity exhausted")
	errTeamInvalid     = errors.New("invalid Super team request")
	errTeamUnavailable = errors.New("Super team unavailable")
	errTeamNoBot       = errors.New("Super team has no eligible bot")
)

// safeSuperTeamError maps any error a team method meets to its fixed text and a
// log code. Unrecognized errors are "unavailable". ok is false only for nil.
func safeSuperTeamError(err error) (error, string, bool) {
	if err == nil {
		return nil, "", false
	}
	for _, v := range []struct {
		match []error
		safe  error
		code  string
	}{
		{[]error{errTeamUnknown, control.ErrNotFound, artifact.ErrNotFound, workorder.ErrNotFound}, errTeamUnknown, "team_not_found"},
		{[]error{errTeamConflict, control.ErrConflict, workorder.ErrIdempotencyConflict}, errTeamConflict, "team_conflict"},
		{[]error{errTeamCapacity, control.ErrCapacity}, errTeamCapacity, "team_capacity"},
		{[]error{errTeamInvalid, control.ErrInvalid, artifact.ErrInvalid, workorder.ErrInvalidInput}, errTeamInvalid, "team_invalid"},
		{[]error{errTeamNoBot, platform.ErrNoEligibleBot}, errTeamNoBot, "team_no_bot"},
		{[]error{errTeamUnavailable, control.ErrUnavailable, artifact.ErrUnavailable, workorder.ErrUnavailable}, errTeamUnavailable, "team_unavailable"},
		{[]error{control.ErrDenied}, control.ErrDenied, "authority_denied"},
		{[]error{control.ErrResourceBusy}, control.ErrResourceBusy, "workspace_busy"},
		{[]error{context.Canceled}, context.Canceled, "request_cancelled"},
		{[]error{context.DeadlineExceeded}, context.DeadlineExceeded, "deadline_exceeded"},
	} {
		for _, m := range v.match {
			if errors.Is(err, m) {
				return v.safe, v.code, true
			}
		}
	}
	return errTeamUnavailable, "team_unavailable", true
}

func superTeamError(err error) error {
	safe, _, _ := safeSuperTeamError(err)
	return safe
}

// callSuperTeam runs fn on the local principal's team through the shared Super
// bridge: one request at a time, ten seconds including the wait, errors
// reduced to the fixed texts. A platform without a team is "unavailable".
func (a *app) callSuperTeam(action string, fn func(ctx context.Context, team *platform.Team, p control.Principal) error) error {
	err := a.callSuperPlatform("team."+action, func(ctx context.Context, s *platform.Service, _ *workorder.Service) error {
		team := s.Team()
		if team == nil {
			return errTeamUnavailable
		}
		return superTeamError(fn(ctx, team, localSuperPrincipal()))
	})
	return superTeamError(err)
}

// openSuperStates are the states in which a task can still belong to a bot.
var openSuperStates = []task.State{task.Routed, task.Running, task.NeedsReview, task.InReview, task.Blocked}

// botTasks loads what deriveBotActivity needs.
func botTasks(ctx context.Context, team *platform.Team, p control.Principal) ([]task.Task, error) {
	return team.RecentTasks(ctx, p, task.MaxListTasks, openSuperStates...)
}

// superTaskID derives the task id from a request key, so submitting the same key
// again resumes the same task.
func superTaskID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "desktop-" + hex.EncodeToString(sum[:])[:40]
}

func (a *app) GetSuperTeam() (out TeamSnapshot, err error) {
	err = a.callSuperTeam("snapshot", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		bots, e := team.Bots.List(ctx, p, true)
		if e != nil {
			return e
		}
		tasks, e := botTasks(ctx, team, p)
		if e != nil {
			return e
		}
		stats, e := team.TaskStats(ctx, p)
		if e != nil {
			return e
		}
		candidates, e := team.Memory.List(ctx, p, botmemory.StateCandidate)
		if e != nil {
			return e
		}
		ready, e := team.Ready(ctx, p)
		if e != nil {
			return e
		}
		out = TeamSnapshot{Ready: ready, Bots: make([]BotView, len(bots)), Counts: map[string]int{}}
		for i, b := range bots {
			out.Bots[i] = botView(b, tasks)
		}
		for _, st := range task.States() {
			out.Counts[string(st)] = stats.ByState[st]
		}
		out.Inbox = TeamInbox{MemoryCandidates: len(candidates), Blocked: stats.ByState[task.Blocked], Clarify: stats.Clarify}
		return nil
	})
	return
}

func (a *app) CreateSuperBot(in BotInput) (out BotView, err error) {
	err = a.callSuperTeam("bot.create", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		b, e := team.Bots.Create(ctx, p, bot.CreateInput{Handle: in.Handle, DisplayName: in.DisplayName, Responsibility: in.Responsibility, ProfileID: in.ProfileID, Role: bot.Role(in.Role)})
		out = botView(b, nil)
		return e
	})
	return
}

func (a *app) UpdateSuperBot(handle string, version uint64, in BotInput) (out BotView, err error) {
	err = a.callSuperTeam("bot.update", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		b, e := team.Bots.Update(ctx, p, handle, version, bot.UpdateInput{DisplayName: in.DisplayName, Responsibility: in.Responsibility, ProfileID: in.ProfileID, Role: bot.Role(in.Role)})
		if e != nil {
			return e
		}
		out, e = botViewOf(ctx, team, p, b)
		return e
	})
	return
}

func (a *app) SetSuperBotEnabled(handle string, version uint64, enabled bool) (out BotView, err error) {
	err = a.callSuperTeam("bot.enable", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		b, e := team.Bots.SetEnabled(ctx, p, handle, version, enabled)
		if e != nil {
			return e
		}
		out, e = botViewOf(ctx, team, p, b)
		return e
	})
	return
}

func botViewOf(ctx context.Context, team *platform.Team, p control.Principal, b bot.Bot) (BotView, error) {
	tasks, err := botTasks(ctx, team, p)
	return botView(b, tasks), err
}

// ListSuperTasks lists tasks in any of the named states (all when none is
// named), most recently updated first. limit defaults to 100 and is at most 500.
func (a *app) ListSuperTasks(states []string, limit int) (out []TaskView, err error) {
	err = a.callSuperTeam("task.list", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		want := make([]task.State, len(states))
		for i, s := range states {
			want[i] = task.State(s)
			if !task.ValidState(want[i]) {
				return control.ErrInvalid
			}
		}
		switch {
		case limit < 1:
			limit = 100
		case limit > task.MaxListTasks:
			limit = task.MaxListTasks
		}
		list, e := team.RecentTasks(ctx, p, limit, want...)
		out = taskViews(list)
		return e
	})
	return
}

func (a *app) GetSuperTask(id string) (out TaskDetail, err error) {
	err = a.callSuperTeam("task.get", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		t, e := team.Tasks.Get(ctx, p, id)
		if e != nil {
			return e
		}
		in, e := team.TaskInput(ctx, p, id)
		if e != nil && !errors.Is(e, control.ErrNotFound) {
			return e
		}
		assignments, e := team.Tasks.Assignments(ctx, p, id)
		if e != nil {
			return e
		}
		events, e := team.Tasks.Events(ctx, p, id)
		if e != nil {
			return e
		}
		var artifacts []artifact.Artifact
		if team.Artifacts != nil {
			if artifacts, e = team.Artifacts.List(ctx, p.Scope, id); e != nil {
				return e
			}
		}
		outgoing, e := team.Handoffs.ByParent(ctx, p, id)
		if e != nil {
			return e
		}
		out = TaskDetail{Task: taskView(t), Text: clipText(in.Text, superTaskTextMax), TextTruncated: len(in.Text) > superTaskTextMax,
			Assignments: assignmentViews(assignments), Events: eventViews(events), Artifacts: artifactViews(artifacts), HandoffsOut: handoffViews(outgoing),
			Clarify: t.State == task.Recorded && in.Clarify}
		incoming, e := team.Handoffs.ByChild(ctx, p, id)
		switch {
		case e == nil:
			v := handoffView(incoming)
			out.HandoffIn = &v
		case !errors.Is(e, control.ErrNotFound):
			return e
		}
		return nil
	})
	return
}

// SubmitSuperTask records a task and starts it. key makes the call idempotent:
// the same key with the same request resumes the same task. handle, when not
// empty, names the bot; skill, when not empty, expands that skill around text.
func (a *app) SubmitSuperTask(key, text, handle, skill string) (out TaskSubmission, err error) {
	err = a.callSuperTeam("task.submit", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		if !control.ValidID(key) {
			return control.ErrInvalid
		}
		var s platform.Submission
		var e error
		if skill == "" {
			s, e = team.Submit(ctx, p, superTaskID(key), text, handle)
		} else {
			s, e = team.SubmitSkill(ctx, p, superTaskID(key), skill, text, handle)
		}
		if e != nil {
			return e
		}
		out = TaskSubmission{Task: taskView(s.Task), Clarify: s.Clarify, UsedLLM: s.UsedLLM}
		return nil
	})
	return
}

func (a *app) CancelSuperTask(id string, version uint64) (out TaskView, err error) {
	err = a.callSuperTeam("task.cancel", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		t, e := team.Tasks.Cancel(ctx, p, id, version, "cancelled by "+p.Owner)
		out = taskView(t)
		return e
	})
	return
}

// UnblockSuperTask dispatches a blocked task again, without the bots that
// failed it, and releases it.
func (a *app) UnblockSuperTask(id string, version uint64) (out TaskView, err error) {
	err = a.callSuperTeam("task.unblock", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		t, e := team.UnblockTask(ctx, p, id, version)
		out = taskView(t)
		return e
	})
	return
}

func (a *app) ListSuperPrompts() (out []PromptView, err error) {
	err = a.callSuperTeam("prompt.list", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		list, e := team.Prompts.List(ctx, p, true)
		out = make([]PromptView, len(list))
		for i, pr := range list {
			out[i] = promptView(pr)
		}
		return e
	})
	return
}

func (a *app) CreateSuperPrompt(in PromptInput) (out PromptView, err error) {
	err = a.callSuperTeam("prompt.create", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		pr, e := team.Prompts.Create(ctx, p, prompt.CreateInput{Name: in.Name, Kind: prompt.Kind(in.Kind), BotHandle: in.BotHandle, Body: in.Body, Schedule: in.Schedule})
		out = promptView(pr)
		return e
	})
	return
}

func (a *app) UpdateSuperPrompt(id string, version uint64, in PromptInput) (out PromptView, err error) {
	err = a.callSuperTeam("prompt.update", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		pr, e := team.Prompts.Update(ctx, p, id, version, prompt.UpdateInput{BotHandle: in.BotHandle, Body: in.Body, Schedule: in.Schedule})
		out = promptView(pr)
		return e
	})
	return
}

func (a *app) SetSuperPromptEnabled(id string, version uint64, enabled bool) (out PromptView, err error) {
	err = a.callSuperTeam("prompt.enable", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		pr, e := team.Prompts.SetEnabled(ctx, p, id, version, enabled)
		out = promptView(pr)
		return e
	})
	return
}

// ListSuperMemories lists the notes in one state, oldest first: candidate (the
// default when state is empty), active, rejected or archived.
func (a *app) ListSuperMemories(state string) (out []MemoryView, err error) {
	err = a.callSuperTeam("memory.list", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		st := botmemory.State(state)
		if state == "" {
			st = botmemory.StateCandidate
		}
		if !botmemory.ValidState(st) {
			return control.ErrInvalid
		}
		list, e := team.Memory.List(ctx, p, st)
		out = make([]MemoryView, len(list))
		for i, m := range list {
			out[i] = memoryView(m)
		}
		return e
	})
	return
}

func (a *app) AddSuperMemory(in MemoryInput) (out MemoryView, err error) {
	err = a.callSuperTeam("memory.add", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		m, _, e := team.Memory.Add(ctx, p, botmemory.AddInput{Layer: botmemory.Layer(in.Layer), Key: in.Key, Text: in.Text, Active: in.Active})
		out = memoryView(m)
		return e
	})
	return
}

func (a *app) ApproveSuperMemory(id string, version uint64) (out MemoryView, err error) {
	return a.moveSuperMemory("memory.approve", id, version, (*botmemory.Service).Approve)
}

func (a *app) RejectSuperMemory(id string, version uint64) (out MemoryView, err error) {
	return a.moveSuperMemory("memory.reject", id, version, (*botmemory.Service).Reject)
}

func (a *app) ArchiveSuperMemory(id string, version uint64) (out MemoryView, err error) {
	return a.moveSuperMemory("memory.archive", id, version, (*botmemory.Service).Archive)
}

func (a *app) moveSuperMemory(action, id string, version uint64, move func(*botmemory.Service, context.Context, control.Principal, string, uint64) (botmemory.Entry, error)) (out MemoryView, err error) {
	err = a.callSuperTeam(action, func(ctx context.Context, team *platform.Team, p control.Principal) error {
		m, e := move(team.Memory, ctx, p, id, version)
		out = memoryView(m)
		return e
	})
	return
}

// GetSuperAudit returns one page of the audit timeline, newest first: task
// events, routing decisions, handoffs and memory changes. before is the Next of
// the previous page (empty for the first); limit defaults to 50 and is at most 100.
func (a *app) GetSuperAudit(before string, limit int) (out AuditPageView, err error) {
	err = a.callSuperTeam("audit", func(ctx context.Context, team *platform.Team, p control.Principal) error {
		page, e := team.Audit(ctx, p, before, limit)
		out = auditPageView(page)
		return e
	})
	return
}
