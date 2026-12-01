package sqlitestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

var _ taskflow.Store = (*Store)(nil)

const taskRunColumns = "task_id,attempt,kind,run_id,findings_json,created_at_ms"

const taskInputColumns = "task_id,text,handle,clarify,created_at_ms,origin_chat,origin_user,refs_json"

func scanTaskRun(row rowScanner) (taskflow.Link, error) {
	var l taskflow.Link
	var kind, findings string
	var created int64
	if err := row.Scan(&l.TaskID, &l.Attempt, &kind, &l.RunID, &findings, &created); err != nil {
		return taskflow.Link{}, err
	}
	l.Kind, l.CreatedAt = taskflow.Kind(kind), time.UnixMilli(created).UTC()
	if json.Unmarshal([]byte(findings), &l.Findings) != nil || l.Validate() != nil {
		return taskflow.Link{}, control.ErrUnavailable
	}
	return l, nil
}

func scanTaskInput(row rowScanner) (taskflow.Input, error) {
	var in taskflow.Input
	var clarify int
	var created int64
	var refs string
	if err := row.Scan(&in.TaskID, &in.Text, &in.Handle, &clarify, &created, &in.Origin.Chat, &in.Origin.User, &refs); err != nil {
		return taskflow.Input{}, err
	}
	in.Clarify = clarify == 1
	if json.Unmarshal([]byte(refs), &in.Refs) != nil || in.Validate() != nil {
		return taskflow.Input{}, control.ErrUnavailable
	}
	return in, nil
}

