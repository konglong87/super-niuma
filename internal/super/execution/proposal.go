package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/permissions"
	"github.com/konglong87/super-niuma/internal/tools"
)

// Proposal tools. They exist only when a Request carries a ProposalSink. A
// call only submits a proposal for later review; nothing takes effect here.
const (
	ToolMemoryPropose  = "super_memory_propose"
	ToolHandoffPropose = "super_handoff_propose"

	// MaxProposalsPerKind bounds how many proposals of each kind one attempt
	// may submit.
	MaxProposalsPerKind = 5
	// MaxMemoryTextBytes and MaxHandoffTextBytes bound the proposal texts.
	MaxMemoryTextBytes  = 1000
	MaxHandoffTextBytes = 4 << 10
)

// Memory layers a proposal may target.
const (
	LayerGlobal = "global"
	LayerBot    = "bot"
	LayerChat   = "chat"
	LayerUser   = "user"
)

// Safe codes a proposal tool call returns to the model on refusal. They never
// carry the sink's error text.
const (
	proposalInvalid     = "proposal_invalid"
	proposalLimit       = "proposal_limit"
	proposalUnavailable = "proposal_unavailable"
)

var proposalHandlePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// MemoryProposal asks that Text be remembered at Layer. It becomes a
// candidate that a person reviews.
type MemoryProposal struct {
	Layer string `json:"layer"`
	Text  string `json:"text"`
}

// HandoffProposal asks that the bot Handle take over follow-up work described
// by Text. Refs name artifact snapshots of the proposing Request.
type HandoffProposal struct {
	Handle string   `json:"handle"`
	Text   string   `json:"text"`
	Refs   []string `json:"refs,omitempty"`
}

// ProposalSink receives validated proposals, scoped to the request's Scope and
// RunID. Returning nil means the proposal was recorded for review, not that it
// was accepted. Errors are never shown to the model, only mapped to a safe code.
type ProposalSink interface {
	ProposeMemory(ctx context.Context, scope, runID string, p MemoryProposal) error
	ProposeHandoff(ctx context.Context, scope, runID string, p HandoffProposal) error
}

func validProposalText(s string, limit int) bool {
	if strings.TrimSpace(s) == "" || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) && c != '\n' {
			return false
		}
	}
	return true
}

func validMemoryLayer(s string) bool {
	return s == LayerGlobal || s == LayerBot || s == LayerChat || s == LayerUser
}

type proposalTool struct {
	state   *attemptState
	handoff bool
	grants  map[string]bool
	used    int
	desc    string
}

func newProposalTool(state *attemptState, handoff bool) *proposalTool {
	t := &proposalTool{state: state, handoff: handoff}
	if !handoff {
		t.desc = fmt.Sprintf("Propose one fact worth remembering (layer global, bot, chat or user; plain text up to %d bytes). This only submits a proposal for review; it is not saved or applied by this call. At most %d proposals.", MaxMemoryTextBytes, MaxProposalsPerKind)
		return t
	}
	t.grants = make(map[string]bool, len(state.request.Artifacts))
	var b strings.Builder
	fmt.Fprintf(&b, "Propose that another bot take over follow-up work (handle of the bot, plain text up to %d bytes, optional refs). This only submits a proposal for review; no task is created by this call. At most %d proposals. Only these refs may be passed:", MaxHandoffTextBytes, MaxProposalsPerKind)
	for _, g := range state.request.Artifacts {
		t.grants[g.Ref] = true
		fmt.Fprintf(&b, "\n- ref %s path %s", g.Ref, g.Path)
	}
	t.desc = b.String()
	return t
}

