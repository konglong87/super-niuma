package main

import (
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/platform"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// The team view types are what crosses into the webview. Fields are snake_case,
// times are RFC3339 (UTC) strings, and free text a task or a bot wrote is cut
// here so a large record never reaches the page.

const (
	// superTaskTextMax bounds the task text the detail view carries.
	superTaskTextMax = 2 * 1024
	// superHandoffTextMax bounds a handoff's text.
	superHandoffTextMax = 2 * 1024
	// superAuditDetailMax bounds an audit item's detail.
	superAuditDetailMax = 1000
)

// clipText cuts s to at most max bytes without splitting a character.
func clipText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// rfc3339 formats t in UTC with millisecond precision, which is all the store keeps.
func rfc3339(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

// Bot activity, derived from the tasks a bot holds.
const (
	botIdle    = "idle"
	botWorking = "working"
	botWaiting = "waiting"
	botBlocked = "blocked"
)

// BotCurrent is the unfinished task a bot most recently touched.
type BotCurrent struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	State  string `json:"state"`
}

// BotView is a roster entry with what the bot is doing now.
type BotView struct {
	Handle         string      `json:"handle"`
	DisplayName    string      `json:"display_name"`
	Responsibility string      `json:"responsibility"`
	ProfileID      string      `json:"profile_id"`
	Role           string      `json:"role"`
	Enabled        bool        `json:"enabled"`
	Version        uint64      `json:"version"`
	CreatedAt      string      `json:"created_at"`
	UpdatedAt      string      `json:"updated_at"`
	Current        *BotCurrent `json:"current"`
	Activity       string      `json:"activity"`
}

// deriveBotActivity looks at the tasks assigned to handle that are not finished
// (done and cancelled ones are ignored; so is every task of another bot).
// A running or in-review task means the bot is working; else a routed or
// needs-review one means it waits; else a blocked one means it is blocked;
// else it is idle. current is the most recently updated unfinished task, the
// one with the greater ID when two share a time, and nil when there is none.
func deriveBotActivity(handle string, tasks []task.Task) (string, *BotCurrent) {
	var working, waiting, blocked bool
	var latest *task.Task
	for i := range tasks {
		t := &tasks[i]
		if t.Assignee != handle || task.IsTerminal(t.State) {
			continue
		}
		switch t.State {
		case task.Running, task.InReview:
			working = true
		case task.Routed, task.NeedsReview:
			waiting = true
		case task.Blocked:
			blocked = true
		}
		if latest == nil || t.UpdatedAt.After(latest.UpdatedAt) || (t.UpdatedAt.Equal(latest.UpdatedAt) && t.ID > latest.ID) {
			latest = t
		}
	}
	var current *BotCurrent
	if latest != nil {
		current = &BotCurrent{TaskID: latest.ID, Title: latest.Title, State: string(latest.State)}
	}
	switch {
	case working:
		return botWorking, current
	case waiting:
		return botWaiting, current
	case blocked:
		return botBlocked, current
	}
	return botIdle, current
}

func botView(b bot.Bot, tasks []task.Task) BotView {
	activity, current := deriveBotActivity(b.Handle, tasks)
	return BotView{Handle: b.Handle, DisplayName: b.DisplayName, Responsibility: clipText(b.Responsibility, bot.MaxResponsibilityBytes), ProfileID: b.ProfileID,
		Role: string(b.Role), Enabled: b.Enabled, Version: b.Version, CreatedAt: rfc3339(b.CreatedAt), UpdatedAt: rfc3339(b.UpdatedAt),
		Current: current, Activity: activity}
}

// BotInput is what a bot is created or edited with. An edit ignores Handle, the
// key, which never changes.
type BotInput struct {
	Handle         string `json:"handle"`
	DisplayName    string `json:"display_name"`
	Responsibility string `json:"responsibility"`
	ProfileID      string `json:"profile_id"`
	Role           string `json:"role"`
}

// TaskView is a task's header.
type TaskView struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Version      uint64 `json:"version"`
	Attempt      int    `json:"attempt"`
	Failures     int    `json:"failures"`
	ReviewCycles int    `json:"review_cycles"`
	Assignee     string `json:"assignee"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

func taskView(t task.Task) TaskView {
	return TaskView{ID: t.ID, Title: t.Title, State: string(t.State), Version: t.Version, Attempt: t.Attempt, Failures: t.Failures,
		ReviewCycles: t.ReviewCycles, Assignee: t.Assignee, CreatedAt: rfc3339(t.CreatedAt), UpdatedAt: rfc3339(t.UpdatedAt)}
}

func taskViews(list []task.Task) []TaskView {
	out := make([]TaskView, len(list))
	for i, t := range list {
		out[i] = taskView(t)
	}
	return out
}

// AssignmentView records why a task went to a bot in one attempt.
type AssignmentView struct {
	TaskID     string   `json:"task_id"`
	Attempt    int      `json:"attempt"`
	Assignee   string   `json:"assignee"`
	Candidates []string `json:"candidates"`
	Excluded   []string `json:"excluded"`
	Basis      string   `json:"basis"`
	Model      string   `json:"model"`
	Reason     string   `json:"reason"`
	DecidedAt  string   `json:"decided_at"`
}

func assignmentViews(list []task.Assignment) []AssignmentView {
	out := make([]AssignmentView, len(list))
	for i, a := range list {
		out[i] = AssignmentView{TaskID: a.TaskID, Attempt: a.Attempt, Assignee: a.Assignee, Candidates: nonNil(a.Candidates), Excluded: nonNil(a.Excluded),
			Basis: string(a.Basis), Model: a.Model, Reason: clipText(a.Reason, task.MaxReasonBytes), DecidedAt: rfc3339(a.DecidedAt)}
	}
	return out
}

// EventView is one transition of a task.
type EventView struct {
	TaskID  string `json:"task_id"`
	Seq     uint64 `json:"seq"`
	From    string `json:"from"`
	To      string `json:"to"`
	Attempt int    `json:"attempt"`
	Actor   string `json:"actor"`
	Reason  string `json:"reason"`
	At      string `json:"at"`
}

func eventViews(list []task.Event) []EventView {
	out := make([]EventView, len(list))
	for i, e := range list {
		out[i] = EventView{TaskID: e.TaskID, Seq: e.Seq, From: string(e.From), To: string(e.To), Attempt: e.Attempt, Actor: e.Actor,
			Reason: clipText(e.Reason, task.MaxReasonBytes), At: rfc3339(e.At)}
	}
	return out
}

// ArtifactView is the newest version of one file a task produced.
type ArtifactView struct {
	ID        string `json:"id"`
	Version   uint64 `json:"version"`
	Ref       string `json:"ref"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Attempt   int    `json:"attempt"`
	Producer  string `json:"producer"`
	Bytes     int64  `json:"bytes"`
	CreatedAt string `json:"created_at"`
}

