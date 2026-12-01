package sqlitestore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// MaxAuditRows bounds one audit query. The platform asks for one more row than
// a page holds, so this is the page limit plus one.
const MaxAuditRows = 101

// AuditMode says which rows of one audit source a cursor still allows. Every
// source is read newest first in the order (time, key1, key2) descending; the
// platform picks the mode by where the source ranks against the cursor's row.
type AuditMode int

const (
	// AuditFirst reads from the newest row.
	AuditFirst AuditMode = iota
	// AuditTimeBefore keeps rows strictly older than the bound's time.
	AuditTimeBefore
	// AuditTimeAtOrBefore keeps rows no newer than the bound's time.
	AuditTimeAtOrBefore
	// AuditKeyBefore keeps rows older than the bound's time and, at the same
	// time, those whose (Key1, Key2) sorts before the bound's.
	AuditKeyBefore
)

// AuditBound is where an audit read resumes.
type AuditBound struct {
	Mode AuditMode
	AtMS int64
	Key1 string
	Key2 int64
}

// auditWhere returns the SQL condition for the bound over the columns of one
// source, and its arguments. The condition is empty for AuditFirst.
func (b AuditBound) auditWhere(at, key1, key2 string) (string, []any) {
	switch b.Mode {
	case AuditTimeBefore:
		return " AND " + at + " < ?", []any{b.AtMS}
	case AuditTimeAtOrBefore:
		return " AND " + at + " <= ?", []any{b.AtMS}
	case AuditKeyBefore:
		cond := " AND (" + at + " < ? OR (" + at + " = ? AND (" + key1 + " < ?"
		args := []any{b.AtMS, b.AtMS, b.Key1}
		if key2 != "" {
			cond += " OR (" + key1 + " = ? AND " + key2 + " < ?)"
			args = append(args, b.Key1, b.Key2)
		}
		return cond + ")))", args
	}
	return "", nil
}

func auditLimit(limit int) (int, error) {
	if limit < 1 || limit > MaxAuditRows {
		return 0, control.ErrInvalid
	}
	return limit, nil
}

