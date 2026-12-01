// Package prompt owns Super skills and routines. A skill is a named text a
// user can expand in front of their own text; a routine is a skill-like text
// bound to a bot and a cron schedule that a background loop turns into tasks.
// It is a feature package: it depends only on the standard library and kernel
// packages, never on storage or wiring.
package prompt

import (
	"context"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

type Kind string

const (
	KindSkill   Kind = "skill"
	KindRoutine Kind = "routine"

	// MaxBodyBytes bounds a skill or routine text.
	MaxBodyBytes = 8 * 1024
	// MaxExpandedBytes bounds the result of expanding a skill in front of user text.
	MaxExpandedBytes = 8 * 1024
	// MaxPromptsPerScope bounds one scope's skills and routines, disabled ones included.
	MaxPromptsPerScope = 128
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// ValidName reports whether s is a legal skill or routine name. Names share the
// bot handle format, so a bound bot handle is checked with the same pattern.
func ValidName(s string) bool { return namePattern.MatchString(s) }

func ValidKind(k Kind) bool { return k == KindSkill || k == KindRoutine }

// Prompt is one skill or routine. Name is its identity inside Scope; ID is a
// scope-independent unique key. Neither, nor Kind or Owner, ever changes.
// Skills may name a bot; routines must, and carry a Schedule. LastSlot is the
// latest cron slot already fired, zero when none has.
type Prompt struct {
	Scope     string    `json:"scope"`
	Owner     string    `json:"owner"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	BotHandle string    `json:"bot_handle,omitempty"`
	Kind      Kind      `json:"kind"`
	Body      string    `json:"body"`
	Schedule  string    `json:"schedule,omitempty"`
	Enabled   bool      `json:"enabled"`
	Version   uint64    `json:"version"`
	LastSlot  time.Time `json:"last_slot,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Repository is the durable port. Reads by scope never see another scope's
// rows: they are control.ErrNotFound. InsertPrompt returns control.ErrConflict
// when the name is taken in the scope (whoever owns it) and control.ErrCapacity
// when the scope already holds MaxPromptsPerScope prompts. SavePrompt is a
// version CAS that replaces only the editable fields (bot, body, schedule,
// enabled): control.ErrConflict when the stored version is not expected,
// control.ErrDenied when the owner differs. ListPrompts returns the owner's
// prompts ordered by name; ListRoutines returns every enabled routine of the
// scope, all owners, ordered by name. MarkPromptFired is one atomic CAS: it
// succeeds only when the stored version is expected and slot is later than
// the stored LastSlot; otherwise it is control.ErrConflict.
type Repository interface {
	InsertPrompt(context.Context, Prompt) (Prompt, error)
	GetPrompt(ctx context.Context, scope, id string) (Prompt, error)
	GetPromptByName(ctx context.Context, scope, name string) (Prompt, error)
	GetPromptByID(ctx context.Context, id string) (Prompt, error)
	ListPrompts(ctx context.Context, scope, owner string, includeDisabled bool) ([]Prompt, error)
	ListRoutines(ctx context.Context, scope string) ([]Prompt, error)
	SavePrompt(ctx context.Context, expected uint64, next Prompt) (Prompt, error)
	MarkPromptFired(ctx context.Context, id string, slot time.Time, expected uint64, at time.Time) (Prompt, error)
}

// validBody accepts valid UTF-8 up to max bytes, without control or
// line-separator characters other than "\n" and "\t".
func validBody(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

func nonBlank(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// Validate checks a record's own invariants.
func (p Prompt) Validate() error {
	if !control.ValidID(p.Scope) || !control.ValidID(p.Owner) || !control.ValidID(p.ID) || !ValidName(p.Name) || !ValidKind(p.Kind) ||
		!nonBlank(p.Body) || !validBody(p.Body, MaxBodyBytes) || p.Version == 0 || p.CreatedAt.IsZero() || p.UpdatedAt.Before(p.CreatedAt) {
		return control.ErrInvalid
	}
	if p.BotHandle != "" && !ValidName(p.BotHandle) {
		return control.ErrInvalid
	}
	switch p.Kind {
	case KindSkill:
		if p.Schedule != "" || !p.LastSlot.IsZero() {
			return control.ErrInvalid
		}
	case KindRoutine:
		if p.BotHandle == "" {
			return control.ErrInvalid
		}
		if _, err := ParseCron(p.Schedule); err != nil {
			return err
		}
		if !p.LastSlot.IsZero() && p.LastSlot.Before(p.CreatedAt) {
			return control.ErrInvalid
		}
	}
	return nil
}
