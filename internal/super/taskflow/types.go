// Package taskflow drives a task through its life on top of the Super task
// state machine and the persistent Run engine: it assigns a worker, starts one
// Run per attempt, follows that Run to a definite outcome, asks a reviewer bot
// for a verdict and records every step through the task service.
//
// Everything outside the package is reached through the small interfaces
// declared here, so the package imports only kernel packages. Submit and
// Reconcile are re-entrant: every step is a compare-and-swap write or an
// idempotent insert, so a process that dies between any two steps is repaired
// by running Reconcile again.
package taskflow

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

const (
	// MaxIDBytes keeps "task.<id>.<attempt>.worker" a valid Run request key.
	MaxIDBytes = 96
	// MaxTextBytes bounds the task text so a Run objective stays well under
	// control.MaxObjectiveBytes after feedback or a worker result is added.
	MaxTextBytes = 16 * 1024
	// MaxResultBytes bounds the worker result shown to the reviewer.
	MaxResultBytes = 8 * 1024
	// MaxFeedbackBytes bounds the review feedback carried into a worker Run.
	MaxFeedbackBytes = 4 * 1024
	// MaxSummaryBytes bounds the worker summary shown to the reviewer when the
	// worker's files are handed over by reference.
	MaxSummaryBytes = 2 * 1024
	// MaxRefListBytes bounds the artifact list written into a Run objective.
	MaxRefListBytes = 8 * 1024
	// MaxMemoryBytes bounds the reviewed-memory section of a worker objective.
	MaxMemoryBytes = 3 * 1024
	// MaxOriginBytes bounds the chat and user identifiers of an Origin.
	MaxOriginBytes  = 256
	MaxFindings     = 10
	MaxFindingBytes = 500
	// CancelWindow is how long after a task was cancelled Reconcile keeps
	// making sure its Run has been stopped.
	CancelWindow = 24 * time.Hour
	// ClarifyTimeout is how long a task may wait in Recorded for its requester
	// to clarify before Reconcile cancels it, counted from the last change of
	// the task.
	ClarifyTimeout = 7 * 24 * time.Hour
	// ClarifyExpiredReason is the reason recorded when ClarifyTimeout ran out.
	ClarifyExpiredReason = "等待澄清超时"
	// MaxReconcileTasks is how many open tasks one Reconcile scan examines.
	MaxReconcileTasks = 500
	// MaxRecoverableRetries is how many times one attempt of a task may start a
	// Run again after a recoverable failure, workers and reviews together.
	MaxRecoverableRetries = 3
	// RetryBackoff1, RetryBackoff2 and RetryBackoff3 are the waits before the
	// first, second and third recoverable retry of an attempt.
	RetryBackoff1 = 1 * time.Minute
	RetryBackoff2 = 5 * time.Minute
	RetryBackoff3 = 15 * time.Minute
	// IngressAccount names the Run ingress domain used for task-driven Runs.
	IngressAccount = "taskflow"
)

var (
	// ErrNeedsClarification is returned by an Assigner that cannot choose a
	// worker without more input from the requester.
	ErrNeedsClarification = errors.New("taskflow: the request needs clarification")
	// ErrNoWorker is returned by an Assigner when no eligible worker is left.
	ErrNoWorker = errors.New("taskflow: no eligible worker")
	// ErrUnknownBot is returned by a Roster for a handle it does not know or
	// that is disabled.
	ErrUnknownBot = errors.New("taskflow: unknown bot")
	// ErrNoReviewer is returned by a Roster when no reviewer bot is configured.
	ErrNoReviewer = errors.New("taskflow: no reviewer bot configured")
)