// AuditTaskEvents returns up to limit transition events of the owner's tasks,
// newest first by (time, task id, seq).
func (s *Store) AuditTaskEvents(ctx context.Context, scope, owner string, b AuditBound, limit int) ([]task.Event, error) {
	limit, err := auditLimit(limit)
	if err != nil || !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	cond, args := b.auditWhere("e.at_ms", "e.task_id", "e.seq")
	args = append([]any{scope, owner}, args...)
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id,e.seq,e.from_state,e.to_state,e.attempt,e.actor,e.reason,e.at_ms
FROM super_task_events e JOIN super_tasks t ON t.scope=e.scope AND t.id=e.task_id
WHERE e.scope=? AND t.owner=?`+cond+` ORDER BY e.at_ms DESC, e.task_id DESC, e.seq DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []task.Event{}
	for rows.Next() {
		var e task.Event
		var from, to string
		var at int64
		if err = rows.Scan(&e.TaskID, &e.Seq, &from, &to, &e.Attempt, &e.Actor, &e.Reason, &at); err != nil {
			return nil, controlStorageError(ctx, err)
		}
		e.From, e.To, e.At = task.State(from), task.State(to), time.UnixMilli(at).UTC()
		if e.Validate() != nil {
			return nil, control.ErrUnavailable
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// AuditAssignments returns up to limit routing decisions of the owner's tasks,
// newest first by (time, task id, attempt).
func (s *Store) AuditAssignments(ctx context.Context, scope, owner string, b AuditBound, limit int) ([]task.Assignment, error) {
	limit, err := auditLimit(limit)
	if err != nil || !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	cond, args := b.auditWhere("a.decided_at_ms", "a.task_id", "a.attempt")
	args = append([]any{scope, owner}, args...)
	rows, err := s.db.QueryContext(ctx, `SELECT a.task_id,a.attempt,a.assignee,a.candidates,a.excluded,a.basis,a.model,a.reason,a.decided_at_ms
FROM super_task_assignments a JOIN super_tasks t ON t.scope=a.scope AND t.id=a.task_id
WHERE a.scope=? AND t.owner=?`+cond+` ORDER BY a.decided_at_ms DESC, a.task_id DESC, a.attempt DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []task.Assignment{}
	for rows.Next() {
		var a task.Assignment
		var candidates, excluded, basis string
		var at int64
		if err = rows.Scan(&a.TaskID, &a.Attempt, &a.Assignee, &candidates, &excluded, &basis, &a.Model, &a.Reason, &at); err != nil {
			return nil, controlStorageError(ctx, err)
		}
		a.Basis, a.DecidedAt = task.Basis(basis), time.UnixMilli(at).UTC()
		if json.Unmarshal([]byte(candidates), &a.Candidates) != nil || json.Unmarshal([]byte(excluded), &a.Excluded) != nil || a.Candidates == nil || a.Excluded == nil || a.Validate() != nil {
			return nil, control.ErrUnavailable
		}
		out = append(out, a)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// AuditHandoffs returns up to limit handoff records of the owner, newest first
// by (time, id).
func (s *Store) AuditHandoffs(ctx context.Context, scope, owner string, b AuditBound, limit int) ([]handoff.Handoff, error) {
	limit, err := auditLimit(limit)
	if err != nil || !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	cond, args := b.auditWhere("created_at_ms", "id", "")
	args = append([]any{scope, owner}, args...)
	rows, err := s.db.QueryContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND owner=?"+cond+" ORDER BY created_at_ms DESC, id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []handoff.Handoff{}
	for rows.Next() {
		h, err := scanHandoff(rows)
		if errors.Is(err, control.ErrUnavailable) {
			return nil, err
		}
		if err != nil {
			return nil, controlStorageError(ctx, err)
		}
		out = append(out, h)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// AuditMemories returns up to limit entries of the owner, newest first by
// (time, id). With updated set the time is the last state change and only
// entries that changed after they were added are read; otherwise it is the
// creation time of every entry.
func (s *Store) AuditMemories(ctx context.Context, scope, owner string, updated bool, b AuditBound, limit int) ([]botmemory.Entry, error) {
	limit, err := auditLimit(limit)
	if err != nil || !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	column, extra := "created_at_ms", ""
	if updated {
		column, extra = "updated_at_ms", " AND updated_at_ms <> created_at_ms"
	}
	cond, args := b.auditWhere(column, "id", "")
	args = append([]any{scope, owner}, args...)
	rows, err := s.db.QueryContext(ctx, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND owner=?"+extra+cond+" ORDER BY "+column+" DESC, id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []botmemory.Entry{}
	for rows.Next() {
		e, err := scanMemory(rows)
		if errors.Is(err, control.ErrUnavailable) {
			return nil, err
		}
		if err != nil {
			return nil, controlStorageError(ctx, err)
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// RecentTasks returns up to limit of the owner's tasks in any of the states,
// most recently updated first (ties by id, descending).
func (s *Store) RecentTasks(ctx context.Context, scope, owner string, states []task.State, limit int) ([]task.Task, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) || len(states) == 0 || len(states) > len(task.States()) || limit < 1 || limit > task.MaxListTasks {
		return nil, control.ErrInvalid
	}
	args := []any{scope, owner}
	for _, st := range states {
		if !task.ValidState(st) {
			return nil, control.ErrInvalid
		}
		args = append(args, string(st))
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+" FROM super_tasks WHERE scope=? AND owner=? AND state IN ("+marks+") ORDER BY updated_at_ms DESC, id DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []task.Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			if errors.Is(err, control.ErrUnavailable) {
				return nil, err
			}
			return nil, controlStorageError(ctx, err)
		}
		out = append(out, t)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// TaskStats counts the owner's tasks: every state, and the recorded tasks that
// wait for the requester to name a bot.
type TaskStats struct {
	ByState map[task.State]int
	Clarify int
}

// CountTasks returns the owner's task counts.
func (s *Store) CountTasks(ctx context.Context, scope, owner string) (TaskStats, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) {
		return TaskStats{}, control.ErrInvalid
	}
	out := TaskStats{ByState: map[task.State]int{}}
	rows, err := s.db.QueryContext(ctx, "SELECT state,count(*) FROM super_tasks WHERE scope=? AND owner=? GROUP BY state", scope, owner)
	if err != nil {
		return TaskStats{}, controlStorageError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err = rows.Scan(&state, &n); err != nil {
			return TaskStats{}, controlStorageError(ctx, err)
		}
		if st := task.State(state); task.ValidState(st) {
			out.ByState[st] = n
		}
	}
	if err = rows.Err(); err != nil {
		return TaskStats{}, controlStorageError(ctx, err)
	}
	if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM super_tasks t JOIN super_task_inputs i ON i.scope=t.scope AND i.task_id=t.id
WHERE t.scope=? AND t.owner=? AND t.state=? AND i.clarify=1`, scope, owner, string(task.Recorded)).Scan(&out.Clarify); err != nil {
		return TaskStats{}, controlStorageError(ctx, err)
	}
	return out, nil
}
