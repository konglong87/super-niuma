package execution

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/observability"
	"github.com/konglong87/super-niuma/internal/query"
	"github.com/konglong87/super-niuma/internal/runtimeprofile"
	"github.com/konglong87/super-niuma/internal/telemetry"
	"github.com/konglong87/super-niuma/internal/tools"
)

// Runner never owns scheduling, background tasks, or interactive session state.
// resolve must return a trusted configuration, not load the worker workspace.
type Runner struct {
	resolve   func(context.Context) (config.Config, error)
	logger    *slog.Logger
	newClient func(config.Config) (query.MessageStreamer, error)
	sleep     func(context.Context, time.Duration) error // retry waits; tests replace it
}

func New(resolve func(context.Context) (config.Config, error), logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Runner{resolve: resolve, logger: logger, newClient: newHTTPStreamer}
}

func (r *Runner) Preflight(ctx context.Context, provider, model string) error {
	if ctx == nil {
		return ErrInvalid
	}
	_, err := r.RouteFingerprint(ctx, provider, model)
	return err
}

func (r *Runner) configuration(ctx context.Context, provider, model string) (config.Config, error) {
	if err := ctx.Err(); err != nil {
		return config.Config{}, err
	}
	if (provider != "" && !validID(provider)) || !validID(model) {
		return config.Config{}, ErrUnavailable
	}
	if r == nil || r.resolve == nil || r.newClient == nil {
		return config.Config{}, ErrUnavailable
	}
	cfg, err := r.resolve(ctx)
	if err != nil {
		return config.Config{}, safeError(ctx, ErrUnavailable)
	}
	// Select only a named route from the explicit resolver snapshot. Selection
	// never means trying the other routes if this one fails.
	if provider != "" && provider != cfg.SelectedProvider && !(cfg.SelectedProvider == "" && provider == cfg.Provider) {
		cfg, err = cfg.SelectProvider(provider)
		if err != nil {
			return config.Config{}, ErrUnavailable
		}
	}
	if cfg.SelectedProviderModel != "" && cfg.SelectedProviderModel != model {
		return config.Config{}, ErrUnavailable
	}
	cfg.FallbackProviders = nil
	cfg.Settings.Model = model
	if err := validateConfig(cfg); err != nil {
		return config.Config{}, err
	}
	return cfg, safeError(ctx, nil)
}

