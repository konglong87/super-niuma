package platform

import (
	"context"
	"errors"
	"strings"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// Methods the Desktop team view needs beyond what the HTTP API serves.

// ErrNoEligibleBot is returned when a task cannot be placed: nobody is left
// after the bots that already failed it were set aside, or the requester must
// name one.
var ErrNoEligibleBot = errors.New("platform: no eligible bot for the task")

// failedRunPrefix starts the reason the task flow records for a definite
// failure of a worker attempt (see taskflow's failedPrefix).
const failedRunPrefix = "run failed"

// TaskStats counts a principal's tasks by state and those waiting for a bot.
type TaskStats = sqlitestore.TaskStats

type taskQueries interface {
	RecentTasks(ctx context.Context, scope, owner string, states []task.State, limit int) ([]task.Task, error)
	CountTasks(ctx context.Context, scope, owner string) (sqlitestore.TaskStats, error)
}

// RecentTasks lists the principal's tasks in any of the states (all states when
// none is named), most recently updated first, at most limit of them
// (1..task.MaxListTasks).
func (t *Team) RecentTasks(ctx context.Context, p control.Principal, limit int, states ...task.State) ([]task.Task, error) {
	q, ok := t.store.(taskQueries)
	if !ok {
		return nil, control.ErrUnavailable
	}
	if len(states) == 0 {
		states = task.States()
	}
	if !control.ValidID(p.Scope) || !control.ValidID(p.Owner) {
		return nil, control.ErrInvalid
	}
	return q.RecentTasks(ctx, p.Scope, p.Owner, states, limit)
}

// TaskStats counts the principal's tasks.
func (t *Team) TaskStats(ctx context.Context, p control.Principal) (TaskStats, error) {
	q, ok := t.store.(taskQueries)
	if !ok {
		return TaskStats{}, control.ErrUnavailable
	}
	if !control.ValidID(p.Scope) || !control.ValidID(p.Owner) {
		return TaskStats{}, control.ErrInvalid
	}
	return q.CountTasks(ctx, p.Scope, p.Owner)
}

// TaskInput returns what the requester asked for when the task was submitted.
func (t *Team) TaskInput(ctx context.Context, p control.Principal, id string) (taskflow.Input, error) {
	if _, err := t.Tasks.Get(ctx, p, id); err != nil {
		return taskflow.Input{}, err
	}
	return t.store.GetInput(ctx, p.Scope, id)
}

// SubmitSkill submits a task written as a skill name and the user's text. handle,
// when not empty, overrides the skill's own bot.
func (t *Team) SubmitSkill(ctx context.Context, p control.Principal, id, skill, text, handle string) (Submission, error) {
	return t.submitSkill(ctx, p, id, skill, text, handle, taskflow.Origin{})
}

// UnblockTask releases a blocked task: it is dispatched again from the text the
// requester submitted, without the bots whose attempts definitely failed, and
// only then moved out of Blocked (which also refills its failure and review
// budgets). The task flow's reconcile pass starts the new attempt. A task that is
// not blocked, or whose version moved on, is control.ErrConflict; a task nobody
// is left to take is ErrNoEligibleBot, and nothing changes.
func (t *Team) UnblockTask(ctx context.Context, p control.Principal, id string, version uint64) (task.Task, error) {
	tk, err := t.Tasks.Get(ctx, p, id)
	if err != nil {
		return task.Task{}, err
	}
	if tk.State != task.Blocked || tk.Version != version {
		return task.Task{}, control.ErrConflict
	}
	if _, ok := t.settings(); !ok {
		return task.Task{}, control.ErrUnavailable
	}
	in, err := t.store.GetInput(ctx, p.Scope, id)
	if errors.Is(err, control.ErrNotFound) {
		return task.Task{}, control.ErrInvalid
	}
	if err != nil {
		return task.Task{}, err
	}
	excluded, err := t.failedAssignees(ctx, p, tk)
	if err != nil {
		return task.Task{}, err
	}
	handle := in.Handle
	if contains(excluded, handle) {
		handle = ""
	}
	a, err := t.Assign(ctx, p, in.Text, handle, append([]string{}, excluded...))
	if errors.Is(err, taskflow.ErrNeedsClarification) || errors.Is(err, taskflow.ErrNoWorker) {
		return task.Task{}, ErrNoEligibleBot
	}
	if err != nil {
		return task.Task{}, err
	}
	if contains(excluded, a.Assignee) {
		return task.Task{}, ErrNoEligibleBot
	}
	a.Excluded = excluded
	return t.Tasks.Unblock(ctx, p, id, version, "unblocked by "+p.Owner, a)
}

// failedAssignees lists, in order, every assignee whose attempt of the task
// ended in a definite failure, each once: those a failure moved back to Routed
// and those a failure blocked.
func (t *Team) failedAssignees(ctx context.Context, p control.Principal, tk task.Task) ([]string, error) {
	events, err := t.Tasks.Events(ctx, p, tk.ID)
	if err != nil {
		return nil, err
	}
	assignments, err := t.Tasks.Assignments(ctx, p, tk.ID)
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
		case e.From == task.Running && e.To == task.Blocked && strings.HasPrefix(e.Reason, failedRunPrefix):
			add(e.Attempt)
		}
	}
	return out, nil
}
