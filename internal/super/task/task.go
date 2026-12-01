// Package task owns the Super task lifecycle: an explicit state machine, the
// per-attempt assignment decision record and an append-only transition log.
// It is a kernel package: it depends only on other kernel packages and ports,
// never on storage, routing or application wiring.
package task

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
)

type State string
type Basis string

const (
	Recorded    State = "recorded"
	Routed      State = "routed"
	Running     State = "running"
	NeedsReview State = "needs_review"
	InReview    State = "in_review"
	Done        State = "done"
	Blocked     State = "blocked"
	Waiting     State = "waiting"
	Cancelled   State = "cancelled"

	BasisExplicit Basis = "explicit"
	BasisRule     Basis = "rule"
	BasisLLM      Basis = "llm"
	BasisFallback Basis = "fallback"

	// MaxAttempts is how many definite failures a task survives before it is
	// blocked; MaxReviewCycles is how many change requests a reviewer may make.
	MaxAttempts     = 3
	MaxReviewCycles = 3
	MaxTitleBytes   = 256
	MaxReasonBytes  = 1000
	MaxModelBytes   = 128
	MaxHandles      = 32 // candidates and exclusions per assignment
	MaxListTasks    = 500
)

// transitions is the whole state machine. Done and Cancelled have no entry:
// they are terminal. Nothing else may decide whether a move is legal.
var transitions = map[State][]State{
	Recorded:    {Routed, Waiting, Blocked, Cancelled},
	Waiting:     {Recorded, Cancelled},
	Routed:      {Running, Blocked, Cancelled},
	Running:     {NeedsReview, Routed, Blocked, Cancelled},
	NeedsReview: {InReview, Cancelled},
	InReview:    {Done, Routed, Blocked, Cancelled},
	Blocked:     {Routed, Cancelled},
}

var states = []State{Recorded, Waiting, Routed, Running, NeedsReview, InReview, Done, Blocked, Cancelled}

// States lists every known state.
func States() []State { return append([]State(nil), states...) }

func ValidState(s State) bool {
	for _, k := range states {
		if k == s {
			return true
		}
	}
	return false
}

// CanTransition reports whether the table allows from -> to.
func CanTransition(from, to State) bool {
	for _, next := range transitions[from] {
		if next == to {
			return true
		}
	}
	return false
}

func IsTerminal(s State) bool { return ValidState(s) && len(transitions[s]) == 0 }

func ValidBasis(b Basis) bool {
	return b == BasisExplicit || b == BasisRule || b == BasisLLM || b == BasisFallback
}

// Task is one unit of team work. Attempt numbers the assignments (one Run per
// attempt) and only grows. Failures and ReviewCycles are the budgets the
// guards spend; Unblock refills both.
type Task struct {
	ID           string    `json:"id"`
	Scope        string    `json:"scope"`
	Owner        string    `json:"owner"`
	Title        string    `json:"title"`
	State        State     `json:"state"`
	Version      uint64    `json:"version"`
	Attempt      int       `json:"attempt"`
	Failures     int       `json:"failures"`
	ReviewCycles int       `json:"review_cycles"`
	Assignee     string    `json:"assignee,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Assignment records why a task entered Routed for one attempt. The service
// fills TaskID, Attempt and DecidedAt; callers supply the decision itself.
type Assignment struct {
	TaskID     string    `json:"task_id"`
	Attempt    int       `json:"attempt"`
	Assignee   string    `json:"assignee"`
	Candidates []string  `json:"candidates"`
	Excluded   []string  `json:"excluded"`
	Basis      Basis     `json:"basis"`
	Model      string    `json:"model,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	DecidedAt  time.Time `json:"decided_at"`
}

// Event is one audit row. Seq equals the task Version the transition produced,
// so a task's history is gap-free by construction. From is empty for creation.
type Event struct {
	TaskID  string    `json:"task_id"`
	Seq     uint64    `json:"seq"`
	From    State     `json:"from,omitempty"`
	To      State     `json:"to"`
	Attempt int       `json:"attempt"`
	Actor   string    `json:"actor"`
	Reason  string    `json:"reason,omitempty"`
	At      time.Time `json:"at"`
}

// Repository is the durable port. SaveTask is a version CAS: it applies next, the
// event and the optional assignment atomically, and returns control.ErrConflict
// when the stored version is not expected, control.ErrDenied when the owner
// differs. Reads are scoped, so another scope's task is control.ErrNotFound.
type Repository interface {
	InsertTask(context.Context, Task, Event) (Task, error)
	GetTask(ctx context.Context, scope, id string) (Task, error)
	SaveTask(ctx context.Context, expected uint64, next Task, ev Event, a *Assignment) (Task, error)
	TaskEvents(ctx context.Context, scope, id string) ([]Event, error)
	TaskAssignments(ctx context.Context, scope, id string) ([]Assignment, error)
	// ListTasksByState returns up to limit of the owner's tasks in any of the
	// states, least recently updated first. A non-zero since keeps only tasks
	// updated at or after it.
	ListTasksByState(ctx context.Context, scope, owner string, states []State, since time.Time, limit int) ([]Task, error)
}

func ValidReason(s string) bool { return len(s) <= MaxReasonBytes && utf8.ValidString(s) }

func validText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00")
}

func validHandles(list []string) bool {
	if len(list) > MaxHandles {
		return false
	}
	seen := map[string]bool{}
	for _, h := range list {
		if !control.ValidID(h) || seen[h] {
			return false
		}
		seen[h] = true
	}
	return true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Validate checks an assignment is self-consistent. It does not know the task.
func (a Assignment) Validate() error {
	if !control.ValidID(a.TaskID) || a.Attempt < 1 || !control.ValidID(a.Assignee) || !ValidBasis(a.Basis) ||
		!validHandles(a.Candidates) || !validHandles(a.Excluded) || !ValidReason(a.Reason) || !validText(a.Model, MaxModelBytes) ||
		contains(a.Excluded, a.Assignee) || (len(a.Candidates) > 0 && !contains(a.Candidates, a.Assignee)) ||
		(a.Basis == BasisLLM) != (a.Model != "") || a.DecidedAt.IsZero() {
		return control.ErrInvalid
	}
	return nil
}

// Validate checks a task record's own invariants.
func (t Task) Validate() error {
	if !control.ValidID(t.ID) || !control.ValidID(t.Scope) || !control.ValidID(t.Owner) || t.Title == "" || !validText(t.Title, MaxTitleBytes) ||
		!ValidState(t.State) || t.Version == 0 || t.Attempt < 0 || t.Failures < 0 || t.ReviewCycles < 0 ||
		(t.Assignee != "" && !control.ValidID(t.Assignee)) || t.CreatedAt.IsZero() || t.UpdatedAt.Before(t.CreatedAt) {
		return control.ErrInvalid
	}
	return nil
}

// Validate checks an event against its own fields only.
func (e Event) Validate() error {
	if !control.ValidID(e.TaskID) || e.Seq == 0 || !ValidState(e.To) || (e.From != "" && !ValidState(e.From)) || e.Attempt < 0 ||
		!control.ValidID(e.Actor) || !ValidReason(e.Reason) || e.At.IsZero() {
		return control.ErrInvalid
	}
	return nil
}