func artifactViews(list []artifact.Artifact) []ArtifactView {
	out := make([]ArtifactView, len(list))
	for i, a := range list {
		out[i] = ArtifactView{ID: a.Ref.ID, Version: a.Ref.Version, Ref: a.Ref.String(), Path: a.Path, SHA256: a.Ref.SHA256, Attempt: a.Attempt,
			Producer: a.Producer, Bytes: a.Bytes, CreatedAt: rfc3339(time.UnixMilli(a.CreatedAtMS))}
	}
	return out
}

// HandoffView is one handoff a bot proposed.
type HandoffView struct {
	ID         string   `json:"id"`
	ParentTask string   `json:"parent_task"`
	ChildTask  string   `json:"child_task"`
	Seq        int      `json:"seq"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Text       string   `json:"text"`
	Refs       []string `json:"refs"`
	State      string   `json:"state"`
	Reason     string   `json:"reason"`
	Depth      int      `json:"depth"`
	CreatedAt  string   `json:"created_at"`
}

func handoffView(h handoff.Handoff) HandoffView {
	return HandoffView{ID: h.ID, ParentTask: h.ParentTask, ChildTask: h.ChildTask, Seq: h.Seq, From: h.From, To: h.To,
		Text: clipText(h.Text, superHandoffTextMax), Refs: nonNil(h.Refs), State: string(h.State), Reason: string(h.Reason), Depth: h.Depth, CreatedAt: rfc3339(h.CreatedAt)}
}

func handoffViews(list []handoff.Handoff) []HandoffView {
	out := make([]HandoffView, len(list))
	for i, h := range list {
		out[i] = handoffView(h)
	}
	return out
}

// TaskDetail is everything the task page shows. Text is the request as the
// requester wrote it, cut to 2 KiB; TextTruncated says it was cut, in which case
// it must not be submitted again as the whole request. Clarify marks a task that
// waits for the requester to name a bot.
type TaskDetail struct {
	Task          TaskView         `json:"task"`
	Text          string           `json:"text"`
	TextTruncated bool             `json:"text_truncated"`
	Assignments   []AssignmentView `json:"assignments"`
	Events        []EventView      `json:"events"`
	Artifacts     []ArtifactView   `json:"artifacts"`
	HandoffsOut   []HandoffView    `json:"handoffs_out"`
	HandoffIn     *HandoffView     `json:"handoff_in"`
	Clarify       bool             `json:"clarify"`
}

// TaskSubmission is a submitted task after the platform drove it as far as it
// could. Clarify means no bot could be chosen: submit the same key again with a
// handle.
type TaskSubmission struct {
	Task    TaskView `json:"task"`
	Clarify bool     `json:"clarify"`
	UsedLLM bool     `json:"used_llm"`
}

// PromptView is a skill or routine.
type PromptView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	BotHandle string `json:"bot_handle"`
	Body      string `json:"body"`
	Schedule  string `json:"schedule"`
	Enabled   bool   `json:"enabled"`
	Version   uint64 `json:"version"`
	LastSlot  string `json:"last_slot"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// promptView keeps the whole body: it is bounded (8 KiB) and the editor needs
// all of it, since saving a cut text would destroy the rest.
func promptView(p prompt.Prompt) PromptView {
	v := PromptView{ID: p.ID, Name: p.Name, Kind: string(p.Kind), BotHandle: p.BotHandle, Body: p.Body, Schedule: p.Schedule,
		Enabled: p.Enabled, Version: p.Version, CreatedAt: rfc3339(p.CreatedAt), UpdatedAt: rfc3339(p.UpdatedAt)}
	if !p.LastSlot.IsZero() {
		v.LastSlot = rfc3339(p.LastSlot)
	}
	return v
}

// PromptInput is what a skill or routine is created or edited with. An edit
// changes only BotHandle, Body and Schedule; Name and Kind never change.
type PromptInput struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	BotHandle string `json:"bot_handle"`
	Body      string `json:"body"`
	Schedule  string `json:"schedule"`
}

