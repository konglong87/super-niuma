package sqlitestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

var _ task.Repository = (*Store)(nil)

const taskColumns = "scope,id,owner,title,state,version,attempt,failures,review_cycles,assignee,created_at_ms,updated_at_ms"

func scanTask(row rowScanner) (task.Task, error) {
	var t task.Task
	var state string
	var created, updated int64
	if err := row.Scan(&t.Scope, &t.ID, &t.Owner, &t.Title, &state, &t.Version, &t.Attempt, &t.Failures, &t.ReviewCycles, &t.Assignee, &created, &updated); err != nil {
		return task.Task{}, err
	}
	t.State = task.State(state)
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if t.Validate() != nil {
		return task.Task{}, control.ErrUnavailable
	}
	return t, nil
}

func taskTx(ctx context.Context, tx *sql.Tx, scope, id string) (task.Task, error) {
	t, err := scanTask(tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM super_tasks WHERE scope=? AND id=?", scope, id))
	if errors.Is(err, control.ErrUnavailable) {
		return task.Task{}, err
	}
	if err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	return t, nil
}

func (s *Store) GetTask(ctx context.Context, scope, id string) (task.Task, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return task.Task{}, control.ErrInvalid
	}
	t, err := scanTask(s.db.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM super_tasks WHERE scope=? AND id=?", scope, id))
	if errors.Is(err, control.ErrUnavailable) {
		return task.Task{}, err
	}
	if err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	return t, nil
}

func insertTaskEvent(ctx context.Context, tx *sql.Tx, scope string, e task.Event) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO super_task_events(scope,task_id,seq,from_state,to_state,attempt,actor,reason,at_ms) VALUES(?,?,?,?,?,?,?,?,?)`,
		scope, e.TaskID, e.Seq, string(e.From), string(e.To), e.Attempt, e.Actor, e.Reason, e.At.UnixMilli())
	return err
}

func insertAssignment(ctx context.Context, tx *sql.Tx, scope string, a task.Assignment) error {
	candidates, _ := json.Marshal(a.Candidates)
	excluded, _ := json.Marshal(a.Excluded)
	_, err := tx.ExecContext(ctx, `INSERT INTO super_task_assignments(scope,task_id,attempt,assignee,candidates,excluded,basis,model,reason,decided_at_ms) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		scope, a.TaskID, a.Attempt, a.Assignee, string(candidates), string(excluded), string(a.Basis), a.Model, a.Reason, a.DecidedAt.UnixMilli())
	return err
}

// InsertTask stores a new Recorded task and its creation event atomically. A task
// id already used in the scope is a conflict whoever owns it.
func (s *Store) InsertTask(ctx context.Context, t task.Task, e task.Event) (task.Task, error) {
	if t.Validate() != nil || e.Validate() != nil || t.State != task.Recorded || t.Version != 1 || t.Attempt != 0 || t.Failures != 0 || t.ReviewCycles != 0 || t.Assignee != "" ||
		e.TaskID != t.ID || e.Seq != 1 || e.From != "" || e.To != task.Recorded || e.Attempt != 0 || e.Actor != t.Owner {
		return task.Task{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_tasks WHERE scope=? AND id=?", t.Scope, t.ID).Scan(&exists); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	if exists != 0 {
		return task.Task{}, control.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO super_tasks("+taskColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		t.Scope, t.ID, t.Owner, t.Title, string(t.State), t.Version, t.Attempt, t.Failures, t.ReviewCycles, t.Assignee, t.CreatedAt.UnixMilli(), t.UpdatedAt.UnixMilli()); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	if err = insertTaskEvent(ctx, tx, t.Scope, e); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	return t, nil
}

// SaveTask applies one transition: the task row, its event and, when entering
// Routed, the assignment decision all commit together or not at all.
func (s *Store) SaveTask(ctx context.Context, expected uint64, next task.Task, e task.Event, a *task.Assignment) (task.Task, error) {
	if next.Validate() != nil || e.Validate() != nil || expected == 0 || next.Version != expected+1 {
		return task.Task{}, control.ErrInvalid
	}
	if (a != nil) != (next.State == task.Routed) {
		return task.Task{}, control.ErrInvalid
	}
	if a != nil && (a.Validate() != nil || a.TaskID != next.ID || a.Attempt != next.Attempt || a.Assignee != next.Assignee) {
		return task.Task{}, control.ErrInvalid
	}
	if e.TaskID != next.ID || e.Seq != next.Version || e.To != next.State || e.Attempt != next.Attempt || e.Actor != next.Owner {
		return task.Task{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	old, err := taskTx(ctx, tx, next.Scope, next.ID)
	if err != nil {
		return task.Task{}, err
	}
	if old.Version != expected {
		return task.Task{}, control.ErrConflict
	}
	if old.Owner != next.Owner {
		return task.Task{}, control.ErrDenied
	}
	if e.From != old.State || !task.CanTransition(old.State, next.State) || next.Title != old.Title || !next.CreatedAt.Equal(old.CreatedAt) || next.UpdatedAt.Before(old.UpdatedAt) {
		return task.Task{}, control.ErrConflict
	}
	result, err := tx.ExecContext(ctx, `UPDATE super_tasks SET state=?,version=?,attempt=?,failures=?,review_cycles=?,assignee=?,updated_at_ms=? WHERE scope=? AND id=? AND owner=? AND version=?`,
		string(next.State), next.Version, next.Attempt, next.Failures, next.ReviewCycles, next.Assignee, next.UpdatedAt.UnixMilli(), next.Scope, next.ID, next.Owner, expected)
	if err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return task.Task{}, control.ErrConflict
	}
	if a != nil {
		if err = insertAssignment(ctx, tx, next.Scope, *a); err != nil {
			return task.Task{}, controlStorageError(ctx, err)
		}
	}
	if err = insertTaskEvent(ctx, tx, next.Scope, e); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return task.Task{}, controlStorageError(ctx, err)
	}
	return next, nil
}

func (s *Store) TaskEvents(ctx context.Context, scope, id string) ([]task.Event, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT task_id,seq,from_state,to_state,attempt,actor,reason,at_ms FROM super_task_events WHERE scope=? AND task_id=? ORDER BY seq", scope, id)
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

func (s *Store) TaskAssignments(ctx context.Context, scope, id string) ([]task.Assignment, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT task_id,attempt,assignee,candidates,excluded,basis,model,reason,decided_at_ms FROM super_task_assignments WHERE scope=? AND task_id=? ORDER BY attempt", scope, id)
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

// ListTasksByState returns the owner's tasks in any of the states, least
// recently updated first, optionally only those updated at or after since.
func (s *Store) ListTasksByState(ctx context.Context, scope, owner string, states []task.State, since time.Time, limit int) ([]task.Task, error) {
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
	args = append(args, since.UnixMilli(), limit)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskColumns+" FROM super_tasks WHERE scope=? AND owner=? AND state IN ("+marks+") AND updated_at_ms>=? ORDER BY updated_at_ms, id LIMIT ?", args...)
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