// Tasks is the task service. *task.Service implements it.
type Tasks interface {
	Create(context.Context, control.Principal, task.CreateInput) (task.Task, error)
	Get(ctx context.Context, p control.Principal, id string) (task.Task, error)
	Events(ctx context.Context, p control.Principal, id string) ([]task.Event, error)
	Assignments(ctx context.Context, p control.Principal, id string) ([]task.Assignment, error)
	ListByState(ctx context.Context, p control.Principal, limit int, states ...task.State) ([]task.Task, error)
	ListUpdatedSince(ctx context.Context, p control.Principal, since time.Time, limit int, states ...task.State) ([]task.Task, error)
	Route(ctx context.Context, p control.Principal, id string, version uint64, a task.Assignment) (task.Task, error)
	Start(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
	SubmitForReview(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
	BeginReview(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
	Complete(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
	RequestChanges(ctx context.Context, p control.Principal, id string, version uint64, reason string, next task.Assignment) (task.Task, error)
	Fail(ctx context.Context, p control.Principal, id string, version uint64, reason string, next task.Assignment) (task.Task, error)
	Block(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
	Cancel(ctx context.Context, p control.Principal, id string, version uint64, reason string) (task.Task, error)
}

// Engine is the part of the Run engine the task flow uses. *control.Engine
// implements it. StartWith must be idempotent for a repeated request key; the
// same key with a different objective, grant or artifact set is control.ErrConflict.
type Engine interface {
	StartWith(ctx context.Context, p control.Principal, in control.StartInput) (control.Run, bool, error)
	Get(ctx context.Context, p control.Principal, id string) (control.Run, error)
	// Cancel stops a Run at the given version; a stale version is control.ErrConflict.
	Cancel(ctx context.Context, p control.Principal, id string, version uint64) (control.Run, error)
}

// Artifacts registers the files a worker Run wrote as versioned artifacts.
// *artifact.Service implements it. Register must be idempotent: registering a
// receipt whose content is already the latest version changes nothing.
type Artifacts interface {
	Register(ctx context.Context, in artifact.RegisterInput) (artifact.Artifact, error)
	List(ctx context.Context, scope, taskID string) ([]artifact.Artifact, error)
}

// Assigner picks a worker for a task. excluded lists handles that must not be
// chosen. It returns the decision to record, ErrNeedsClarification when the
// requester must say more, or ErrNoWorker when nobody is eligible. Both
// sentinels may be wrapped.
type Assigner interface {
	Assign(ctx context.Context, p control.Principal, text, explicitHandle string, excluded []string) (task.Assignment, error)
}

// Reviewer is the reviewer bot of a scope.
type Reviewer struct {
	Handle    string
	ProfileID string
}

// Roster maps bots to the profiles their Runs execute under.
type Roster interface {
	// Profile returns the profile of a worker handle, or ErrUnknownBot.
	Profile(ctx context.Context, p control.Principal, handle string) (string, error)
	// Reviewer returns the reviewer bot, or ErrNoReviewer when there is none.
	Reviewer(ctx context.Context, p control.Principal) (Reviewer, error)
}

// GrantResolver turns a profile into the authority a Run starts with, exactly
// as the router does for a chat command. For one task and attempt it should
// return the same grant every time: a replayed Start with a different grant
// is a conflict and blocks the task.
type GrantResolver func(ctx context.Context, p control.Principal, profileID string) (control.Grant, error)

// RefResolver turns artifact references into the grants a Run may read. It
// returns control.ErrNotFound (or ErrInvalid) for a reference that does not
// exist in the principal's scope, and must give the same grant for the same
// reference every time, since a replayed Start with a different grant is a
// conflict.
type RefResolver func(ctx context.Context, p control.Principal, refs []string) ([]execution.ArtifactGrant, error)

// Memory supplies the reviewed-memory text of a worker attempt. For one task
// and attempt it must return the same text on every call, even if memories
// changed in between: a replayed Start with another objective is a conflict.
// An empty text means there is nothing to remind the worker of.
type Memory interface {
	Recall(ctx context.Context, p control.Principal, taskID string, attempt int, assignee string, origin Origin) (string, error)
}

// Kind says which Run of an attempt a link refers to.
type Kind string

const (
	KindWorker Kind = "worker"
	KindReview Kind = "review"
)

func (k Kind) valid() bool { return k == KindWorker || k == KindReview }

// Finding is one point a reviewer wants changed.
type Finding struct {
	Summary string `json:"summary"`
}

// Link binds one attempt's Run of one kind to its task. For review links
// Findings holds the change requests the verdict produced.
type Link struct {
	TaskID    string
	Attempt   int
	Kind      Kind
	RunID     string
	Findings  []Finding
	CreatedAt time.Time
}

// Origin says where a task came from: the chat and the person in it. Both are
// optional; they only select which memories a worker is reminded of.
type Origin struct {
	Chat string
	User string
}

// Valid reports whether both identifiers are empty or plain text within
// MaxOriginBytes.
func (o Origin) Valid() bool { return validOriginField(o.Chat) && validOriginField(o.User) }

func validOriginField(s string) bool {
	if len(s) > MaxOriginBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

// Input is what the requester asked for, kept so every later step can be
// rebuilt after a crash. Clarify marks a task waiting for the requester to
// say more; Reconcile leaves such tasks alone. Refs are artifact references
// (id@version) handed to the worker with the task.
type Input struct {
	TaskID  string
	Text    string
	Handle  string
	Origin  Origin
	Refs    []string
	Clarify bool
}

// sameRequest reports whether two inputs ask for the same thing.
func (i Input) sameRequest(o Input) bool {
	return i.Text == o.Text && i.Handle == o.Handle && i.Origin == o.Origin && slices.Equal(i.Refs, o.Refs)
}

// Store is the durable port for inputs and run links. Rows are scoped; the
// caller has already checked the task owner through the task service.
// Inserts are insert-if-absent and return the row that is stored, so replays
// converge. Missing rows are control.ErrNotFound.
type Store interface {
	InsertInput(ctx context.Context, scope string, in Input) (Input, error)
	UpdateInput(ctx context.Context, scope string, in Input) error
	GetInput(ctx context.Context, scope, taskID string) (Input, error)
	// InsertLink fails with control.ErrConflict when the run is already linked
	// to a different (task, attempt, kind) in the scope.
	InsertLink(ctx context.Context, scope string, l Link) (Link, error)
	GetLink(ctx context.Context, scope, taskID string, attempt int, kind Kind) (Link, error)
	Links(ctx context.Context, scope, taskID string) ([]Link, error)
	SetFindings(ctx context.Context, scope, taskID string, attempt int, kind Kind, findings []Finding) error
	// InsertRetry records a scheduled retry unless the attempt already has a
	// retry with that number, and returns the stored row.
	InsertRetry(ctx context.Context, scope string, r Retry) (Retry, error)
	// Retries returns every retry of a task, oldest attempt and number first.
	Retries(ctx context.Context, scope, taskID string) ([]Retry, error)
	// StartRetry records the Run of a scheduled retry and, in the same write,
	// points the link of the retry's attempt and kind at it. Repeating it with
	// the same Run changes nothing; another Run is control.ErrConflict.
	StartRetry(ctx context.Context, scope, taskID string, attempt, n int, runID string) (Link, error)
}

// retryDelay is how long retry n (1-based) of an attempt waits.
func retryDelay(n int) time.Duration {
	switch n {
	case 1:
		return RetryBackoff1
	case 2:
		return RetryBackoff2
	}
	return RetryBackoff3
}

// Retry is one recoverable retry of an attempt: why it was scheduled
// (SafeCode, never raw provider text), the earliest time it may start (DueAt)
// and, once the new Run exists, which Run it is (RunID, empty until then).
// N counts the retries of the attempt, workers and reviews together, from 1.
type Retry struct {
	TaskID    string
	Attempt   int
	N         int
	Kind      Kind
	SafeCode  string
	DueAt     time.Time
	RunID     string
	CreatedAt time.Time
}

// Validate checks a retry's own fields.
func (r Retry) Validate() error {
	if !control.ValidID(r.TaskID) || r.Attempt < 1 || r.N < 1 || r.N > MaxRecoverableRetries || !r.Kind.valid() || !control.ValidID(r.SafeCode) ||
		r.DueAt.IsZero() || r.CreatedAt.IsZero() || (r.RunID != "" && !control.ValidID(r.RunID)) {
		return control.ErrInvalid
	}
	return nil
}

// Validate checks a link's own fields.
func (l Link) Validate() error {
	if !control.ValidID(l.TaskID) || l.Attempt < 1 || !l.Kind.valid() || !control.ValidID(l.RunID) || l.CreatedAt.IsZero() || len(l.Findings) > MaxFindings {
		return control.ErrInvalid
	}
	for _, f := range l.Findings {
		if !validFinding(f) {
			return control.ErrInvalid
		}
	}
	return nil
}

// Validate checks an input's own fields.
func (i Input) Validate() error {
	if !control.ValidID(i.TaskID) || !validText(i.Text, MaxTextBytes) || (i.Handle != "" && !control.ValidID(i.Handle)) || !i.Origin.Valid() {
		return control.ErrInvalid
	}
	if len(i.Refs) > execution.MaxArtifacts {
		return control.ErrInvalid
	}
	seen := make(map[string]bool, len(i.Refs))
	for _, r := range i.Refs {
		if !execution.ValidArtifactRef(r) || seen[r] {
			return control.ErrInvalid
		}
		seen[r] = true
	}
	return nil
}

func validFinding(f Finding) bool {
	return f.Summary != "" && len(f.Summary) <= MaxFindingBytes && utf8.ValidString(f.Summary) && !hasNUL(f.Summary)
}

func hasNUL(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return true
		}
	}
	return false
}

func validText(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && !hasNUL(s)
}