// MemoryView is one note bots may be reminded of.
type MemoryView struct {
	ID        string `json:"id"`
	Layer     string `json:"layer"`
	Key       string `json:"key"`
	Text      string `json:"text"`
	State     string `json:"state"`
	Source    string `json:"source"`
	Version   uint64 `json:"version"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func memoryView(e botmemory.Entry) MemoryView {
	return MemoryView{ID: e.ID, Layer: string(e.Layer), Key: e.Key, Text: clipText(e.Text, botmemory.MaxTextBytes), State: string(e.State), Source: e.Source,
		Version: e.Version, CreatedAt: rfc3339(e.CreatedAt), UpdatedAt: rfc3339(e.UpdatedAt)}
}

// MemoryInput is a note a person writes. Active adds it already approved.
type MemoryInput struct {
	Layer  string `json:"layer"`
	Key    string `json:"key"`
	Text   string `json:"text"`
	Active bool   `json:"active"`
}

// TeamInbox counts what waits for a person.
type TeamInbox struct {
	MemoryCandidates int `json:"memory_candidates"`
	Blocked          int `json:"blocked"`
	Clarify          int `json:"clarify"`
}

// TeamSnapshot is the team page's header: whether tasks can be taken, the
// roster, a count of tasks per state (every state is present) and the inbox.
type TeamSnapshot struct {
	Ready  bool           `json:"ready"`
	Bots   []BotView      `json:"bots"`
	Counts map[string]int `json:"counts"`
	Inbox  TeamInbox      `json:"inbox"`
}

// AuditItemView is one entry of the audit timeline; see platform.AuditItem for
// what each kind puts in the text fields.
type AuditItemView struct {
	At      string `json:"at"`
	Kind    string `json:"kind"`
	TaskID  string `json:"task_id"`
	Actor   string `json:"actor"`
	Summary string `json:"summary"`
	Detail  string `json:"detail"`
}

// AuditPageView is one page of the timeline, newest first. Next is an opaque
// cursor: pass it as `before` for the page after this one; empty on the last.
type AuditPageView struct {
	Items []AuditItemView `json:"items"`
	Next  string          `json:"next"`
}

func auditPageView(p platform.AuditPage) AuditPageView {
	out := AuditPageView{Items: make([]AuditItemView, len(p.Items)), Next: p.Next}
	for i, it := range p.Items {
		out.Items[i] = AuditItemView{At: rfc3339(it.At), Kind: string(it.Kind), TaskID: it.TaskID, Actor: it.Actor, Summary: it.Summary,
			Detail: clipText(it.Detail, superAuditDetailMax)}
	}
	return out
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
