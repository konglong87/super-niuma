package prompt

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// fakeRepo is an in-memory Repository with the contract's semantics.
type fakeRepo struct {
	mu   sync.Mutex
	rows map[string]Prompt // by id
}

func newFakeRepo() *fakeRepo { return &fakeRepo{rows: map[string]Prompt{}} }

func (f *fakeRepo) InsertPrompt(_ context.Context, p Prompt) (Prompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, o := range f.rows {
		if o.Scope == p.Scope && o.Name == p.Name || o.ID == p.ID {
			return Prompt{}, control.ErrConflict
		}
		if o.Scope == p.Scope {
			n++
		}
	}
	if n >= MaxPromptsPerScope {
		return Prompt{}, control.ErrCapacity
	}
	f.rows[p.ID] = p
	return p, nil
}

func (f *fakeRepo) find(match func(Prompt) bool) (Prompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.rows {
		if match(p) {
			return p, nil
		}
	}
	return Prompt{}, control.ErrNotFound
}

func (f *fakeRepo) GetPrompt(_ context.Context, scope, id string) (Prompt, error) {
	return f.find(func(p Prompt) bool { return p.Scope == scope && p.ID == id })
}

func (f *fakeRepo) GetPromptByName(_ context.Context, scope, name string) (Prompt, error) {
	return f.find(func(p Prompt) bool { return p.Scope == scope && p.Name == name })
}

func (f *fakeRepo) GetPromptByID(_ context.Context, id string) (Prompt, error) {
	return f.find(func(p Prompt) bool { return p.ID == id })
}

func (f *fakeRepo) list(match func(Prompt) bool) []Prompt {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Prompt{}
	for _, p := range f.rows {
		if match(p) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (f *fakeRepo) ListPrompts(_ context.Context, scope, owner string, includeDisabled bool) ([]Prompt, error) {
	return f.list(func(p Prompt) bool { return p.Scope == scope && p.Owner == owner && (includeDisabled || p.Enabled) }), nil
}

func (f *fakeRepo) ListRoutines(_ context.Context, scope string) ([]Prompt, error) {
	return f.list(func(p Prompt) bool { return p.Scope == scope && p.Kind == KindRoutine && p.Enabled }), nil
}

func (f *fakeRepo) SavePrompt(_ context.Context, expected uint64, next Prompt) (Prompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.rows[next.ID]
	if !ok || old.Scope != next.Scope {
		return Prompt{}, control.ErrNotFound
	}
	if old.Owner != next.Owner {
		return Prompt{}, control.ErrDenied
	}
	if old.Version != expected {
		return Prompt{}, control.ErrConflict
	}
	f.rows[next.ID] = next
	return next, nil
}

func (f *fakeRepo) MarkPromptFired(_ context.Context, id string, slot time.Time, expected uint64, at time.Time) (Prompt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.rows[id]
	if !ok {
		return Prompt{}, control.ErrNotFound
	}
	if !old.Enabled || old.Version != expected || !slot.After(old.LastSlot) {
		return Prompt{}, control.ErrConflict
	}
	old.LastSlot, old.Version, old.UpdatedAt = slot, expected+1, at
	f.rows[id] = old
	return old, nil
}
