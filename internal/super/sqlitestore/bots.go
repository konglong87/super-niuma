package sqlitestore

import (
	"context"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
)

var _ bot.Repository = (*Store)(nil)

const botColumns = "scope,handle,owner,display_name,responsibility,profile_id,role,enabled,version,created_at_ms,updated_at_ms"

func scanBot(row rowScanner) (bot.Bot, error) {
	var b bot.Bot
	var role string
	var enabled int
	var created, updated int64
	if err := row.Scan(&b.Scope, &b.Handle, &b.Owner, &b.DisplayName, &b.Responsibility, &b.ProfileID, &role, &enabled, &b.Version, &created, &updated); err != nil {
		return bot.Bot{}, err
	}
	b.Role, b.Enabled = bot.Role(role), enabled == 1
	b.CreatedAt, b.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if b.Validate() != nil {
		return bot.Bot{}, control.ErrUnavailable
	}
	return b, nil
}

func botResult(ctx context.Context, row rowScanner) (bot.Bot, error) {
	b, err := scanBot(row)
	if errors.Is(err, control.ErrUnavailable) {
		return bot.Bot{}, err
	}
	if err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	return b, nil
}

func botEnabledInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// InsertBot adds a bot. The handle check and the per-scope cap run in the same
// transaction as the insert.
func (s *Store) InsertBot(ctx context.Context, b bot.Bot) (bot.Bot, error) {
	if b.Validate() != nil || b.Version != 1 || !b.Enabled {
		return bot.Bot{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	var taken int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_bots WHERE scope=? AND handle=?", b.Scope, b.Handle).Scan(&taken); err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	if taken != 0 {
		return bot.Bot{}, control.ErrConflict
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM super_bots WHERE scope=?", b.Scope).Scan(&count); err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	if count >= bot.MaxBotsPerScope {
		return bot.Bot{}, control.ErrCapacity
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO super_bots("+botColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		b.Scope, b.Handle, b.Owner, b.DisplayName, b.Responsibility, b.ProfileID, string(b.Role), botEnabledInt(b.Enabled), b.Version, b.CreatedAt.UnixMilli(), b.UpdatedAt.UnixMilli()); err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	return b, nil
}

func (s *Store) GetBot(ctx context.Context, scope, handle string) (bot.Bot, error) {
	if !control.ValidID(scope) || !bot.ValidHandle(handle) {
		return bot.Bot{}, control.ErrInvalid
	}
	return botResult(ctx, s.db.QueryRowContext(ctx, "SELECT "+botColumns+" FROM super_bots WHERE scope=? AND handle=?", scope, handle))
}

// ListBots returns the owner's bots in handle order.
func (s *Store) ListBots(ctx context.Context, scope, owner string, includeDisabled bool) ([]bot.Bot, error) {
	if !control.ValidID(scope) || !control.ValidID(owner) {
		return nil, control.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+botColumns+" FROM super_bots WHERE scope=? AND owner=? AND (enabled=1 OR ?) ORDER BY handle", scope, owner, includeDisabled)
	if err != nil {
		return nil, controlStorageError(ctx, err)
	}
	defer rows.Close()
	out := []bot.Bot{}
	for rows.Next() {
		b, err := scanBot(rows)
		if errors.Is(err, control.ErrUnavailable) {
			return nil, err
		}
		if err != nil {
			return nil, controlStorageError(ctx, err)
		}
		out = append(out, b)
	}
	if err = rows.Err(); err != nil {
		return nil, controlStorageError(ctx, err)
	}
	return out, nil
}

// SaveBot replaces the editable fields (display name, responsibility, profile,
// role, enabled) when the stored version is expected. Identity fields are never
// written.
func (s *Store) SaveBot(ctx context.Context, expected uint64, next bot.Bot) (bot.Bot, error) {
	if next.Validate() != nil || expected == 0 || next.Version != expected+1 {
		return bot.Bot{}, control.ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	defer tx.Rollback()
	old, err := botResult(ctx, tx.QueryRowContext(ctx, "SELECT "+botColumns+" FROM super_bots WHERE scope=? AND handle=?", next.Scope, next.Handle))
	if err != nil {
		return bot.Bot{}, err
	}
	if old.Owner != next.Owner {
		return bot.Bot{}, control.ErrDenied
	}
	if old.Version != expected {
		return bot.Bot{}, control.ErrConflict
	}
	if !next.CreatedAt.Equal(old.CreatedAt) || next.UpdatedAt.Before(old.UpdatedAt) {
		return bot.Bot{}, control.ErrInvalid
	}
	result, err := tx.ExecContext(ctx, `UPDATE super_bots SET display_name=?,responsibility=?,profile_id=?,role=?,enabled=?,version=?,updated_at_ms=? WHERE scope=? AND handle=? AND owner=? AND version=?`,
		next.DisplayName, next.Responsibility, next.ProfileID, string(next.Role), botEnabledInt(next.Enabled), next.Version, next.UpdatedAt.UnixMilli(), next.Scope, next.Handle, next.Owner, expected)
	if err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return bot.Bot{}, control.ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return bot.Bot{}, controlStorageError(ctx, err)
	}
	return next, nil
}
