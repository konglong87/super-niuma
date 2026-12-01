package task

import (
	"context"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// Service applies the state machine on top of a Repository. Every write takes
// the caller's Principal and the version it last saw; a different owner is
// control.ErrDenied, a stale version or a move the table forbids is
// control.ErrConflict, malformed input is control.ErrInvalid.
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

type CreateInput struct {
	ID    string
	Title string
}

func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

func validPrincipal(p control.Principal) bool {
	return control.ValidID(p.Scope) && control.ValidID(p.Owner)
}

func (s *Service) Create(ctx context.Context, p control.Principal, in CreateInput) (Task, error) {
	now := s.clock()
	t := Task{ID: in.ID, Scope: p.Scope, Owner: p.Owner, Title: in.Title, State: Recorded, Version: 1, CreatedAt: now, UpdatedAt: now}
	ev := Event{TaskID: in.ID, Seq: 1, To: Recorded, Actor: p.Owner, At: now}
	if !validPrincipal(p) || t.Validate() != nil || ev.Validate() != nil {
		return Task{}, control.ErrInvalid
	}
	return s.store.InsertTask(ctx, t, ev)
}

func (s *Service) owned(ctx context.Context, p control.Principal, id string) (Task, error) {
	if !validPrincipal(p) || !control.ValidID(id) {
		return Task{}, control.ErrInvalid
	}
	t, err := s.store.GetTask(ctx, p.Scope, id)
	if err != nil {
		return Task{}, err
	}
	if t.Owner != p.Owner {
		return Task{}, control.ErrDenied
	}
	return t, nil
}

func (s *Service) Get(ctx context.Context, p control.Principal, id string) (Task, error) {
	return s.owned(ctx, p, id)
}

// Events returns the task's transitions in order.
func (s *Service) Events(ctx context.Context, p control.Principal, id string) ([]Event, error) {
	if _, err := s.owned(ctx, p, id); err != nil {
		return nil, err
	}
	return s.store.TaskEvents(ctx, p.Scope, id)
}

// Assignments returns every recorded routing decision in attempt order.
func (s *Service) Assignments(ctx context.Context, p control.Principal, id string) ([]Assignment, error) {
	if _, err := s.owned(ctx, p, id); err != nil {
		return nil, err
	}
	return s.store.TaskAssignments(ctx, p.Scope, id)
}

// ListByState returns the principal's tasks that are in any of the states,
// least recently updated first, at most limit of them (1..MaxListTasks).
func (s *Service) ListByState(ctx context.Context, p control.Principal, limit int, want ...State) ([]Task, error) {
	return s.list(ctx, p, time.Time{}, limit, want)
}

// ListUpdatedSince is ListByState restricted to tasks updated at or after since.
func (s *Service) ListUpdatedSince(ctx context.Context, p control.Principal, since time.Time, limit int, want ...State) ([]Task, error) {
	return s.list(ctx, p, since, limit, want)
}

func (s *Service) list(ctx context.Context, p control.Principal, since time.Time, limit int, want []State) ([]Task, error) {
	if !validPrincipal(p) || limit < 1 || limit > MaxListTasks || len(want) == 0 || len(want) > len(states) {
		return nil, control.ErrInvalid
	}
	for _, st := range want {
		if !ValidState(st) {
			return nil, control.ErrInvalid
		}
	}
	return s.store.ListTasksByState(ctx, p.Scope, p.Owner, want, since, limit)
}

// decide edits the working copy's counters and names the target state. When
// the target is Routed it also returns the assignment to record.
type decide func(t *Task) (State, *Assignment, error)

// change is the only write path. only, when set, pins the source state for
// methods whose target several states could otherwise reach.
func (s *Service) change(ctx context.Context, p control.Principal, id string, version uint64, reason string, only State, decide decide) (Task, error) {
	if version == 0 || !ValidReason(reason) {
		return Task{}, control.ErrInvalid
	}
	t, err := s.owned(ctx, p, id)
	if err != nil {
		return Task{}, err
	}
	if t.Version != version || (only != "" && t.State != only) {
		return Task{}, control.ErrConflict
	}
	from := t.State
	to, a, err := decide(&t)
	if err != nil {
		return Task{}, err
	}
	if !CanTransition(from, to) {
		return Task{}, control.ErrConflict
	}
	now := s.clock()
	t.State, t.Version, t.UpdatedAt = to, version+1, now
	if to == Routed {
		t.Attempt++
		if a == nil {
			return Task{}, control.ErrInvalid
		}
		rec := cloneAssignment(*a)
		rec.TaskID, rec.Attempt, rec.DecidedAt = id, t.Attempt, now
		if err = rec.Validate(); err != nil {
			return Task{}, err
		}
		a, t.Assignee = &rec, rec.Assignee
	} else {
		a = nil
	}
	ev := Event{TaskID: id, Seq: t.Version, From: from, To: to, Attempt: t.Attempt, Actor: p.Owner, Reason: reason, At: now}
	return s.store.SaveTask(ctx, version, t, ev, a)
}

// cloneAssignment copies the slices and makes them non-nil so callers cannot
// alias stored data and an empty list round-trips as an empty list.
func cloneAssignment(a Assignment) Assignment {
	a.Candidates = append([]string{}, a.Candidates...)
	a.Excluded = append([]string{}, a.Excluded...)
	return a
}

func moveTo(state State) decide {
	return func(*Task) (State, *Assignment, error) { return state, nil, nil }
}

// Route sends a recorded task to an assignee. The decision and the transition
// commit together.
func (s *Service) Route(ctx context.Context, p control.Principal, id string, version uint64, a Assignment) (Task, error) {
	return s.change(ctx, p, id, version, a.Reason, Recorded, func(*Task) (State, *Assignment, error) { return Routed, &a, nil })
}

func (s *Service) Start(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, Routed, moveTo(Running))
}

