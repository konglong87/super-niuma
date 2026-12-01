package prompt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// ExpandSeparator sits between a skill's body and the user's text.
const ExpandSeparator = "\n\n---\n\n"

// BotCheck reports whether a bot exists for the caller. It returns nil when it
// does and control.ErrNotFound when it does not.
type BotCheck func(ctx context.Context, p control.Principal, handle string) error

type Option func(*Service)

// WithBotCheck makes Create and Update verify the bound bot. Without it only
// the handle's format is checked.
func WithBotCheck(check BotCheck) Option {
	return func(s *Service) { s.bot = check }
}

// Service manages skills and routines on top of a Repository. Every call that
// acts for a user takes their Principal: a different owner is
// control.ErrDenied, malformed input is control.ErrInvalid, a stale version is
// control.ErrConflict.
type Service struct {
	store Repository
	now   func() time.Time
	bot   BotCheck
}

func NewService(store Repository, now func() time.Time, opts ...Option) *Service {
	if now == nil {
		now = time.Now
	}
	s := &Service{store: store, now: now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

type CreateInput struct {
	Name      string
	Kind      Kind
	BotHandle string
	Body      string
	Schedule  string
}

// UpdateInput replaces every editable field. Name, kind and owner never change.
type UpdateInput struct {
	BotHandle string
	Body      string
	Schedule  string
}

// DueRoutine is a routine with the one slot it should fire for.
type DueRoutine struct {
	Prompt Prompt
	Slot   time.Time
}

func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

func validPrincipal(p control.Principal) bool {
	return control.ValidID(p.Scope) && control.ValidID(p.Owner)
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", control.ErrUnavailable
	}
	return "prm-" + hex.EncodeToString(b[:]), nil
}

// checkBot maps an unknown bot to ErrInvalid: it is a bad input, not a missing
// prompt.
func (s *Service) checkBot(ctx context.Context, p control.Principal, handle string) error {
	if s.bot == nil || handle == "" {
		return nil
	}
	if err := s.bot(ctx, p, handle); err != nil {
		if errors.Is(err, control.ErrNotFound) {
			return control.ErrInvalid
		}
		return err
	}
	return nil
}

// normalize stores a routine's schedule in canonical form.
func normalize(pr *Prompt) error {
	if pr.Kind != KindRoutine {
		return nil
	}
	c, err := ParseCron(pr.Schedule)
	if err != nil {
		return err
	}
	pr.Schedule = c.String()
	return nil
}

// Create adds an enabled prompt at version 1.
func (s *Service) Create(ctx context.Context, p control.Principal, in CreateInput) (Prompt, error) {
	if !validPrincipal(p) {
		return Prompt{}, control.ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Prompt{}, err
	}
	now := s.clock()
	pr := Prompt{Scope: p.Scope, Owner: p.Owner, ID: id, Name: in.Name, BotHandle: in.BotHandle, Kind: in.Kind, Body: in.Body,
		Schedule: in.Schedule, Enabled: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if normalize(&pr) != nil || pr.Validate() != nil {
		return Prompt{}, control.ErrInvalid
	}
	if err = s.checkBot(ctx, p, pr.BotHandle); err != nil {
		return Prompt{}, err
	}
	return s.store.InsertPrompt(ctx, pr)
}

func (s *Service) owned(ctx context.Context, p control.Principal, id string) (Prompt, error) {
	if !validPrincipal(p) || !control.ValidID(id) {
		return Prompt{}, control.ErrInvalid
	}
	pr, err := s.store.GetPrompt(ctx, p.Scope, id)
	if err != nil {
		return Prompt{}, err
	}
	if pr.Owner != p.Owner {
		return Prompt{}, control.ErrDenied
	}
	return pr, nil
}

func (s *Service) Get(ctx context.Context, p control.Principal, id string) (Prompt, error) {
	return s.owned(ctx, p, id)
}

// GetByName looks a prompt up by its name in the caller's scope.
func (s *Service) GetByName(ctx context.Context, p control.Principal, name string) (Prompt, error) {
	if !validPrincipal(p) || !ValidName(name) {
		return Prompt{}, control.ErrInvalid
	}
	pr, err := s.store.GetPromptByName(ctx, p.Scope, name)
	if err != nil {
		return Prompt{}, err
	}
	if pr.Owner != p.Owner {
		return Prompt{}, control.ErrDenied
	}
	return pr, nil
}

// List returns the caller's prompts ordered by name. Disabled ones are left out
// unless includeDisabled is set.
func (s *Service) List(ctx context.Context, p control.Principal, includeDisabled bool) ([]Prompt, error) {
	if !validPrincipal(p) {
		return nil, control.ErrInvalid
	}
	return s.store.ListPrompts(ctx, p.Scope, p.Owner, includeDisabled)
}

// Update changes the editable fields of the prompt at the given version.
func (s *Service) Update(ctx context.Context, p control.Principal, id string, version uint64, in UpdateInput) (Prompt, error) {
	if version == 0 {
		return Prompt{}, control.ErrInvalid
	}
	pr, err := s.owned(ctx, p, id)
	if err != nil {
		return Prompt{}, err
	}
	if pr.Version != version {
		return Prompt{}, control.ErrConflict
	}
	botChanged := in.BotHandle != pr.BotHandle
	pr.BotHandle, pr.Body, pr.Schedule = in.BotHandle, in.Body, in.Schedule
	if normalize(&pr) != nil || pr.Validate() != nil {
		return Prompt{}, control.ErrInvalid
	}
	if botChanged {
		if err = s.checkBot(ctx, p, pr.BotHandle); err != nil {
			return Prompt{}, err
		}
	}
	return s.save(ctx, version, pr)
}

// SetEnabled enables or disables the prompt at the given version.
func (s *Service) SetEnabled(ctx context.Context, p control.Principal, id string, version uint64, enabled bool) (Prompt, error) {
	if version == 0 {
		return Prompt{}, control.ErrInvalid
	}
	pr, err := s.owned(ctx, p, id)
	if err != nil {
		return Prompt{}, err
	}
	if pr.Version != version {
		return Prompt{}, control.ErrConflict
	}
	pr.Enabled = enabled
	return s.save(ctx, version, pr)
}

func (s *Service) save(ctx context.Context, version uint64, pr Prompt) (Prompt, error) {
	pr.Version, pr.UpdatedAt = version+1, s.clock()
	if pr.UpdatedAt.Before(pr.CreatedAt) {
		pr.UpdatedAt = pr.CreatedAt
	}
	return s.store.SavePrompt(ctx, version, pr)
}

// Due returns the enabled routines of the scope that have a slot to fire at
// now, each with only its latest slot in (LastSlot, now]; earlier missed slots
// are not replayed. A routine that never fired counts from its creation time.
// Slots are wall-clock times in now's location, so callers pass
// time.Now().In(loc). The result is ordered by slot, then name.
func (s *Service) Due(ctx context.Context, scope string, now time.Time) ([]DueRoutine, error) {
	if !control.ValidID(scope) || now.IsZero() {
		return nil, control.ErrInvalid
	}
	routines, err := s.store.ListRoutines(ctx, scope)
	if err != nil {
		return nil, err
	}
	out := []DueRoutine{}
	for _, r := range routines {
		if !r.Enabled || r.Kind != KindRoutine {
			continue
		}
		c, err := ParseCron(r.Schedule)
		if err != nil {
			return nil, control.ErrUnavailable
		}
		base := r.CreatedAt
		if !r.LastSlot.IsZero() {
			base = r.LastSlot
		}
		if slot, ok := c.Last(base, now); ok {
			out = append(out, DueRoutine{Prompt: r, Slot: slot})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Slot.Equal(out[j].Slot) {
			return out[i].Slot.Before(out[j].Slot)
		}
		return out[i].Prompt.Name < out[j].Prompt.Name
	})
	return out, nil
}

// MarkFired records that the routine fired for slot. It succeeds once per slot:
// the stored version must still be expectedVersion and slot must be later than
// the last fired one, so of two processes racing on the same slot exactly one
// gets nil and the other control.ErrConflict. The slot must be a real slot of
// the routine's schedule (in the slot's own location) that is not in the
// future and not before the routine's creation.
func (s *Service) MarkFired(ctx context.Context, id string, slot time.Time, expectedVersion uint64) (Prompt, error) {
	if !control.ValidID(id) || expectedVersion == 0 || slot.IsZero() {
		return Prompt{}, control.ErrInvalid
	}
	at := s.clock()
	if slot.After(at) {
		return Prompt{}, control.ErrInvalid
	}
	pr, err := s.store.GetPromptByID(ctx, id)
	if err != nil {
		return Prompt{}, err
	}
	if pr.Kind != KindRoutine {
		return Prompt{}, control.ErrInvalid
	}
	c, err := ParseCron(pr.Schedule)
	if err != nil {
		return Prompt{}, control.ErrUnavailable
	}
	if !slot.After(pr.CreatedAt) || !c.Matches(slot) {
		return Prompt{}, control.ErrInvalid
	}
	return s.store.MarkPromptFired(ctx, id, slot.UTC().Truncate(time.Millisecond), expectedVersion, at)
}

// Expand returns the named skill's body, a separator, then text. The skill
// must be the caller's, enabled and of kind skill. The whole result must fit in
// MaxExpandedBytes: a longer one is control.ErrInvalid, never truncated.
func (s *Service) Expand(ctx context.Context, p control.Principal, name, text string) (string, error) {
	pr, err := s.GetByName(ctx, p, name)
	if err != nil {
		return "", err
	}
	if pr.Kind != KindSkill {
		return "", control.ErrInvalid
	}
	if !pr.Enabled {
		return "", control.ErrNotFound
	}
	return ExpandBody(pr.Body, text)
}

// ExpandBody joins a skill body and user text. Blank or non-UTF-8 text and a
// result over MaxExpandedBytes are control.ErrInvalid.
func ExpandBody(body, text string) (string, error) {
	if !nonBlank(text) || !utf8.ValidString(text) {
		return "", control.ErrInvalid
	}
	out := body + ExpandSeparator + text
	if len(out) > MaxExpandedBytes {
		return "", control.ErrInvalid
	}
	return out, nil
}