func (t *proposalTool) Name() string {
	if t.handoff {
		return ToolHandoffPropose
	}
	return ToolMemoryPropose
}
func (t *proposalTool) Description() string { return t.desc }
func (t *proposalTool) InputSchema() json.RawMessage {
	if t.handoff {
		return json.RawMessage(`{"type":"object","properties":{"handle":{"type":"string"},"text":{"type":"string"},"refs":{"type":"array","items":{"type":"string"}}},"required":["handle","text"],"additionalProperties":false}`)
	}
	return json.RawMessage(`{"type":"object","properties":{"layer":{"type":"string","enum":["global","bot","chat","user"]},"text":{"type":"string"}},"required":["layer","text"],"additionalProperties":false}`)
}
func (t *proposalTool) SkipToolResultBudget() bool { return true }

// refuse returns a recoverable refusal: the model sees only the safe code and
// the attempt goes on.
func (t *proposalTool) refuse(code string) tools.Result {
	t.state.log(actionToolEnd, code)
	return tools.Result{Content: "proposal not submitted: " + code, IsError: true}
}

func (t *proposalTool) Run(ctx context.Context, raw json.RawMessage, _ tools.Context) tools.Result {
	if err := t.state.authorize(ctx); err != nil {
		t.state.log(actionToolEnd, errorCode(err))
		return tools.Result{Content: "super tool rejected: " + errorCode(err), IsError: true}
	}
	t.state.log(actionToolStart, codeOK)
	memory, handoff, ok := t.decode(raw)
	if !ok {
		return t.refuse(proposalInvalid)
	}
	if t.used >= MaxProposalsPerKind {
		return t.refuse(proposalLimit)
	}
	t.used++
	var err error
	if t.handoff {
		err = t.state.request.Proposals.ProposeHandoff(ctx, t.state.request.Scope, t.state.request.RunID, handoff)
	} else {
		err = t.state.request.Proposals.ProposeMemory(ctx, t.state.request.Scope, t.state.request.RunID, memory)
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.state.fail(safeError(ctx, ErrFailed))
			t.state.log(actionToolEnd, codeFailed)
			return tools.Result{Content: "super tool rejected: " + codeFailed, IsError: true}
		}
		return t.refuse(proposalUnavailable)
	}
	if err := t.state.authorize(ctx); err != nil {
		t.state.log(actionToolEnd, errorCode(err))
		return tools.Result{Content: "super tool rejected: " + errorCode(err), IsError: true}
	}
	t.state.log(actionToolEnd, codeOK)
	return tools.Result{Content: "proposal submitted for review; it has not been applied"}
}

// decode strictly parses and validates the input of this tool.
func (t *proposalTool) decode(raw json.RawMessage) (MemoryProposal, HandoffProposal, bool) {
	if len(raw) > maxResponseBytes || !utf8.Valid(raw) {
		return MemoryProposal{}, HandoffProposal{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !t.handoff {
		var in MemoryProposal
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || !validMemoryLayer(in.Layer) || !validProposalText(in.Text, MaxMemoryTextBytes) {
			return MemoryProposal{}, HandoffProposal{}, false
		}
		return in, HandoffProposal{}, true
	}
	var in HandoffProposal
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF ||
		!proposalHandlePattern.MatchString(in.Handle) || !validProposalText(in.Text, MaxHandoffTextBytes) || len(in.Refs) > MaxArtifacts {
		return MemoryProposal{}, HandoffProposal{}, false
	}
	seen := make(map[string]bool, len(in.Refs))
	for _, ref := range in.Refs {
		if !t.grants[ref] || seen[ref] {
			return MemoryProposal{}, HandoffProposal{}, false
		}
		seen[ref] = true
	}
	return MemoryProposal{}, in, true
}

func registerProposalTools(registry *tools.Registry, state *attemptState) {
	if state.request.Proposals == nil {
		return
	}
	for _, handoff := range []bool{false, true} {
		tool := newProposalTool(state, handoff)
		registry.Register(tools.Guard(tool, permissions.Policy{Allow: []string{tool.Name()}, DefaultMode: permissions.ModeDeny}))
	}
}

var _ tools.Tool = (*proposalTool)(nil)
