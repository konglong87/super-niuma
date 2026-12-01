package bot

import (
	"context"
	"sort"
	"sync"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// fakeRepo is an in-memory Repository with the contract's semantics.
type fakeRepo struct {
	mu   sync.Mutex
	bots map[string]Bot // scope + "/" + handle
}

func newFakeRepo() *fakeRepo { return &fakeRepo{bots: map[string]Bot{}} }

func key(scope, handle string) string { return scope + "/" + handle }

func (f *fakeRepo) InsertBot(_ context.Context, b Bot) (Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.bots[key(b.Scope, b.Handle)]; ok {
		return Bot{}, control.ErrConflict
	}
	n := 0
	for _, o := range f.bots {
		if o.Scope == b.Scope {
			n++
		}
	}
	if n >= MaxBotsPerScope {
		return Bot{}, control.ErrCapacity
	}
	f.bots[key(b.Scope, b.Handle)] = b
	return b, nil
}

func (f *fakeRepo) GetBot(_ context.Context, scope, handle string) (Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.bots[key(scope, handle)]
	if !ok {
		return Bot{}, control.ErrNotFound
	}
	return b, nil
}

func (f *fakeRepo) ListBots(_ context.Context, scope, owner string, includeDisabled bool) ([]Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Bot{}
	for _, b := range f.bots {
		if b.Scope == scope && b.Owner == owner && (includeDisabled || b.Enabled) {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Handle < out[j].Handle })
	return out, nil
}

func (f *fakeRepo) SaveBot(_ context.Context, expected uint64, next Bot) (Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.bots[key(next.Scope, next.Handle)]
	if !ok {
		return Bot{}, control.ErrNotFound
	}
	if old.Owner != next.Owner {
		return Bot{}, control.ErrDenied
	}
	if old.Version != expected {
		return Bot{}, control.ErrConflict
	}
	f.bots[key(next.Scope, next.Handle)] = next
	return next, nil
}
