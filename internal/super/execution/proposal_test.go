//go:build darwin || linux

package execution

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/anthropic"
	"github.com/konglong87/super-niuma/internal/query"
)

type fakeSink struct {
	mu       sync.Mutex
	memory   []MemoryProposal
	handoffs []HandoffProposal
	scopes   []string
	runs     []string
	err      error
}

func (f *fakeSink) ProposeMemory(_ context.Context, scope, runID string, p MemoryProposal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memory = append(f.memory, p)
	f.scopes = append(f.scopes, scope)
	f.runs = append(f.runs, runID)
	return f.err
}

func (f *fakeSink) ProposeHandoff(_ context.Context, scope, runID string, p HandoffProposal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handoffs = append(f.handoffs, p)
	f.scopes = append(f.scopes, scope)
	f.runs = append(f.runs, runID)
	return f.err
}

func proposalRequest(t *testing.T) (Request, *fakeSink) {
	t.Helper()
	req, _ := artifactRequest(t, "snapshot body")
	sink := &fakeSink{}
	req.Proposals = sink
	req.MaxTurns = MaxTurns
	return req, sink
}

// callProposalTools runs an attempt whose model calls the tool once per input
// and then ends. It returns the tools offered in turn one and every tool
// result text the model saw.
func callProposalTools(t *testing.T, req Request, tool string, inputs ...string) (res Result, err error, offered []string, seen []string) {
	t.Helper()
	turn := 0
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(c context.Context, q anthropic.MessagesRequest, cb anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			turn++
			if turn == 1 {
				for _, tl := range q.Tools {
					offered = append(offered, tl.Name)
				}
			} else {
				var s string
				for _, b := range q.Messages[len(q.Messages)-1].Content {
					s += b.Content
				}
				seen = append(seen, s)
			}
			if turn <= len(inputs) {
				return toolResult(tool, inputs[turn-1]), nil
			}
			return respond(cb, textResult("Done."))
		})
	})
	res, err = r.Execute(context.Background(), req)
	return
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestProposalToolsOfferedOnlyWithSink(t *testing.T) {
	req, _ := proposalRequest(t)
	_, err, offered, _ := callProposalTools(t, req, ToolMemoryPropose)
	if err != nil || !contains(offered, ToolMemoryPropose) || !contains(offered, ToolHandoffPropose) {
		t.Fatalf("err=%v offered=%v", err, offered)
	}
	req.Proposals = nil
	_, err, offered, _ = callProposalTools(t, req, ToolMemoryPropose)
	if err != nil || contains(offered, ToolMemoryPropose) || contains(offered, ToolHandoffPropose) {
		t.Fatalf("tools offered without a sink: err=%v offered=%v", err, offered)
	}
}

func TestProposalRequestNeedsScope(t *testing.T) {
	req, _ := proposalRequest(t)
	req.Scope = ""
	req.Artifacts, req.ArtifactReader = nil, nil
	if _, _, err := validateRequest(req); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err=%v", err)
	}
}

