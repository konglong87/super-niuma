package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/konglong87/super-niuma/internal/anthropic"
	"github.com/konglong87/super-niuma/internal/query"
)

// readCalls is one model response carrying the maximum number of distinct reads.
func readCalls(turn int) *anthropic.StreamResult {
	blocks := make([]anthropic.ContentBlock, 0, maxCallsPerResponse)
	for i := 0; i < maxCallsPerResponse; i++ {
		blocks = append(blocks, anthropic.ContentBlock{Type: "tool_use", ID: fmt.Sprintf("call-%d-%d", turn, i), Name: ToolRead, Input: json.RawMessage(fmt.Sprintf(`{"path":"inputs/t%d.txt"}`, turn))})
	}
	return &anthropic.StreamResult{Message: anthropic.MessageParam{Role: "assistant", Content: blocks}, StopReason: "tool_use", Usage: anthropic.Usage{InputTokens: 20, OutputTokens: 5}}
}

func TestTurnLimitMapsToTurnLimitCode(t *testing.T) {
	req := fixtureRequest(t)
	req.MaxTurns = 1
	writeFixture(t, req.Workspace, "inputs/input.txt", "fixture")
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(context.Context, anthropic.MessagesRequest, anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			return toolResult(ToolRead, `{"path":"inputs/input.txt"}`), nil
		})
	})
	got, err := r.Execute(context.Background(), req)
	if !errors.Is(err, ErrFailed) || FailureCode(err) != string(CodeTurnLimit) {
		t.Fatalf("err=%v code=%s", err, FailureCode(err))
	}
	if got.Text != "" || got.Diagnostic == nil || got.Diagnostic.Code != CodeTurnLimit || got.Diagnostic.FailureStage != StageLimit {
		t.Fatalf("diagnostic=%+v", got.Diagnostic)
	}
}

func TestNoProgressLoopMapsToLoopDetectedCode(t *testing.T) {
	req := fixtureRequest(t)
	req.MaxTurns = 12
	writeFixture(t, req.Workspace, "inputs/input.txt", "fixture")
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(context.Context, anthropic.MessagesRequest, anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			return toolResult(ToolRead, `{"path":"inputs/input.txt"}`), nil
		})
	})
	got, err := r.Execute(context.Background(), req)
	if FailureCode(err) != string(CodeLoopDetected) {
		t.Fatalf("err=%v code=%s", err, FailureCode(err))
	}
	if got.Diagnostic == nil || got.Diagnostic.Code != CodeLoopDetected || got.Diagnostic.FailureStage != StageLimit {
		t.Fatalf("diagnostic=%+v", got.Diagnostic)
	}
}

func TestToolCallBudgetMapsToToolLimitCode(t *testing.T) {
	req := fixtureRequest(t)
	req.MaxTurns = 12
	// One file per turn: each turn's fingerprint differs, so the loop guard stays quiet.
	for i := 1; i <= 9; i++ {
		writeFixture(t, req.Workspace, fmt.Sprintf("inputs/t%d.txt", i), "fixture")
	}
	turn := 0
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(context.Context, anthropic.MessagesRequest, anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			turn++
			return readCalls(turn), nil
		})
	})
	got, err := r.Execute(context.Background(), req)
	if FailureCode(err) != string(CodeToolLimit) {
		t.Fatalf("err=%v code=%s", err, FailureCode(err))
	}
	if got.Diagnostic == nil || got.Diagnostic.Code != CodeToolLimit || got.Diagnostic.FailureStage != StageLimit || got.ToolCalls != maxToolCalls+1 {
		t.Fatalf("diagnostic=%+v toolCalls=%d", got.Diagnostic, got.ToolCalls)
	}
}

func TestUnclassifiedStreamFailureStaysUnknown(t *testing.T) {
	req := fixtureRequest(t)
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(context.Context, anthropic.MessagesRequest, anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			return nil, errors.New("401 secret-api-key do-not-leak")
		})
	})
	_, err := r.Execute(context.Background(), req)
	if FailureCode(err) != string(CodeUnknown) {
		t.Fatalf("code=%s", FailureCode(err))
	}
}

func TestRunLimitCodeClassifiesOnlyKnownEndReasons(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		qr       query.Result
		maxTurns int
		want     ErrorCode
		ok       bool
	}{
		{"turns", errors.New("max turns reached (4)"), query.Result{}, 4, CodeTurnLimit, true},
		{"turns_other_budget", errors.New("max turns reached (4)"), query.Result{}, 3, "", false},
		{"loop", errors.New("loop guard: no progress"), query.Result{StopReason: "loop_guard_abort"}, 4, CodeLoopDetected, true},
		{"other_stop_reason", errors.New("loop guard: no progress"), query.Result{StopReason: "waiting_input"}, 4, "", false},
		{"generic", errors.New("private-error"), query.Result{}, 4, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := runLimitCode(tc.err, tc.qr, tc.maxTurns)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got=%q ok=%v", got, ok)
			}
		})
	}
}
