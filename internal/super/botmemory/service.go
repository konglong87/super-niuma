package botmemory

import (
	"context"
	"regexp"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// Handle format, the same as a bot handle's. The bot package is not imported:
// feature packages do not depend on each other.
var handlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

func validHandle(s string) bool { return handlePattern.MatchString(s) }

// Service reviews and recalls notes on top of a Repository. Every call that
// changes or lists entries takes the caller's Principal: a different owner is
// control.ErrDenied, malformed input is control.ErrInvalid, a stale version or an
// illegal state change is control.ErrConflict.
type Service struct {
	store Repository
	now   func() time.Time
}

func NewService(store Repository, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, now: now}
}

func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

func validPrincipal(p control.Principal) bool {
	return control.ValidID(p.Scope) && control.ValidID(p.Owner)
}

// ProposeInput is a note a bot suggests. TaskID names the task it came from.
type ProposeInput struct {
	Layer  Layer
	Key    string
	Text   string
	TaskID string
}

// AddInput is a note a person writes. Active adds it already approved.
type AddInput struct {
	Layer  Layer
	Key    string
	Text   string
	Active bool
}

func (s *Service) insert(ctx context.Context, p control.Principal, l Layer, key, text, source string, state State) (Entry, bool, error) {
	if !validPrincipal(p) {
		return Entry{}, false, control.ErrInvalid
	}
	text = NormalizeText(text)
	now := s.clock()
	e := Entry{Scope: p.Scope, Owner: p.Owner, ID: EntryID(p.Scope, l, key, text), Layer: l, Key: key, Text: text,
		State: state, Source: source, Version: 1, CreatedAt: now, UpdatedAt: now}
	if e.Validate() != nil {
		return Entry{}, false, control.ErrInvalid
	}
	return s.store.InsertMemory(ctx, e)
}

// Propose records a bot's suggestion as a candidate. When the same note already
// exists in the scope, whatever its state, that entry is returned unchanged and
// created is false: a rejected note stays rejected however often it is resent.
func (s *Service) Propose(ctx context.Context, p control.Principal, in ProposeInput) (e Entry, created bool, err error) {
	if !control.ValidID(in.TaskID) {
		return Entry{}, false, control.ErrInvalid
	}
	return s.insert(ctx, p, in.Layer, in.Key, in.Text, in.TaskID, StateCandidate)
}

// Add records a note a person wrote, as a candidate or, with Active, approved.
// Dedup works as in Propose.
func (s *Service) Add(ctx context.Context, p control.Principal, in AddInput) (e Entry, created bool, err error) {
	state := StateCandidate
	if in.Active {
		state = StateActive
	}
	return s.insert(ctx, p, in.Layer, in.Key, in.Text, "", state)
}

func (s *Service) owned(ctx context.Context, p control.Principal, id string) (Entry, error) {
	if !validPrincipal(p) || !control.ValidID(id) {
		return Entry{}, control.ErrInvalid
	}
	e, err := s.store.GetMemory(ctx, p.Scope, id)
	if err != nil {
		return Entry{}, err
	}
	if e.Owner != p.Owner {
		return Entry{}, control.ErrDenied
	}
	return e, nil
}

func (s *Service) Get(ctx context.Context, p control.Principal, id string) (Entry, error) {
	return s.owned(ctx, p, id)
}

// List returns the caller's entries in a state, oldest first.
func (s *Service) List(ctx context.Context, p control.Principal, state State) ([]Entry, error) {
	if !validPrincipal(p) || !ValidState(state) {
		return nil, control.ErrInvalid
	}
	return s.store.ListMemory(ctx, p.Scope, p.Owner, state)
}

// Approve activates a candidate, or restores an archived entry.
func (s *Service) Approve(ctx context.Context, p control.Principal, id string, version uint64) (Entry, error) {
	return s.move(ctx, p, id, version, StateActive)
}

// Reject turns a candidate down for good.
func (s *Service) Reject(ctx context.Context, p control.Principal, id string, version uint64) (Entry, error) {
	return s.move(ctx, p, id, version, StateRejected)
}

// Archive retires an active entry so it is no longer recalled.
func (s *Service) Archive(ctx context.Context, p control.Principal, id string, version uint64) (Entry, error) {
	return s.move(ctx, p, id, version, StateArchived)
}

func (s *Service) move(ctx context.Context, p control.Principal, id string, version uint64, to State) (Entry, error) {
	if version == 0 {
		return Entry{}, control.ErrInvalid
	}
	e, err := s.owned(ctx, p, id)
	if err != nil {
		return Entry{}, err
	}
	if e.Version != version || !CanMove(e.State, to) {
		return Entry{}, control.ErrConflict
	}
	e.State, e.Version, e.UpdatedAt = to, version+1, s.clock()
	if e.UpdatedAt.Before(e.CreatedAt) {
		e.UpdatedAt = e.CreatedAt
	}
	return s.store.SaveMemory(ctx, version, e)
}

// RecallKey names the bot, chat and user a Recall is for. An empty field skips
// that layer; the global layer is always read.
type RecallKey struct {
	Bot  string
	Chat string
	User string
}

// Recall returns the active entries to show a bot: global, then bot, chat and
// user, each layer oldest first with ties broken by ID. It stops at the first
// entry that would pass MaxRecallEntries entries or MaxRecallBytes of text, so
// no entry is cut short and the result is deterministic. It does not check an
// owner: notes belong to the scope.
func (s *Service) Recall(ctx context.Context, scope string, key RecallKey) ([]Entry, error) {
	keys := map[Layer]string{LayerGlobal: "", LayerBot: key.Bot, LayerChat: key.Chat, LayerUser: key.User}
	if !control.ValidID(scope) {
		return nil, control.ErrInvalid
	}
	for _, l := range Layers {
		if k := keys[l]; (k != "" || l == LayerGlobal) && !ValidKey(l, k) {
			return nil, control.ErrInvalid
		}
	}
	out := []Entry{}
	bytes := 0
	for _, l := range Layers {
		k := keys[l]
		if k == "" && l != LayerGlobal {
			continue
		}
		entries, err := s.store.ListActiveMemory(ctx, scope, l, k, MaxRecallEntries)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if len(out) == MaxRecallEntries || bytes+len(e.Text) > MaxRecallBytes {
				return out, nil
			}
			out = append(out, e)
			bytes += len(e.Text)
		}
	}
	return out, nil
}