func TestMemoryProposalSubmitsToSinkAndCountsAsToolCallAndTurn(t *testing.T) {
	req, sink := proposalRequest(t)
	budget := &fakeBudget{}
	req.Budget = budget
	res, err, _, seen := callProposalTools(t, req, ToolMemoryPropose, `{"layer":"bot","text":"prefers short answers\nand tables"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolCalls != 1 || len(budget.reserved) != 2 {
		t.Fatalf("tool calls %d, model turns %d", res.ToolCalls, len(budget.reserved))
	}
	if len(sink.memory) != 1 || sink.memory[0] != (MemoryProposal{Layer: "bot", Text: "prefers short answers\nand tables"}) ||
		sink.scopes[0] != "scope-1" || sink.runs[0] != "run-1" {
		t.Fatalf("sink got %+v scope=%v run=%v", sink.memory, sink.scopes, sink.runs)
	}
	if len(seen) != 1 || !strings.Contains(seen[0], "submitted for review") || !strings.Contains(seen[0], "not been applied") {
		t.Fatalf("model saw %q", seen)
	}
}

func TestHandoffProposalSubmitsToSink(t *testing.T) {
	req, sink := proposalRequest(t)
	_, err, _, seen := callProposalTools(t, req, ToolHandoffPropose, `{"handle":"reviewer-2","text":"please check the report","refs":["art-1@1"]}`)
	if err != nil {
		t.Fatal(err)
	}
	want := HandoffProposal{Handle: "reviewer-2", Text: "please check the report", Refs: []string{"art-1@1"}}
	if len(sink.handoffs) != 1 || sink.handoffs[0].Handle != want.Handle || sink.handoffs[0].Text != want.Text || len(sink.handoffs[0].Refs) != 1 || sink.handoffs[0].Refs[0] != "art-1@1" ||
		sink.scopes[0] != "scope-1" || sink.runs[0] != "run-1" {
		t.Fatalf("sink got %+v", sink.handoffs)
	}
	if len(seen) != 1 || !strings.Contains(seen[0], "submitted for review") {
		t.Fatalf("model saw %q", seen)
	}
	// Refs are optional.
	req, sink = proposalRequest(t)
	if _, err, _, _ := callProposalTools(t, req, ToolHandoffPropose, `{"handle":"abc","text":"x"}`); err != nil || len(sink.handoffs) != 1 {
		t.Fatalf("err=%v handoffs=%v", err, sink.handoffs)
	}
}

func TestHandoffToolDescriptionListsOnlyGrantedRefs(t *testing.T) {
	req, _ := proposalRequest(t)
	d := newProposalTool(&attemptState{request: req}, true).Description()
	if !strings.Contains(d, "art-1@1") || !strings.Contains(d, "artifacts/report.md") || strings.Contains(d, "art-2@1") {
		t.Fatalf("description %q", d)
	}
}

func TestProposalInputValidation(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	memory := map[string]string{
		"unknown layer":    `{"layer":"team","text":"x"}`,
		"missing layer":    `{"text":"x"}`,
		"empty text":       `{"layer":"user","text":""}`,
		"blank text":       `{"layer":"user","text":" \n "}`,
		"text too long":    `{"layer":"user","text":"` + long(MaxMemoryTextBytes+1) + `"}`,
		"control char":     `{"layer":"user","text":"a\u0007b"}`,
		"tab":              `{"layer":"user","text":"a\tb"}`,
		"carriage return":  `{"layer":"user","text":"a\rb"}`,
		"nul":              `{"layer":"user","text":"a\u0000b"}`,
		"extra field":      `{"layer":"user","text":"x","handle":"abc"}`,
		"invalid utf8":     "{\"layer\":\"user\",\"text\":\"a\xffb\"}",
		"wrong type":       `{"layer":"user","text":1}`,
		"not an object":    `[]`,
		"null layer":       `{"layer":null,"text":"x"}`,
		"layer case":       `{"layer":"Bot","text":"x"}`,
		"layer whitespace": `{"layer":"bot ","text":"x"}`,
	}
	for name, input := range memory {
		req, sink := proposalRequest(t)
		_, err, _, seen := callProposalTools(t, req, ToolMemoryPropose, input)
		if err != nil || len(sink.memory) != 0 || len(seen) != 1 || !strings.Contains(seen[0], proposalInvalid) {
			t.Errorf("memory %s: err=%v sink=%v seen=%q", name, err, sink.memory, seen)
		}
	}
	for _, ok := range []string{`{"layer":"global","text":"` + long(MaxMemoryTextBytes) + `"}`, `{"layer":"chat","text":"héllo 世界"}`} {
		req, sink := proposalRequest(t)
		if _, err, _, _ := callProposalTools(t, req, ToolMemoryPropose, ok); err != nil || len(sink.memory) != 1 {
			t.Errorf("valid memory %.40s: err=%v sink=%v", ok, err, sink.memory)
		}
	}
	handoff := map[string]string{
		"missing handle":      `{"text":"x"}`,
		"handle uppercase":    `{"handle":"Abc","text":"x"}`,
		"handle too short":    `{"handle":"a","text":"x"}`,
		"handle too long":     `{"handle":"a` + long(32) + `","text":"x"}`,
		"handle leading dash": `{"handle":"-abc","text":"x"}`,
		"handle with at":      `{"handle":"@abc","text":"x"}`,
		"empty text":          `{"handle":"abc","text":""}`,
		"text too long":       `{"handle":"abc","text":"` + long(MaxHandoffTextBytes+1) + `"}`,
		"control char":        `{"handle":"abc","text":"a\u001bb"}`,
		"ref not granted":     `{"handle":"abc","text":"x","refs":["art-2@1"]}`,
		"ref other version":   `{"handle":"abc","text":"x","refs":["art-1@2"]}`,
		"duplicate ref":       `{"handle":"abc","text":"x","refs":["art-1@1","art-1@1"]}`,
		"one bad ref":         `{"handle":"abc","text":"x","refs":["art-1@1","nope"]}`,
		"refs wrong type":     `{"handle":"abc","text":"x","refs":"art-1@1"}`,
		"extra field":         `{"handle":"abc","text":"x","layer":"bot"}`,
	}
	for name, input := range handoff {
		req, sink := proposalRequest(t)
		_, err, _, seen := callProposalTools(t, req, ToolHandoffPropose, input)
		if err != nil || len(sink.handoffs) != 0 || len(seen) != 1 || !strings.Contains(seen[0], proposalInvalid) {
			t.Errorf("handoff %s: err=%v sink=%v seen=%q", name, err, sink.handoffs, seen)
		}
	}
	req, sink := proposalRequest(t)
	if _, err, _, _ := callProposalTools(t, req, ToolHandoffPropose, `{"handle":"abc","text":"`+long(MaxHandoffTextBytes)+`"}`); err != nil || len(sink.handoffs) != 1 {
		t.Errorf("valid handoff at the limit: err=%v sink=%v", err, sink.handoffs)
	}
}

func TestProposalLimitIsPerKind(t *testing.T) {
	req, sink := proposalRequest(t)
	inputs := make([]string, MaxProposalsPerKind+2)
	for i := range inputs {
		inputs[i] = `{"layer":"user","text":"fact"}`
	}
	res, err, _, seen := callProposalTools(t, req, ToolMemoryPropose, inputs...)
	if err != nil {
		t.Fatal(err)
	}
	if len(sink.memory) != MaxProposalsPerKind || res.ToolCalls != len(inputs) {
		t.Fatalf("sink calls %d, tool calls %d", len(sink.memory), res.ToolCalls)
	}
	for i, s := range seen {
		if limited := strings.Contains(s, proposalLimit); limited != (i >= MaxProposalsPerKind) {
			t.Errorf("call %d: %q", i+1, s)
		}
	}
	// The other kind has its own allowance.
	turn := 0
	req, sink = proposalRequest(t)
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(c context.Context, q anthropic.MessagesRequest, cb anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			turn++
			switch {
			case turn <= MaxProposalsPerKind:
				return toolResult(ToolMemoryPropose, `{"layer":"user","text":"fact"}`), nil
			case turn <= MaxProposalsPerKind+1:
				return toolResult(ToolHandoffPropose, `{"handle":"abc","text":"go"}`), nil
			}
			return respond(cb, textResult("Done."))
		})
	})
	req.MaxTurns = MaxTurns
	if _, err := r.Execute(context.Background(), req); err != nil || len(sink.memory) != MaxProposalsPerKind || len(sink.handoffs) != 1 {
		t.Fatalf("err=%v memory=%d handoffs=%d", err, len(sink.memory), len(sink.handoffs))
	}
}

func TestProposalInvalidCallsDoNotUseTheAllowance(t *testing.T) {
	req, sink := proposalRequest(t)
	inputs := []string{`{"layer":"bad","text":"x"}`, `{"layer":"bad","text":"x"}`}
	for i := 0; i < MaxProposalsPerKind; i++ {
		inputs = append(inputs, `{"layer":"user","text":"fact"}`)
	}
	if _, err, _, _ := callProposalTools(t, req, ToolMemoryPropose, inputs...); err != nil || len(sink.memory) != MaxProposalsPerKind {
		t.Fatalf("err=%v sink calls=%d", err, len(sink.memory))
	}
}

func TestProposalSinkErrorIsMappedToSafeCode(t *testing.T) {
	const secret = "sink-internal-detail-sentinel-7f3a"
	for _, tool := range []string{ToolMemoryPropose, ToolHandoffPropose} {
		req, sink := proposalRequest(t)
		sink.err = errors.New(secret)
		input := `{"layer":"user","text":"fact"}`
		if tool == ToolHandoffPropose {
			input = `{"handle":"abc","text":"go"}`
		}
		res, err, _, seen := callProposalTools(t, req, tool, input, input)
		if err != nil {
			t.Fatalf("%s: a sink error ended the attempt: %v", tool, err)
		}
		if len(seen) != 2 {
			t.Fatalf("%s: model turns %d", tool, len(seen))
		}
		for _, s := range seen {
			if !strings.Contains(s, proposalUnavailable) || strings.Contains(s, "sink-internal") || strings.Contains(s, "sentinel-7f3a") {
				t.Errorf("%s: model saw %q", tool, s)
			}
		}
		if res.Diagnostic != nil && res.Diagnostic.Code != CodeOK {
			t.Errorf("%s: diagnostic %+v", tool, res.Diagnostic)
		}
	}
}

func TestProposalSinkCancellationEndsTheAttempt(t *testing.T) {
	req, sink := proposalRequest(t)
	sink.err = context.Canceled
	_, err, _, _ := callProposalTools(t, req, ToolMemoryPropose, `{"layer":"user","text":"fact"}`)
	if err == nil {
		t.Fatal("a cancelled sink call did not end the attempt")
	}
}

func TestProposalToolRefusedAfterAuthorityRevoked(t *testing.T) {
	req, sink := proposalRequest(t)
	calls := 0
	req.CheckAuthority = func(context.Context) error {
		calls++
		if calls > 4 {
			return errors.New("revoked")
		}
		return nil
	}
	_, err, _, _ := callProposalTools(t, req, ToolMemoryPropose, `{"layer":"user","text":"fact"}`)
	if !errors.Is(err, ErrAuthority) {
		t.Fatalf("err=%v", err)
	}
	if len(sink.memory) > 1 {
		t.Fatalf("sink called %d times", len(sink.memory))
	}
}
