package dispatch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

const (
	okClassifierReply = `{"handle":"bob","reason":"前端"}`
	// Anthropic-shaped replies, as the real executor reads them.
	truncatedModelReply = `{"role":"assistant","content":[{"type":"text","text":"{\"handle\":\"bo"}],"stop_reason":"max_tokens","usage":{"input_tokens":20,"output_tokens":1024}}`
	bobModelReply       = `{"role":"assistant","content":[{"type":"text","text":"{\"handle\":\"bob\",\"reason\":\"前端\"}"}],"stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":12}}`
	emptyModelReply     = `{"role":"assistant","content":[],"stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":3}}`
)

// scriptStep is one model outcome: a reply text, or an executor error.
type scriptStep struct {
	text string
	err  error
}

// scriptedExecutor plays the model one step per request that reaches it. Like
// the real executor it reserves before each request and settles after it, so
// a refused reservation sends nothing.
type scriptedExecutor struct {
	steps []scriptStep
	sent  int // requests that reached the model
}

func (s *scriptedExecutor) Execute(ctx context.Context, r execution.Request) (execution.Result, error) {
	if err := r.Budget.Reserve(ctx, r.AttemptID, 100, r.MaxOutputTokens); err != nil {
		return execution.Result{}, err
	}
	st := s.steps[min(s.sent, len(s.steps)-1)]
	s.sent++
	if err := r.Budget.Settle(ctx, r.AttemptID, execution.Usage{InputTokens: 100, OutputTokens: 10}, true); err != nil {
		return execution.Result{}, err
	}
	if st.err != nil {
		return execution.Result{}, st.err
	}
	return execution.Result{Text: st.text}, nil
}

// meterBudget grants allow reservations and refuses the rest, the way a daily
// allowance does once earlier requests have used it up.
type meterBudget struct {
	allow, granted int
}

func (b *meterBudget) Reserve(context.Context, string, int, int) error {
	if b.granted >= b.allow {
		return execution.ErrBudget
	}
	b.granted++
	return nil
}

func (b *meterBudget) Settle(context.Context, string, execution.Usage, bool) error { return nil }

// modelServer answers /v1/messages with bodies in order; the last one repeats.
// It counts the requests that reached it.
func modelServer(t *testing.T, bodies ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, bodies[min(n, len(bodies))-1])
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// realClassifier runs the classifier on the real execution runner against url,
// so truncation and empty output reach it with the codes production uses.
func realClassifier(t *testing.T, url string, budget execution.Budget, logger *slog.Logger) *ExecClassifier {
	t.Helper()
	cfg := config.Config{Provider: "anthropic", SelectedProvider: "fixture", BaseURL: url, APIKey: "test-key", Settings: config.Settings{Model: "fixture-model"}}
	ex := execution.New(func(context.Context) (config.Config, error) { return cfg, nil }, nil)
	// The executor only accepts a workspace path with no symlinks (macOS temp
	// directories sit behind one), so resolve it first.
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "fixture-model", Workspace: ws, Budget: budget, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClassifierTokenCap(t *testing.T) {
	if classifierMaxTokens != 1024 {
		t.Fatalf("classifierMaxTokens = %d, want 1024", classifierMaxTokens)
	}
}

func TestClassifierRetryRules(t *testing.T) {
	cases := []struct {
		name    string
		steps   []scriptStep
		budget  execution.Budget // nil: the classifier's own one-shot per attempt
		sent    int              // requests that reached the model
		wantErr error            // nil: a handle must come back
	}{
		{"empty output is retried", []scriptStep{{text: ""}, {text: okClassifierReply}}, &meterBudget{allow: 2}, 2, nil},
		{"blank output is retried", []scriptStep{{text: " \n"}, {text: okClassifierReply}}, nil, 2, nil},
		{"empty twice gives up", []scriptStep{{text: ""}}, &meterBudget{allow: 2}, 2, ErrClassifierOutput},
		{"invalid json is not retried", []scriptStep{{text: "bob"}, {text: okClassifierReply}}, &meterBudget{allow: 2}, 1, ErrClassifierOutput},
		{"extra field is not retried", []scriptStep{{text: `{"handle":"bob","x":1}`}, {text: okClassifierReply}}, &meterBudget{allow: 2}, 1, ErrClassifierOutput},
		{"executor failure is not retried", []scriptStep{{err: execution.ErrFailed}, {text: okClassifierReply}}, &meterBudget{allow: 2}, 1, execution.ErrFailed},
		{"refused retry sends nothing", []scriptStep{{text: ""}, {text: okClassifierReply}}, &meterBudget{allow: 1}, 1, execution.ErrBudget},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &scriptedExecutor{steps: tc.steps}
			c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "classify-1", Workspace: "/work/empty", Budget: tc.budget})
			if err != nil {
				t.Fatal(err)
			}
			h, _, _, err := c.Classify(context.Background(), "做个页面", team())
			if ex.sent != tc.sent {
				t.Fatalf("model requests = %d, want %d", ex.sent, tc.sent)
			}
			if tc.wantErr == nil {
				if err != nil || h != "bob" {
					t.Fatalf("got %q, %v", h, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) || h != "" {
				t.Fatalf("got %q, %v; want %v", h, err, tc.wantErr)
			}
		})
	}
}