func (r *Runner) Execute(ctx context.Context, request Request) (result Result, retErr error) {
	defer func() {
		if retErr != nil && result.Diagnostic == nil {
			code := ErrorCode(FailureCode(retErr))
			d := Diagnostic{Code: code, FailureStage: stageForCode(code)}.safe()
			result.Diagnostic = &d
		}
	}()
	if ctx == nil {
		return result, ErrInvalid
	}
	prompt, system, err := validateRequest(request)
	if err != nil {
		return result, err
	}
	// Copy mutable inputs before creating this attempt's isolated capabilities.
	request.ReadPaths = append([]string(nil), request.ReadPaths...)
	request.WritePaths = append([]string(nil), request.WritePaths...)
	request.Artifacts = append([]ArtifactGrant(nil), request.Artifacts...)
	runCtx, cancel := context.WithCancel(telemetry.WithEmitter(observability.WithoutLogging(ctx), telemetry.NewEmitter()))
	defer cancel()
	state := &attemptState{request: request, cancel: cancel, logger: rLogger(r), retry: newRetryState(request.Retry, r.sleep)}
	state.log(actionAttemptStart, codeOK)
	defer func() {
		if state.diagnostic != nil {
			d := *state.diagnostic
			if retErr != nil && d.Code == CodeOK {
				d.Code = ErrorCode(FailureCode(retErr))
				d.FailureStage = stageForCode(d.Code)
			}
			d = d.safe()
			result.Diagnostic = &d
			state.diagnose(d)
		}
		state.log(actionAttemptEnd, errorCode(retErr))
	}()
	if err := state.authorize(runCtx); err != nil {
		return result, err
	}
	cfg, err := r.configuration(runCtx, request.Provider, request.Model)
	if err != nil {
		return result, err
	}
	fs, err := openWorkspace(request)
	if err != nil {
		return result, err
	}
	defer fs.Close()
	client, err := r.newClient(cfg)
	if err != nil {
		return result, ErrUnavailable
	}
	if transport, ok := client.(*httpStreamer); ok {
		transport.authorize = state.authorize
		transport.retry = state.retry
	}
	metered := &meteredStreamer{inner: client, state: state, usageKnown: true}
	registry := newRegistry(fs, state)
	sess := query.New(metered, registry, query.Options{
		RuntimeProfile:       runtimeprofile.ProfileBare,
		OverrideSystemPrompt: system, PromptMode: "chat", Effort: "off",
		Model: request.Model, MaxTurns: request.MaxTurns, MaxTokens: request.MaxOutputTokens,
		RunID: request.AttemptID, CWD: request.Workspace,
		MaxParallelReadOnlyTools: -1,
		// No hooks, recorder, tasks, MCP, attachments, discovery, compact or skills.
	})
	writer := &boundedWriter{state: state}
	qr, runErr := sess.RunWithCallbacks(runCtx, prompt, writer, query.RunCallbacks{
		OnToolCall: func(event query.ToolCallEvent) error {
			if err := state.authorize(runCtx); err != nil {
				return err
			}
			if _, ok := registry.Get(event.Name); !ok {
				return state.fail(ErrAuthority)
			}
			state.toolCalls++
			if state.toolCalls > maxToolCalls {
				return state.fail(codedFailure(CodeToolLimit))
			}
			return nil
		},
	})
	result.Usage, result.UsageKnown, result.ToolCalls = metered.usage, metered.usageKnown, state.toolCalls
	result.Retries, result.RetryWaitMS = state.retry.total, state.retry.waited.Milliseconds()
	result.Writes = append([]WriteReceipt(nil), state.writes...)
	if state.err != nil {
		return result, state.err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if runErr != nil {
		if code, ok := runLimitCode(runErr, qr, request.MaxTurns); ok {
			return result, state.fail(codedFailure(code))
		}
		return result, ErrFailed
	}
	if err := state.authorize(runCtx); err != nil {
		return result, err
	}
	if qr.PendingInteraction != nil {
		return result, state.fail(codedFailure(CodeOutputUnsupported))
	}
	if qr.StopReason == "max_tokens" || qr.StopReason == "length" {
		return result, state.fail(codedFailure(CodeOutputTruncated))
	}
	if qr.StopReason != stopComplete || !utf8.ValidString(qr.Response) {
		return result, state.fail(codedFailure(CodeOutputInvalid))
	}
	if strings.TrimSpace(qr.Response) == "" {
		return result, state.fail(codedFailure(CodeOutputEmpty))
	}
	if len(qr.Response) > MaxResultBytes {
		return result, state.fail(codedFailure(CodeOutputTooLarge))
	}
	result.Text = qr.Response
	return result, nil
}

func rLogger(r *Runner) *slog.Logger {
	if r != nil && r.logger != nil {
		return r.logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func safeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// runLimitCode names the query end reasons that are safe to classify. query
// exports no sentinel for them, so the exact message and the StopReason it sets
// are matched; the error text itself never reaches a code or a log.
func runLimitCode(runErr error, qr query.Result, maxTurns int) (ErrorCode, bool) {
	switch {
	case runErr.Error() == fmt.Sprintf("max turns reached (%d)", maxTurns):
		return CodeTurnLimit, true
	case qr.StopReason == "loop_guard_abort":
		return CodeLoopDetected, true
	}
	return "", false
}

func errorCode(err error) string {
	if err == nil {
		return codeOK
	}
	return FailureCode(err)
}

var _ Executor = (*Runner)(nil)
var _ tools.Tool = (*fileTool)(nil)