func (s *Service) SubmitForReview(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, Running, moveTo(NeedsReview))
}

func (s *Service) BeginReview(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, NeedsReview, moveTo(InReview))
}

func (s *Service) Complete(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, InReview, moveTo(Done))
}

// RequestChanges sends reviewed work back. Within MaxReviewCycles it needs the
// next Assignment; past it the task is blocked and next is ignored.
func (s *Service) RequestChanges(ctx context.Context, p control.Principal, id string, version uint64, reason string, next Assignment) (Task, error) {
	return s.change(ctx, p, id, version, reason, InReview, func(t *Task) (State, *Assignment, error) {
		if t.ReviewCycles >= MaxReviewCycles {
			return Blocked, nil, nil
		}
		t.ReviewCycles++
		return Routed, &next, nil
	})
}

// Fail records a definite failure of the running attempt. Failures whose
// outcome is unknown must not come here; the caller blocks the task instead.
// The attempt that failed is excluded from the next one: next.Excluded must
// name the previous assignee. When MaxAttempts is reached the task is blocked
// and next is ignored.
func (s *Service) Fail(ctx context.Context, p control.Principal, id string, version uint64, reason string, next Assignment) (Task, error) {
	return s.change(ctx, p, id, version, reason, Running, func(t *Task) (State, *Assignment, error) {
		t.Failures++
		if t.Failures >= MaxAttempts {
			return Blocked, nil, nil
		}
		if !contains(next.Excluded, t.Assignee) {
			return "", nil, control.ErrInvalid
		}
		return Routed, &next, nil
	})
}

// Block parks a task that cannot proceed, from any state the table allows.
func (s *Service) Block(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, "", moveTo(Blocked))
}

// Unblock is the manual release of a blocked task. It refills the failure and
// review budgets and needs a fresh Assignment.
func (s *Service) Unblock(ctx context.Context, p control.Principal, id string, version uint64, reason string, next Assignment) (Task, error) {
	return s.change(ctx, p, id, version, reason, Blocked, func(t *Task) (State, *Assignment, error) {
		t.Failures, t.ReviewCycles = 0, 0
		return Routed, &next, nil
	})
}

func (s *Service) Wait(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, Recorded, moveTo(Waiting))
}

func (s *Service) Resume(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, Waiting, moveTo(Recorded))
}

func (s *Service) Cancel(ctx context.Context, p control.Principal, id string, version uint64, reason string) (Task, error) {
	return s.change(ctx, p, id, version, reason, "", moveTo(Cancelled))
}
