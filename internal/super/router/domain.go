// Package router admits authenticated, exactly bound external commands without
// model classification or legacy Session execution.
package router

import (
	"context"
	"errors"
	"github.com/konglong87/super-niuma/internal/super/control"
)

const (
	ActionRun           = "run"
	ActionStatus        = "status"
	ActionCancel        = "cancel"
	ActionTask          = "task"
	ActionClarification = "clarification"
	ActionRejected      = "rejected"
	ActionIgnored       = "ignored"
	CodeAccepted        = "accepted"
	CodeCancelled       = "cancelled"
	CodeClarification   = "clarification_required"
	CodeHandleRequired  = "handle_required"
	CodeInvalid         = "invalid_request"
	CodeUnauthenticated = "unauthenticated"
	CodeUnbound         = "binding_denied"
	CodeAmbiguous       = "binding_ambiguous"
	CodeBot             = "bot_ignored"
	CodeThreadUnknown   = "thread_unknown"
	CodeMention         = "mention_required"
	CodeCommand         = "command_unsupported"
	CodeDenied          = "authority_denied"
	CodeUnavailable     = "unavailable"
	CodeConflict        = "conflict"
	MaxTextBytes        = 8192
	MaxBindings         = 1024
)

type Binding struct {
	ID             string `json:"id"`
	Provider       string `json:"provider"`
	Account        string `json:"account"`
	Chat           string `json:"chat"`
	Thread         string `json:"thread"`
	Sender         string `json:"sender"`
	Scope          string `json:"scope"`
	Owner          string `json:"owner"`
	ProfileID      string `json:"profile_id"`
	Enabled        bool   `json:"enabled"`
	RequireMention bool   `json:"require_mention"`
}

// Envelope is an in-process trust boundary. JSON cannot manufacture its flags.
type Envelope struct {
	Provider, Account, EventID, MessageID, Chat, Thread, Sender, Text, Nonce string
	Bot, Self, Mentioned, ThreadKnown, Authenticated                         bool
}

func (*Envelope) UnmarshalJSON([]byte) error {
	return errors.New("trusted envelope cannot be decoded from JSON")
}

type Decision struct {
	Code    string `json:"code"`
	RunID   string `json:"run_id,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Action  string `json:"action"`
	UsedLLM bool   `json:"used_llm"`
}

// Team takes free text from a bound chat as a bot-team task. Ready reports
// whether the scope can take one at all (the team is configured and at least
// one worker bot is enabled). SubmitTask is idempotent for a task ID.
type Team interface {
	Ready(ctx context.Context, p control.Principal) (bool, error)
	SubmitTask(ctx context.Context, p control.Principal, id, text string, origin Origin) (TaskReceipt, error)
}

// Origin says which chat and which person a task came from. The team uses it
// to pick the memories a bot is reminded of.
type Origin struct {
	Chat string
	User string
}

// Skills is implemented by a Team that also takes "/skill <name> <text>": it
// expands the named skill around the text and submits the result as a task,
// with the skill's bot (if it has one) as the explicit handle. It does not ask
// a model to read the command.
type Skills interface {
	SubmitSkill(ctx context.Context, p control.Principal, id, name, text string, origin Origin) (TaskReceipt, error)
}

// TaskReceipt is how far a submitted task got. Clarify means no bot could be
// chosen and the requester should name one with @handle. UsedLLM means a model
// chose the bot.
type TaskReceipt struct {
	Clarify bool
	UsedLLM bool
}

type GrantResolver func(context.Context, control.Principal, string) (control.Grant, error)
type CommandRequest struct {
	Principal       control.Principal
	Ingress         control.Ingress
	RunID, Action   string
	ExpectedVersion uint64
}
type CommandReceipt struct {
	Request  CommandRequest
	Version  uint64
	Status   control.Status
	Decision *Decision
}

// BeginCommand atomically binds the shared ingress identities and persists the
// original target revision. FinishCommand records a safe, replayable response.
// A pending cancel resumes with the original revision, never a fresh mutation.
type CommandReceipts interface {
	BeginCommand(context.Context, CommandRequest) (CommandReceipt, error)
	FinishCommand(context.Context, CommandReceipt, Decision) error
}

// ValidDecision checks a decision a router may hand back. Only a task
// decision may say a model was used: dispatch may ask one to pick the bot.
// Run commands never involve a model.
func ValidDecision(d Decision) bool {
	if d.Action == ActionTask {
		return d.Code == CodeAccepted && d.RunID == "" && control.ValidID(d.TaskID)
	}
	if d.UsedLLM || d.TaskID != "" || !control.ValidID(d.RunID) {
		return false
	}
	switch d.Action {
	case ActionStatus:
		return validStatusCode(d.Code)
	case ActionCancel:
		return d.Code == CodeCancelled || d.Code == CodeConflict || d.Code == CodeDenied
	default:
		return false
	}
}
func validStatusCode(code string) bool {
	for _, status := range []control.Status{control.Queued, control.Running, control.Verifying, control.AwaitingApproval, control.DeliveryPending, control.Delivered, control.Cancelling, control.Cancelled, control.Failed, control.NeedsAttention} {
		if code == "status_"+string(status) {
			return true
		}
	}
	return false
}
