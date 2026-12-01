package sqlitestore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/prompt"
)

var _ prompt.Repository = (*Store)(nil)

const promptColumns = "scope,id,owner,name,kind,bot_handle,body,schedule,enabled,version,last_slot_ms,created_at_ms,updated_at_ms"

func scanPrompt(row rowScanner) (prompt.Prompt, error) {
	var p prompt.Prompt
	var kind string
	var enabled int
	var lastSlot sql.NullInt64
	var created, updated int64
	if err := row.Scan(&p.Scope, &p.ID, &p.Owner, &p.Name, &kind, &p.BotHandle, &p.Body, &p.Schedule, &enabled, &p.Version, &lastSlot, &created, &updated); err != nil {
		return prompt.Prompt{}, err
	}
	p.Kind, p.Enabled = prompt.Kind(kind), enabled == 1
	if lastSlot.Valid {
		p.LastSlot = time.UnixMilli(lastSlot.Int64).UTC()
	}
	p.CreatedAt, p.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if p.Validate() != nil {
		return prompt.Prompt{}, control.ErrUnavailable
	}
	return p, nil
}

func promptResult(ctx context.Context, row rowScanner) (prompt.Prompt, error) {
	p, err := scanPrompt(row)
	if errors.Is(err, control.ErrUnavailable) {
		return prompt.Prompt{}, err
	}
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	return p, nil
}

func promptEnabledInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func promptSlotArg(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

// InsertPrompt adds a prompt. The name check and the per-scope cap run in the
// same transaction as the insert.
func (s *Store) InsertPrompt(ctx context.Context, p prompt.Prompt) (prompt.Prompt, error) {
	if p.Validate() != nil || p.Version != 1 || !p.Enabled || !p.LastSlot.IsZero() {
		return prompt.Prompt{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	var taken int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_prompts WHERE (scope=? AND name=?) OR id=?", p.Scope, p.Name, p.ID).Scan(&taken); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	if taken != 0 {
		return prompt.Prompt{}, control.ErrConflict
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_prompts WHERE scope=?", p.Scope).Scan(&count); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	if count >= prompt.MaxPromptsPerScope {
		return prompt.Prompt{}, control.ErrCapacity
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO super_prompts("+promptColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)",
		p.Scope, p.ID, p.Owner, p.Name, string(p.Kind), p.BotHandle, p.Body, p.Schedule, promptEnabledInt(p.Enabled), p.Version,
		promptSlotArg(p.LastSlot), p.CreatedAt.UnixMilli(), p.UpdatedAt.UnixMilli()); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	return p, nil
}

func (s *Store) GetPrompt(ctx context.Context, scope, id string) (prompt.Prompt, error) {
	if !control.ValidID(scope) || !control.ValidID(id) {
		return prompt.Prompt{}, control.ErrInvalid
	}
	return promptResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE scope=? AND id=?", scope, id))
}

func (s *Store) GetPromptByName(ctx context.Context, scope, name string) (prompt.Prompt, error) {
	if !control.ValidID(scope) || !prompt.ValidName(name) {
		return prompt.Prompt{}, control.ErrInvalid
	}
	return promptResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE scope=? AND name=?", scope, name))
}

// GetPromptByID reads one prompt without a scope. It is for the background
// loop, which only holds the id of a routine Due returned.
func (s *Store) GetPromptByID(ctx context.Context, id string) (prompt.Prompt, error) {
	if !control.ValidID(id) {
		return prompt.Prompt{}, control.ErrInvalid
	}
	return promptResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE id=?", id))
}

func (s *Store) queryPrompts(ctx context.Context, query string, args ...any) ([]prompt.Prompt, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []prompt.Prompt{}
	for rows.Next() {
		p, err := scanPrompt(rows)
		if errors.Is(err, control.ErrUnavailable) {
			return nil, err
		}
		if err != nil {
			return nil, controlStorageError(ctx, err)
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// ListPrompts returns the owner's prompts in name order.
func (s *Store) ListPrompts(ctx context.Context, scope, owner string, includeDisabled bool) ([]prompt.Prompt, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	return s.queryPrompts(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE scope=? AND owner=? AND (enabled=1 OR ?) ORDER BY name", scope, owner, includeDisabled)
}

// ListRoutines returns the scope's enabled routines, every owner's, in name order.
func (s *Store) ListRoutines(ctx context.Context, scope string) ([]prompt.Prompt, error) {
	if !control.ValidID(scope) {
		return nil, control.ErrInvalid
	}
	return s.queryPrompts(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE scope=? AND kind=? AND enabled=1 ORDER BY name", scope, string(prompt.KindRoutine))
}

// SavePrompt replaces the editable fields (bot, body, schedule, enabled) when
// the stored version is expected. Identity fields and the fired slot are never
// written here.
func (s *Store) SavePrompt(ctx context.Context, expected uint64, next prompt.Prompt) (prompt.Prompt, error) {
	if next.Validate() != nil || expected == 0 || next.Version != expected+1 {
		return prompt.Prompt{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	old, err := promptResult(ctx, tx.QueryRowContext(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE scope=? AND id=?", next.Scope, next.ID))
	if err != nil {
		return prompt.Prompt{}, err
	}
	if old.Owner != next.Owner {
		return prompt.Prompt{}, control.ErrDenied
	}
	if old.Version != expected {
		return prompt.Prompt{}, control.ErrConflict
	}
	if old.Name != next.Name || old.Kind != next.Kind || !next.CreatedAt.Equal(old.CreatedAt) || !next.LastSlot.Equal(old.LastSlot) || next.UpdatedAt.Before(old.UpdatedAt) {
		return prompt.Prompt{}, control.ErrInvalid
	}
	result, err := tx.ExecContext(ctx, `UPDATE super_prompts SET bot_handle=?,body=?,schedule=?,enabled=?,version=?,updated_at_ms=? WHERE scope=? AND id=? AND owner=? AND version=?`,
		next.BotHandle, next.Body, next.Schedule, promptEnabledInt(next.Enabled), next.Version, next.UpdatedAt.UnixMilli(), next.Scope, next.ID, next.Owner, expected)
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return prompt.Prompt{}, control.ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	return next, nil
}

// MarkPromptFired records slot as fired in one guarded UPDATE: the version must
// be expected, the routine enabled and slot later than the stored one. Any
// other outcome is control.ErrConflict (or ErrNotFound for an unknown id), so a
// slot fires at most once however many processes race.
func (s *Store) MarkPromptFired(ctx context.Context, id string, slot time.Time, expected uint64, at time.Time) (prompt.Prompt, error) {
	if !control.ValidID(id) || slot.IsZero() || expected == 0 {
		return prompt.Prompt{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	old, err := promptResult(ctx, tx.QueryRowContext(ctx, "SELECT "+promptColumns+" FROM super_prompts WHERE id=?", id))
	if err != nil {
		return prompt.Prompt{}, err
	}
	if old.Kind != prompt.KindRoutine || !old.Enabled || old.Version != expected || !slot.After(old.LastSlot) || !slot.After(old.CreatedAt) {
		return prompt.Prompt{}, control.ErrConflict
	}
	next := old
	next.LastSlot, next.Version, next.UpdatedAt = slot.UTC().Truncate(time.Millisecond), expected+1, at.UTC().Truncate(time.Millisecond)
	if next.UpdatedAt.Before(old.UpdatedAt) {
		next.UpdatedAt = old.UpdatedAt
	}
	result, err := tx.ExecContext(ctx, `UPDATE super_prompts SET last_slot_ms=?,version=?,updated_at_ms=? WHERE id=? AND version=? AND (last_slot_ms IS NULL OR last_slot_ms<?)`,
		next.LastSlot.UnixMilli(), next.Version, next.UpdatedAt.UnixMilli(), id, expected, next.LastSlot.UnixMilli())
	if err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return prompt.Prompt{}, control.ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return prompt.Prompt{}, controlStorageError(ctx, err)
	}
	return next, nil
}
