package task_test

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// memRepo is an in-memory Repository with the same CAS and scoping rules the
// durable one enforces.
type memRepo struct {
	mu          sync.Mutex
	tasks       map[string]task.Task
	events      map[string][]task.Event
	assignments map[string][]task.Assignment
}

func newMemRepo() *memRepo {
	return &memRepo{tasks: map[string]task.Task{}, events: map[string][]task.Event{}, assignments: map[string][]task.Assignment{}}
}

func key(scope, id string) string { return scope + "/" + id }

func (m *memRepo) InsertTask(_ context.Context, t task.Task, e task.Event) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(t.Scope, t.ID)
	if _, ok := m.tasks[k]; ok {
		return task.Task{}, control.ErrConflict
	}
	m.tasks[k], m.events[k] = t, []task.Event{e}
	return t, nil
}

func (m *memRepo) GetTask(_ context.Context, scope, id string) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[key(scope, id)]
	if !ok {
		return task.Task{}, control.ErrNotFound
	}
	return t, nil
}

func (m *memRepo) SaveTask(_ context.Context, expected uint64, next task.Task, e task.Event, a *task.Assignment) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key(next.Scope, next.ID)
	old, ok := m.tasks[k]
	if !ok {
		return task.Task{}, control.ErrNotFound
	}
	if old.Version != expected {
		return task.Task{}, control.ErrConflict
	}
	if old.Owner != next.Owner {
		return task.Task{}, control.ErrDenied
	}
	m.tasks[k] = next
	m.events[k] = append(m.events[k], e)
	if a != nil {
		m.assignments[k] = append(m.assignments[k], *a)
	}
	return next, nil
}

func (m *memRepo) TaskEvents(_ context.Context, scope, id string) ([]task.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]task.Event{}, m.events[key(scope, id)]...), nil
}

func (m *memRepo) TaskAssignments(_ context.Context, scope, id string) ([]task.Assignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]task.Assignment{}, m.assignments[key(scope, id)]...), nil
}

func (m *memRepo) ListTasksByState(_ context.Context, scope, owner string, states []task.State, since time.Time, limit int) ([]task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []task.Task{}
	for _, t := range m.tasks {
		if t.Scope != scope || t.Owner != owner || t.UpdatedAt.Before(since) {
			continue
		}
		for _, s := range states {
			if t.State == s {
				out = append(out, t)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
