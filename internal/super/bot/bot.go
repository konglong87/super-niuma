// Package bot owns the Super bot roster: the named workers and reviewers a
// scope's tasks can be assigned to. It is a feature package: it depends only on
// the standard library and kernel packages, never on storage or wiring.
package bot

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

type Role string

const (
	RoleWorker   Role = "worker"
	RoleReviewer Role = "reviewer"

	// MaxResponsibilityBytes bounds the text handed to the dispatch model.
	MaxResponsibilityBytes = 1000
	MaxDisplayNameBytes    = 64
	// MaxBotsPerScope bounds one scope's roster, disabled bots included. It stays
	// within task.MaxHandles, the most candidates one assignment can name.
	MaxBotsPerScope = 32
)

var handlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// ValidHandle reports whether s is a legal bot handle.
func ValidHandle(s string) bool { return handlePattern.MatchString(s) }

func ValidRole(r Role) bool { return r == RoleWorker || r == RoleReviewer }

// Bot is one roster entry. Handle is its identity inside Scope and never
// changes. Responsibility is shown to the dispatch model, so it must say what
// the bot is for. ProfileID names the platform profile its Runs use.
type Bot struct {
	Scope          string    `json:"scope"`
	Owner          string    `json:"owner"`
	Handle         string    `json:"handle"`
	DisplayName    string    `json:"display_name"`
	Responsibility string    `json:"responsibility"`
	ProfileID      string    `json:"profile_id"`
	Role           Role      `json:"role"`
	Enabled        bool      `json:"enabled"`
	Version        uint64    `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Repository is the durable port. Reads are scoped: another scope's bot is
// control.ErrNotFound. InsertBot returns control.ErrConflict when the handle is
// taken in the scope (whoever owns it) and control.ErrCapacity when the scope
// already holds MaxBotsPerScope bots. SaveBot is a version CAS that replaces only
// the editable fields: it returns control.ErrConflict when the stored version is
// not expected and control.ErrDenied when the owner differs. ListBots returns the
// owner's bots ordered by handle.
type Repository interface {
	InsertBot(context.Context, Bot) (Bot, error)
	GetBot(ctx context.Context, scope, handle string) (Bot, error)
	ListBots(ctx context.Context, scope, owner string, includeDisabled bool) ([]Bot, error)
	SaveBot(ctx context.Context, expected uint64, next Bot) (Bot, error)
}

// validText accepts valid UTF-8 without control or line-separator characters.
// When newlines is set a plain "\n" is also allowed.
func validText(s string, max int, newlines bool) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\n' && newlines {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

func validDisplayName(s string) bool {
	return strings.TrimSpace(s) != "" && validText(s, MaxDisplayNameBytes, false)
}

func validResponsibility(s string) bool {
	return strings.TrimSpace(s) != "" && validText(s, MaxResponsibilityBytes, true)
}

// Validate checks a bot record's own invariants.
func (b Bot) Validate() error {
	if !control.ValidID(b.Scope) || !control.ValidID(b.Owner) || !ValidHandle(b.Handle) || !validDisplayName(b.DisplayName) ||
		!validResponsibility(b.Responsibility) || !control.ValidID(b.ProfileID) || !ValidRole(b.Role) || b.Version == 0 ||
		b.CreatedAt.IsZero() || b.UpdatedAt.Before(b.CreatedAt) {
		return control.ErrInvalid
	}
	return nil
}
