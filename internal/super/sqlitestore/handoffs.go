package sqlitestore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
)

var (
	_ handoff.Repository = (*Store)(nil)
	_ handoff.Lineage    = (*Store)(nil)
)

const handoffColumns = "scope,id,owner,parent_task,child_task,seq,from_handle,to_handle,text,refs,state,reason,depth,created_at_ms"

// maxLineageSteps bounds the ancestor walk. Accepted depth never exceeds
// handoff.MaxDepth, so a longer walk means a corrupt table.
const maxLineageSteps = handoff.MaxDepth + 2

func scanHandoff(row rowScanner) (handoff.Handoff, error) {
	var h handoff.Handoff
	var refs, state, reason string
	var created int64
	if err := row.Scan(&h.Scope, &h.ID, &h.Owner, &h.ParentTask, &h.ChildTask, &h.Seq, &h.From, &h.To, &h.Text, &refs, &state, &reason, &h.Depth, &created); err != nil {
		return handoff.Handoff{}, err
	}
	h.State, h.Reason, h.CreatedAt = handoff.State(state), handoff.Reason(reason), time.UnixMilli(created).UTC()
	if err := json.Unmarshal([]byte(refs), &h.Refs); err != nil || h.Refs == nil || h.Validate() != nil {
		return handoff.Handoff{}, control.ErrUnavailable
	}
	return h, nil
}

func handoffResult(ctx context.Context, row rowScanner) (handoff.Handoff, error) {
	h, err := scanHandoff(row)
	if errors.Is(err, control.ErrUnavailable) {
		return handoff.Handoff{}, err
	}
	if err != nil {
		return handoff.Handoff{}, controlStorageError(ctx, err)
	}
	return h, nil
}

// InsertHandoff stores a record. The existing-record lookup, the fan-out count
// and the insert run in one transaction, so concurrent proposals under the same
// parent cannot exceed handoff.MaxChildren accepted children.
func (s *Store) InsertHandoff(ctx context.Context, h handoff.Handoff) (handoff.Handoff, error) {
	if h.Validate() != nil {
		return handoff.Handoff{}, control.ErrInvalid
	}
	refs, err := json.Marshal(h.Refs)
	if err != nil {
		return handoff.Handoff{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return handoff.Handoff{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	existing, err := handoffResult(ctx, tx.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND parent_task=? AND seq=?", h.Scope, h.ParentTask, h.Seq))
	switch {
	case err == nil:
		if existing.Owner != h.Owner {
			return handoff.Handoff{}, control.ErrDenied
		}
		return existing, nil
	case !errors.Is(err, control.ErrNotFound):
		return handoff.Handoff{}, err
	}
	if h.State == handoff.StateAccepted {
		var children int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_handoffs WHERE scope=? AND parent_task=? AND state=?", h.Scope, h.ParentTask, string(handoff.StateAccepted)).Scan(&children); err != nil {
			return handoff.Handoff{}, controlStorageError(ctx, err)
		}
		if children >= handoff.MaxChildren {
			return handoff.Handoff{}, control.ErrCapacity
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO super_handoffs("+handoffColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		h.Scope, h.ID, h.Owner, h.ParentTask, h.ChildTask, h.Seq, h.From, h.To, h.Text, string(refs), string(h.State), string(h.Reason), h.Depth, h.CreatedAt.UnixMilli()); err != nil {
		return handoff.Handoff{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return handoff.Handoff{}, controlStorageError(ctx, err)
	}
	return h, nil
}

func (s *Store) GetHandoff(ctx context.Context, scope, id string) (handoff.Handoff, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return handoff.Handoff{}, control.ErrInvalid
	}
	return handoffResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND id=?", scope, id))
}

// GetHandoffByChild finds the record whose derived child task is childTask,
// whatever its state.
func (s *Store) GetHandoffByChild(ctx context.Context, scope, childTask string) (handoff.Handoff, error) {
	if !control.ValidID(scope) || !control.ValidID(childTask) {
		return handoff.Handoff{}, control.ErrInvalid
	}
	return handoffResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND child_task=?", scope, childTask))
}

// ListHandoffsByParent returns the owner's records for a parent task in seq order.
func (s *Store) ListHandoffsByParent(ctx context.Context, scope, owner, parentTask string) ([]handoff.Handoff, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) || !control.ValidID(parentTask) {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND owner=? AND parent_task=? ORDER BY seq", scope, owner, parentTask)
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

// LineageHandoff walks accepted handoffs from task up to its root. A task that
// is no accepted handoff's child is a root. Handles lists each bot once, root
// first: the proposer of the top handoff, then every target down to task's own.
func (s *Store) LineageHandoff(ctx context.Context, scope, task string) (handoff.Chain, error) {
	if !control.ValidID(scope) || !control.ValidID(task) {
		return handoff.Chain{}, control.ErrInvalid
	}
	var steps []handoff.Handoff
	for current := task; ; {
		h, err := handoffResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM super_handoffs WHERE scope=? AND child_task=? AND state=?", scope, current, string(handoff.StateAccepted)))
		if errors.Is(err, control.ErrNotFound) {
			break
		}
		if err != nil {
			return handoff.Chain{}, err
		}
		if steps = append(steps, h); len(steps) > maxLineageSteps {
			return handoff.Chain{}, control.ErrUnavailable
		}
		current = h.ParentTask
	}
	chain := handoff.Chain{Depth: len(steps)}
	seen := map[string]bool{}
	add := func(handle string) {
		if !seen[handle] {
			seen[handle] = true
			chain.Handles = append(chain.Handles, handle)
		}
	}
	for i := len(steps) - 1; i >= 0; i-- {
		add(steps[i].From)
		add(steps[i].To)
	}
	return chain, nil
}