func taskFlowError(ctx context.Context, err error) error {
	if errors.Is(err, control.ErrUnavailable) {
		return err
	}
	return controlStorageError(ctx, err)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// InsertInput stores a task's input unless one exists and returns the stored row.
func (s *Store) InsertInput(ctx context.Context, scope string, in taskflow.Input) (taskflow.Input, error) {
	if !control.ValidID(scope) || in.Validate() != nil {
		return taskflow.Input{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return taskflow.Input{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	refs, err := refsJSON(in.Refs)
	if err != nil {
		return taskflow.Input{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO super_task_inputs(scope,task_id,text,handle,clarify,created_at_ms,origin_chat,origin_user,refs_json) VALUES(?,?,?,?,?,?,?,?,?)`,
		scope, in.TaskID, in.Text, in.Handle, boolInt(in.Clarify), time.Now().UnixMilli(), in.Origin.Chat, in.Origin.User, refs); err != nil {
		return taskflow.Input{}, controlStorageError(ctx, err)
	}
	stored, err := scanTaskInput(tx.QueryRowContext(ctx, "SELECT "+taskInputColumns+" FROM super_task_inputs WHERE scope=? AND task_id=?", scope, in.TaskID))
	if err != nil {
		return taskflow.Input{}, taskFlowError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return taskflow.Input{}, controlStorageError(ctx, err)
	}
	return stored, nil
}

// refsJSON is the stored form of a task's artifact references; it is never null.
func refsJSON(refs []string) (string, error) {
	data, err := json.Marshal(append([]string{}, refs...))
	if err != nil {
		return "", control.ErrInvalid
	}
	return string(data), nil
}

// UpdateInput replaces the request fields and clarify flag of an existing input.
func (s *Store) UpdateInput(ctx context.Context, scope string, in taskflow.Input) error {
	if !control.ValidID(scope) || in.Validate() != nil {
		return control.ErrInvalid
	}
	refs, err := refsJSON(in.Refs)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE super_task_inputs SET text=?,handle=?,clarify=?,origin_chat=?,origin_user=?,refs_json=? WHERE scope=? AND task_id=?`,
		in.Text, in.Handle, boolInt(in.Clarify), in.Origin.Chat, in.Origin.User, refs, scope, in.TaskID)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return control.ErrNotFound
	}
	return nil
}

func (s *Store) GetInput(ctx context.Context, scope, taskID string) (taskflow.Input, error) {
	if !control.ValidID(scope) || !control.ValidID(taskID) {
		return taskflow.Input{}, control.ErrInvalid
	}
	in, err := scanTaskInput(s.db.QueryRowContext(ctx, "SELECT "+taskInputColumns+" FROM super_task_inputs WHERE scope=? AND task_id=?", scope, taskID))
	if err != nil {
		return taskflow.Input{}, taskFlowError(ctx, err)
	}
	return in, nil
}

// InsertLink links a Run to a task attempt unless that slot is taken and
// returns the stored row. A Run already linked to another slot is a conflict.
func (s *Store) InsertLink(ctx context.Context, scope string, l taskflow.Link) (taskflow.Link, error) {
	if !control.ValidID(scope) || l.Validate() != nil || len(l.Findings) != 0 {
		return taskflow.Link{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return taskflow.Link{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	existing, err := scanTaskRun(tx.QueryRowContext(ctx, "SELECT "+taskRunColumns+" FROM super_task_runs WHERE scope=? AND task_id=? AND attempt=? AND kind=?", scope, l.TaskID, l.Attempt, string(l.Kind)))
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return taskflow.Link{}, taskFlowError(ctx, err)
	}
	var tasks int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_tasks WHERE scope=? AND id=?", scope, l.TaskID).Scan(&tasks); err != nil {
		return taskflow.Link{}, controlStorageError(ctx, err)
	}
	if tasks == 0 {
		return taskflow.Link{}, control.ErrNotFound
	}
	var used int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_task_runs WHERE scope=? AND run_id=?", scope, l.RunID).Scan(&used); err != nil {
		return taskflow.Link{}, controlStorageError(ctx, err)
	}
	if used != 0 {
		return taskflow.Link{}, control.ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO super_task_runs(scope,task_id,attempt,kind,run_id,findings_json,created_at_ms) VALUES(?,?,?,?,?,'[]',?)`,
		scope, l.TaskID, l.Attempt, string(l.Kind), l.RunID, l.CreatedAt.UnixMilli()); err != nil {
		return taskflow.Link{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return taskflow.Link{}, controlStorageError(ctx, err)
	}
	l.CreatedAt = l.CreatedAt.UTC().Truncate(time.Millisecond)
	return l, nil
}

func (s *Store) GetLink(ctx context.Context, scope, taskID string, attempt int, kind taskflow.Kind) (taskflow.Link, error) {
	if !control.ValidID(scope) || !control.ValidID(taskID) || attempt < 1 {
		return taskflow.Link{}, control.ErrInvalid
	}
	l, err := scanTaskRun(s.db.QueryRowContext(ctx, "SELECT "+taskRunColumns+" FROM super_task_runs WHERE scope=? AND task_id=? AND attempt=? AND kind=?", scope, taskID, attempt, string(kind)))
	if err != nil {
		return taskflow.Link{}, taskFlowError(ctx, err)
	}
	return l, nil
}

// Links returns every link of a task, oldest attempt first, worker before review.
func (s *Store) Links(ctx context.Context, scope, taskID string) ([]taskflow.Link, error) {
	if !control.ValidID(scope) || !control.ValidID(taskID) {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskRunColumns+" FROM super_task_runs WHERE scope=? AND task_id=? ORDER BY attempt, kind DESC", scope, taskID)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []taskflow.Link{}
	for rows.Next() {
		l, err := scanTaskRun(rows)
		if err != nil {
			return nil, taskFlowError(ctx, err)
		}
		out = append(out, l)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// SetFindings stores the change requests of a review link. Repeating it with
// the same findings is harmless.
func (s *Store) SetFindings(ctx context.Context, scope, taskID string, attempt int, kind taskflow.Kind, findings []taskflow.Finding) error {
	l := taskflow.Link{TaskID: taskID, Attempt: attempt, Kind: kind, RunID: "x", CreatedAt: time.UnixMilli(1), Findings: findings}
	if !control.ValidID(scope) || l.Validate() != nil || kind != taskflow.KindReview {
		return control.ErrInvalid
	}
	data, err := json.Marshal(append([]taskflow.Finding{}, findings...))
	if err != nil {
		return control.ErrInvalid
	}
	res, err := s.db.ExecContext(ctx, `UPDATE super_task_runs SET findings_json=? WHERE scope=? AND task_id=? AND attempt=? AND kind=?`, string(data), scope, taskID, attempt, string(kind))
	if err != nil {
		return controlStorageError(ctx, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return control.ErrNotFound
	}
	return nil
}

// GetLinkByRun finds the task attempt a Run belongs to. A Run that no task
// owns is control.ErrNotFound.
func (s *Store) GetLinkByRun(ctx context.Context, scope, runID string) (taskflow.Link, error) {
	if !control.ValidID(scope) || !control.ValidID(runID) {
		return taskflow.Link{}, control.ErrInvalid
	}
	l, err := scanTaskRun(s.db.QueryRowContext(ctx, "SELECT "+taskRunColumns+" FROM super_task_runs WHERE scope=? AND run_id=?", scope, runID))
	if err != nil {
		return taskflow.Link{}, taskFlowError(ctx, err)
	}
	return l, nil
}
