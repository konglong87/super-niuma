// Package handoff validates and records the work a bot proposes to hand to
// another bot. A proposal is checked against the roster and the handoff
// lineage; the verdict, accepted or rejected with a reason code, is stored so
// every proposal can be audited. It is a feature package: it depends only on
// the standard library and kernel packages, never on storage, the roster
// package, the task flow or wiring.
package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
)

const (
	// MaxDepth is how far a handoff chain may reach: a child task is depth 1, its
	// own child depth 2. A root task is depth 0.
	MaxDepth = 2
	// MaxChildren is the number of accepted children one parent task may have.
	MaxChildren = 5
	// MaxTextBytes bounds the handed-over text.
	MaxTextBytes = 4 * 1024
	// MaxRefs bounds the artifact references one proposal carries.
	MaxRefs = 32
	// MaxSeq bounds the sequence number, and with it the audit rows one parent
	// task can accumulate.
	MaxSeq = 1000
	// MaxTaskIDBytes matches the task flow's request-key limit for task ids.
	MaxTaskIDBytes = 96
)

type State string

const (
	StateAccepted State = "accepted"
	StateRejected State = "rejected"
)

// Reason says why a proposal was rejected. It is empty for accepted ones.
type Reason string

const (
	ReasonTargetUnknown  Reason = "target_unknown"
	ReasonSelfHandoff    Reason = "self_handoff"
	ReasonDepthExceeded  Reason = "depth_exceeded"
	ReasonFanoutExceeded Reason = "fanout_exceeded"
	ReasonCycle          Reason = "cycle"
	ReasonTextInvalid    Reason = "text_invalid"
	ReasonRefsInvalid    Reason = "refs_invalid"
)

// ValidReason reports whether r is a known rejection reason.
func ValidReason(r Reason) bool {
	switch r {
	case ReasonTargetUnknown, ReasonSelfHandoff, ReasonDepthExceeded, ReasonFanoutExceeded, ReasonCycle, ReasonTextInvalid, ReasonRefsInvalid:
		return true
	}
	return false
}

var handlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// ValidHandle reports whether s is a legal bot handle.
func ValidHandle(s string) bool { return handlePattern.MatchString(s) }

func validTaskID(s string) bool { return control.ValidID(s) && len(s) <= MaxTaskIDBytes }

// Handoff is one stored proposal. ChildTask is derived from ParentTask and Seq;
// it names a real task only when State is accepted. Depth is the depth the
// child task would have, so a rejected record shows how deep the chain was.
type Handoff struct {
	Scope      string    `json:"scope"`
	Owner      string    `json:"owner"`
	ID         string    `json:"id"`
	ParentTask string    `json:"parent_task"`
	ChildTask  string    `json:"child_task"`
	Seq        int       `json:"seq"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Text       string    `json:"text"`
	Refs       []string  `json:"refs"`
	State      State     `json:"state"`
	Reason     Reason    `json:"reason,omitempty"`
	Depth      int       `json:"depth"`
	CreatedAt  time.Time `json:"created_at"`
}

// Proposal is what a bot submits. Seq numbers the proposals under one parent
// task and is the idempotency key together with ParentTask.
type Proposal struct {
	ParentTask string
	From       string
	To         string
	Text       string
	Refs       []string
	Seq        int
}

// Chain is a task's handoff ancestry. Handles lists the bots that handled the
// ancestors, root first, each once in order of appearance. Depth is 0 for a
// task that is not a handed-off child.
type Chain struct {
	Handles []string
	Depth   int
}

// Roster answers whether handle names an enabled worker in scope.
type Roster interface {
	EnabledWorker(ctx context.Context, scope, handle string) (bool, error)
}

// Lineage derives a task's Chain from this package's accepted handoffs. An
// unknown task is a root: an empty Chain at depth 0.
type Lineage interface {
	LineageHandoff(ctx context.Context, scope, task string) (Chain, error)
}

// Repository is the durable port. Reads are scoped: another scope's record is
// control.ErrNotFound and another owner's is control.ErrDenied. InsertHandoff is
// idempotent on (scope, parent task, seq): it returns the stored record as it
// is. An accepted record that would exceed MaxChildren accepted children of its
// parent returns control.ErrCapacity and stores nothing, atomically with the
// count. ListHandoffsByParent returns the owner's records in seq order.
type Repository interface {
	InsertHandoff(context.Context, Handoff) (Handoff, error)
	GetHandoff(ctx context.Context, scope, id string) (Handoff, error)
	GetHandoffByChild(ctx context.Context, scope, childTask string) (Handoff, error)
	ListHandoffsByParent(ctx context.Context, scope, owner, parentTask string) ([]Handoff, error)
}

// ChildTaskID derives the child task id from the parent task id and seq. It is
// fixed length, so it fits any request-key limit regardless of the parent id.
func ChildTaskID(parentTask string, seq int) string { return derive("task", parentTask, seq) }

// HandoffID derives the record id from the parent task id and seq.
func HandoffID(parentTask string, seq int) string { return derive("hof", parentTask, seq) }

func derive(prefix, parentTask string, seq int) string {
	sum := sha256.Sum256([]byte("super-handoff\x00" + prefix + "\x00" + parentTask + "\x00" + strconv.Itoa(seq)))
	return prefix + "-" + hex.EncodeToString(sum[:16])
}

// validText accepts valid UTF-8 without control or line-separator characters;
// a plain "\n" is allowed.
func validText(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\n' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

func validProposalText(s string) bool {
	return strings.TrimSpace(s) != "" && validText(s, MaxTextBytes)
}

// validRefs accepts at most MaxRefs distinct id@version references.
func validRefs(refs []string) bool {
	if len(refs) > MaxRefs {
		return false
	}
	seen := make(map[string]bool, len(refs))
	for _, r := range refs {
		if !execution.ValidArtifactRef(r) || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

// Validate checks a record's own invariants.
func (h Handoff) Validate() error {
	if !control.ValidID(h.Scope) || !control.ValidID(h.Owner) || !validTaskID(h.ParentTask) || h.Seq < 1 || h.Seq > MaxSeq ||
		h.ID != HandoffID(h.ParentTask, h.Seq) || h.ChildTask != ChildTaskID(h.ParentTask, h.Seq) ||
		!ValidHandle(h.From) || !ValidHandle(h.To) || h.Refs == nil || len(h.Refs) > MaxRefs || h.Depth < 1 ||
		h.CreatedAt.IsZero() || len(h.Text) > MaxTextBytes || !utf8.ValidString(h.Text) {
		return control.ErrInvalid
	}
	switch h.State {
	case StateAccepted:
		if h.Reason != "" || !validProposalText(h.Text) || !validRefs(h.Refs) {
			return control.ErrInvalid
		}
	case StateRejected:
		if !ValidReason(h.Reason) {
			return control.ErrInvalid
		}
	default:
		return control.ErrInvalid
	}
	return nil
}