func TestClassifierOutOfListIsNotRetried(t *testing.T) {
	ex := &scriptedExecutor{steps: []scriptStep{{text: `{"handle":"zed","reason":"r"}`}, {text: okClassifierReply}}}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "classify-1", Workspace: "/work/empty", Budget: &meterBudget{allow: 2}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(c, nil).Decide(context.Background(), Input{Text: "做个页面", Candidates: team(), DefaultHandle: "dave"})
	if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback || ex.sent != 1 {
		t.Fatalf("got %+v, %v after %d requests", a, err, ex.sent)
	}
}

func TestClassifierDoesNotRetryTimeoutOrCancel(t *testing.T) {
	ex := &fakeExecutor{wait: true}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "m", Workspace: "/work/empty", Timeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := c.Classify(context.Background(), "x", team()); !errors.Is(err, context.DeadlineExceeded) || len(ex.got) != 1 {
		t.Fatalf("timeout: err = %v after %d requests", err, len(ex.got))
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	ex = &fakeExecutor{wait: true}
	if _, _, _, err := newClassifier(t, ex).Classify(cancelled, "x", team()); err == nil || len(ex.got) != 1 {
		t.Fatalf("cancel: err = %v after %d requests", err, len(ex.got))
	}
}

func TestClassifierRetriesTruncatedOutputOnce(t *testing.T) {
	srv, calls := modelServer(t, truncatedModelReply, bobModelReply)
	c := realClassifier(t, srv.URL, &meterBudget{allow: 2}, nil)
	h, reason, model, err := c.Classify(context.Background(), "做个页面", team())
	if err != nil || h != "bob" || reason != "前端" || model != "fixture-model" {
		t.Fatalf("got %q %q %q %v", h, reason, model, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("model requests = %d, want 2", calls.Load())
	}
}

func TestClassifierFallsBackAfterTwoTruncations(t *testing.T) {
	srv, calls := modelServer(t, truncatedModelReply)
	d := New(realClassifier(t, srv.URL, &meterBudget{allow: 2}, nil), nil)
	in := Input{Text: "做个页面", Candidates: team(), DefaultHandle: "dave"}
	a, err := d.Decide(context.Background(), in)
	if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback || calls.Load() != 2 {
		t.Fatalf("got %+v, %v after %d requests", a, err, calls.Load())
	}
	in.DefaultHandle = ""
	var ce *ClarifyError
	if _, err := d.Decide(context.Background(), in); !errors.As(err, &ce) || ce.Code != CodeNoUsableDefault {
		t.Fatalf("clarification expected: %v", err)
	}
}

func TestClassifierRetriesEmptyModelOutput(t *testing.T) {
	srv, calls := modelServer(t, emptyModelReply, bobModelReply)
	c := realClassifier(t, srv.URL, &meterBudget{allow: 2}, nil)
	h, _, _, err := c.Classify(context.Background(), "做个页面", team())
	if err != nil || h != "bob" || calls.Load() != 2 {
		t.Fatalf("got %q, %v after %d requests", h, err, calls.Load())
	}
}

func TestClassifierRefusedRetryNeverReachesModel(t *testing.T) {
	srv, calls := modelServer(t, truncatedModelReply)
	d := New(realClassifier(t, srv.URL, &meterBudget{allow: 1}, nil), nil)
	a, err := d.Decide(context.Background(), Input{Text: "做个页面", Candidates: team(), DefaultHandle: "dave"})
	if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback || calls.Load() != 1 {
		t.Fatalf("got %+v, %v after %d requests", a, err, calls.Load())
	}
}

func TestClassifierRetryLogsOnlyCodeAndCount(t *testing.T) {
	srv, _ := modelServer(t, truncatedModelReply, bobModelReply)
	var buf bytes.Buffer
	c := realClassifier(t, srv.URL, &meterBudget{allow: 2}, slog.New(slog.NewTextHandler(&buf, nil)))
	if _, _, _, err := c.Classify(context.Background(), "做个页面", team()); err != nil {
		t.Fatal(err)
	}
	logs := buf.String()
	if !strings.Contains(logs, "dispatch.classifier.retry") || !strings.Contains(logs, string(execution.CodeOutputTruncated)) {
		t.Fatalf("missing retry line: %s", logs)
	}
	for _, leak := range []string{"handle", "前端", "做个页面"} {
		if strings.Contains(logs, leak) {
			t.Fatalf("log leaks %q: %s", leak, logs)
		}
	}
}
