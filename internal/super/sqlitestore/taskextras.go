package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
)

// Proposal kinds counted per Run.
const (
	ProposalMemory  = "memory"
	ProposalHandoff = "handoff"
)

// GetRecall returns the memory section stored for one worker attempt.
// ok is false when none was stored yet.
func (s *Store) GetRecall(ctx context.Context, scope, taskID string, attempt int) (text string, ok bool, err error) {
	if !control.ValidID(scope) || !control.ValidID(taskID) || attempt < 1 {
		return "", false, control.ErrInvalid
	}
	err = s.db.QueryRowContext(ctx, "SELECT text FROM super_task_recalls WHERE scope=? AND task_id=? AND attempt=?", scope, taskID, attempt).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, controlStorageError(ctx, err)
	}
	return text, true, nil
}

// StoreRecall keeps text as the memory section of one worker attempt unless one
// is stored already, and returns the stored text. The first writer wins, so a
// replay of the attempt sees exactly what the first start saw.
func (s *Store) StoreRecall(ctx context.Context, scope, taskID string, attempt int, text string, at time.Time) (string, error) {
	if !control.ValidID(scope) || !control.ValidID(taskID) || attempt < 1 {
		return "", control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO super_task_recalls(scope,task_id,attempt,text,created_at_ms) VALUES(?,?,?,?,?)", scope, taskID, attempt, text, at.UnixMilli()); err != nil {
		return "", controlStorageError(ctx, err)
	}
	var stored string
	if err = tx.QueryRowContext(ctx, "SELECT text FROM super_task_recalls WHERE scope=? AND task_id=? AND attempt=?", scope, taskID, attempt).Scan(&stored); err != nil {
		return "", controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return "", controlStorageError(ctx, err)
	}
	return stored, nil
}

// BumpProposal counts one more proposal of a kind made by a Run and reports
// whether it is within max. The check and the increment are one statement, so
// concurrent proposals cannot slip past the limit.
func (s *Store) BumpProposal(ctx context.Context, scope, runID, kind string, max int) (bool, error) {
	if !control.ValidID(scope) || !control.ValidID(runID) || (kind != ProposalMemory && kind != ProposalHandoff) || max < 1 {
		return false, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO super_proposal_counts(scope,run_id,kind,n) VALUES(?,?,?,0)", scope, runID, kind); err != nil {
		return false, controlStorageError(ctx, err)
	}
	res, err := tx.ExecContext(ctx, "UPDATE super_proposal_counts SET n=n+1 WHERE scope=? AND run_id=? AND kind=? AND n<?", scope, runID, kind, max)
	if err != nil {
		return false, controlStorageError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return false, controlStorageError(ctx, err)
	}
	return n == 1, nil
}

// ListHandoffsWithoutTask returns accepted handoffs whose child task does not
// exist yet, oldest first: the ones a crash left between recording the handoff
// and creating its task.
func (s *Store) ListHandoffsWithoutTask(ctx context.Context, scope string, limit int) ([]handoff.Handoff, error) {
	if !control.ValidID(scope) || limit < 1 {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.scope,h.id,h.owner,h.parent_task,h.child_task,h.seq,h.from_handle,h.to_handle,h.text,h.refs,h.state,h.reason,h.depth,h.created_at_ms
FROM super_handoffs h WHERE h.scope=? AND h.state=? AND NOT EXISTS (SELECT 1 FROM super_tasks t WHERE t.scope=h.scope AND t.id=h.child_task)
ORDER BY h.created_at_ms, h.id LIMIT ?`, scope, string(handoff.StateAccepted), limit)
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
