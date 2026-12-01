package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
)

var _ botmemory.Repository = (*Store)(nil)

const memoryColumns = "scope,id,owner,layer,layer_key,body,state,source,version,created_at_ms,updated_at_ms"

func scanMemory(row rowScanner) (botmemory.Entry, error) {
	var e botmemory.Entry
	var layer, state string
	var created, updated int64
	if err := row.Scan(&e.Scope, &e.ID, &e.Owner, &layer, &e.Key, &e.Text, &state, &e.Source, &e.Version, &created, &updated); err != nil {
		return botmemory.Entry{}, err
	}
	e.Layer, e.State = botmemory.Layer(layer), botmemory.State(state)
	e.CreatedAt, e.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if e.Validate() != nil {
		return botmemory.Entry{}, control.ErrUnavailable
	}
	return e, nil
}

func memoryResult(ctx context.Context, row rowScanner) (botmemory.Entry, error) {
	e, err := scanMemory(row)
	if errors.Is(err, control.ErrUnavailable) {
		return botmemory.Entry{}, err
	}
	if err != nil {
		return botmemory.Entry{}, controlStorageError(ctx, err)
	}
	return e, nil
}

func memoryRows(ctx context.Context, q rowsQuerier, query string, args ...any) ([]botmemory.Entry, error) {
	rows, err := q.QueryContext(ctx, query, args...)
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

// rowsQuerier is satisfied by *sql.DB and *sql.Tx.
type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func memoryCount(ctx context.Context, tx *sql.Tx, scope string, state botmemory.State) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, "SELECT count(*) FROM super_memories WHERE scope=? AND state=?", scope, string(state)).Scan(&n)
	return n, err
}

// memoryCapacity returns control.ErrCapacity when the scope cannot take one more
// entry in the state. Only candidate and active entries are capped.
func memoryCapacity(ctx context.Context, tx *sql.Tx, scope string, state botmemory.State) error {
	limit := 0
	switch state {
	case botmemory.StateCandidate:
		limit = botmemory.MaxCandidatesPerScope
	case botmemory.StateActive:
		limit = botmemory.MaxActivePerScope
	default:
		return nil
	}
	n, err := memoryCount(ctx, tx, scope, state)
	if err != nil {
		return controlStorageError(ctx, err)
	}
	if n >= limit {
		return control.ErrCapacity
	}
	return nil
}

// InsertMemory adds an entry, or returns the existing one with the same id. The
// lookup, the capacity check and the insert share one transaction.
func (s *Store) InsertMemory(ctx context.Context, e botmemory.Entry) (botmemory.Entry, bool, error) {
	if e.Validate() != nil || e.Version != 1 || (e.State != botmemory.StateCandidate && e.State != botmemory.StateActive) {
		return botmemory.Entry{}, false, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return botmemory.Entry{}, false, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	existing, err := memoryResult(ctx, tx.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND id=?", e.Scope, e.ID))
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, control.ErrNotFound) {
		return botmemory.Entry{}, false, err
	}
	if err = memoryCapacity(ctx, tx, e.Scope, e.State); err != nil {
		return botmemory.Entry{}, false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO super_memories("+memoryColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		e.Scope, e.ID, e.Owner, string(e.Layer), e.Key, e.Text, string(e.State), e.Source, e.Version, e.CreatedAt.UnixMilli(), e.UpdatedAt.UnixMilli()); err != nil {
		return botmemory.Entry{}, false, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return botmemory.Entry{}, false, controlStorageError(ctx, err)
	}
	return e, true, nil
}

func (s *Store) GetMemory(ctx context.Context, scope, id string) (botmemory.Entry, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return botmemory.Entry{}, control.ErrInvalid
	}
	return memoryResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND id=?", scope, id))
}

// ListMemory returns the owner's entries in one state, oldest first.
func (s *Store) ListMemory(ctx context.Context, scope, owner string, state botmemory.State) ([]botmemory.Entry, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) || !botmemory.ValidState(state) {
		return nil, control.ErrInvalid
	}
	return memoryRows(ctx, s.db, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND owner=? AND state=? ORDER BY created_at_ms, id", scope, owner, string(state))
}

// ListActiveMemory returns up to limit active entries of one layer and key.
func (s *Store) ListActiveMemory(ctx context.Context, scope string, layer botmemory.Layer, key string, limit int) ([]botmemory.Entry, error) {
	if !control.ValidID(scope) || !botmemory.ValidLayer(layer) || !botmemory.ValidKey(layer, key) || limit <= 0 {
		return nil, control.ErrInvalid
	}
	return memoryRows(ctx, s.db, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND state=? AND layer=? AND layer_key=? ORDER BY created_at_ms, id LIMIT ?",
		scope, string(botmemory.StateActive), string(layer), key, limit)
}

// SaveMemory moves an entry to a new state when the stored version is expected
// and the move is legal. Only the state, version and update time are written.
func (s *Store) SaveMemory(ctx context.Context, expected uint64, next botmemory.Entry) (botmemory.Entry, error) {
	if next.Validate() != nil || expected == 0 || next.Version != expected+1 {
		return botmemory.Entry{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return botmemory.Entry{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	old, err := memoryResult(ctx, tx.QueryRowContext(ctx, "SELECT "+memoryColumns+" FROM super_memories WHERE scope=? AND id=?", next.Scope, next.ID))
	if err != nil {
		return botmemory.Entry{}, err
	}
	if old.Owner != next.Owner {
		return botmemory.Entry{}, control.ErrDenied
	}
	if old.Version != expected || !botmemory.CanMove(old.State, next.State) {
		return botmemory.Entry{}, control.ErrConflict
	}
	if old.Layer != next.Layer || old.Key != next.Key || old.Text != next.Text || old.Source != next.Source ||
		!old.CreatedAt.Equal(next.CreatedAt) || next.UpdatedAt.Before(old.UpdatedAt) {
		return botmemory.Entry{}, control.ErrInvalid
	}
	if err = memoryCapacity(ctx, tx, next.Scope, next.State); err != nil {
		return botmemory.Entry{}, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE super_memories SET state=?,version=?,updated_at_ms=? WHERE scope=? AND id=? AND owner=? AND version=?",
		string(next.State), next.Version, next.UpdatedAt.UnixMilli(), next.Scope, next.ID, next.Owner, expected)
	if err != nil {
		return botmemory.Entry{}, controlStorageError(ctx, err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return botmemory.Entry{}, control.ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return botmemory.Entry{}, controlStorageError(ctx, err)
	}
	return next, nil
}
