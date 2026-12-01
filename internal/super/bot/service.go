package bot

import (
	"context"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// ProfileCheck reports whether a platform profile exists for the caller. It
// returns nil when it does and control.ErrNotFound when it does not.
type ProfileCheck func(ctx context.Context, p control.Principal, profileID string) error

type Option func(*Service)

// WithProfileCheck makes Create and Update verify the bot's profile. Without it
// only the profile id's format is checked.
func WithProfileCheck(check ProfileCheck) Option {
	return func(s *Service) { s.profile = check }
}

// Service manages the roster on top of a Repository. Every call takes the
// caller's Principal: a different owner is control.ErrDenied, malformed input is
// control.ErrInvalid, a stale version is control.ErrConflict.
type Service struct {
	store   Repository
	now     func() time.Time
	profile ProfileCheck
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
	Handle         string
	DisplayName    string
	Responsibility string
	ProfileID      string
	Role           Role
}

// UpdateInput replaces every editable field. The handle is the key, so it can
// never change.
type UpdateInput struct {
	DisplayName    string
	Responsibility string
	ProfileID      string
	Role           Role
}

func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

func validPrincipal(p control.Principal) bool {
	return control.ValidID(p.Scope) && control.ValidID(p.Owner)
}

// checkProfile maps an unknown profile to ErrInvalid: it is a bad input, not a
// missing bot.
func (s *Service) checkProfile(ctx context.Context, p control.Principal, profileID string) error {
	if s.profile == nil {
		return nil
	}
	if err := s.profile(ctx, p, profileID); err != nil {
		if errors.Is(err, control.ErrNotFound) {
			return control.ErrInvalid
		}
		return err
	}
	return nil
}

// Create adds an enabled bot at version 1.
func (s *Service) Create(ctx context.Context, p control.Principal, in CreateInput) (Bot, error) {
	now := s.clock()
	b := Bot{Scope: p.Scope, Owner: p.Owner, Handle: in.Handle, DisplayName: in.DisplayName, Responsibility: in.Responsibility,
		ProfileID: in.ProfileID, Role: in.Role, Enabled: true, Version: 1, CreatedAt: now, UpdatedAt: now}
	if !validPrincipal(p) || b.Validate() != nil {
		return Bot{}, control.ErrInvalid
	}
	if err := s.checkProfile(ctx, p, b.ProfileID); err != nil {
		return Bot{}, err
	}
	return s.store.InsertBot(ctx, b)
}

func (s *Service) owned(ctx context.Context, p control.Principal, handle string) (Bot, error) {
	if !validPrincipal(p) || !ValidHandle(handle) {
		return Bot{}, control.ErrInvalid
	}
	b, err := s.store.GetBot(ctx, p.Scope, handle)
	if err != nil {
		return Bot{}, err
	}
	if b.Owner != p.Owner {
		return Bot{}, control.ErrDenied
	}
	return b, nil
}

func (s *Service) Get(ctx context.Context, p control.Principal, handle string) (Bot, error) {
	return s.owned(ctx, p, handle)
}

// List returns the caller's bots ordered by handle. Disabled bots are left out
// unless includeDisabled is set.
func (s *Service) List(ctx context.Context, p control.Principal, includeDisabled bool) ([]Bot, error) {
	if !validPrincipal(p) {
		return nil, control.ErrInvalid
	}
	return s.store.ListBots(ctx, p.Scope, p.Owner, includeDisabled)
}

// Update changes the editable fields of the bot at the given version.
func (s *Service) Update(ctx context.Context, p control.Principal, handle string, version uint64, in UpdateInput) (Bot, error) {
	if version == 0 {
		return Bot{}, control.ErrInvalid
	}
	b, err := s.owned(ctx, p, handle)
	if err != nil {
		return Bot{}, err
	}
	if b.Version != version {
		return Bot{}, control.ErrConflict
	}
	profileChanged := in.ProfileID != b.ProfileID
	b.DisplayName, b.Responsibility, b.ProfileID, b.Role = in.DisplayName, in.Responsibility, in.ProfileID, in.Role
	if b.Validate() != nil {
		return Bot{}, control.ErrInvalid
	}
	if profileChanged {
		if err = s.checkProfile(ctx, p, b.ProfileID); err != nil {
			return Bot{}, err
		}
	}
	return s.save(ctx, version, b)
}

// SetEnabled enables or disables the bot at the given version. Disabled bots
// stay in the roster but are left out of the default listing.
func (s *Service) SetEnabled(ctx context.Context, p control.Principal, handle string, version uint64, enabled bool) (Bot, error) {
	if version == 0 {
		return Bot{}, control.ErrInvalid
	}
	b, err := s.owned(ctx, p, handle)
	if err != nil {
		return Bot{}, err
	}
	if b.Version != version {
		return Bot{}, control.ErrConflict
	}
	b.Enabled = enabled
	return s.save(ctx, version, b)
}

func (s *Service) save(ctx context.Context, version uint64, b Bot) (Bot, error) {
	b.Version, b.UpdatedAt = version+1, s.clock()
	if b.UpdatedAt.Before(b.CreatedAt) {
		b.UpdatedAt = b.CreatedAt
	}
	return s.store.SaveBot(ctx, version, b)
}
