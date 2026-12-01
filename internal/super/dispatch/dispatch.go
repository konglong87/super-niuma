// Package dispatch decides which Bot takes a task and returns the decision as a
// task.Assignment. Rules come first and a model only breaks ties, so most
// decisions are free and reproducible; every decision names its basis.
//
// The package is a feature package: it imports only the standard library and
// kernel packages, and knows Bots only through Candidate.
package dispatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// RoleWorker is the only role that can receive a task.
const (
	RoleWorker   = "worker"
	RoleReviewer = "reviewer"
)

var (
	// ErrNoCandidate means no enabled, non-excluded worker is left to choose.
	ErrNoCandidate = errors.New("no candidate worker available")
	// ErrNeedsClarification means the task cannot be assigned without a person
	// picking a Bot. Use errors.As with *ClarifyError for the reason code.
	ErrNeedsClarification = errors.New("assignment needs clarification")
)

// Clarification codes. They are the only detail a caller or a log line gets.
const (
	CodeExplicitUnknown     = "explicit_unknown"
	CodeExplicitExcluded    = "explicit_excluded"
	CodeExplicitNotWorker   = "explicit_not_worker"
	CodeNoUsableDefault     = "no_usable_default"
	codeClassifierFailed    = "classifier_failed"
	codeClassifierTimeout   = "classifier_timeout"
	codeClassifierOutOfList = "classifier_out_of_range"
	codeClassifierInvalid   = "classifier_invalid"
	codeClassifierBudget    = "classifier_budget"
)

// ClarifyError is ErrNeedsClarification with the reason it was returned.
type ClarifyError struct{ Code string }

func (e *ClarifyError) Error() string { return ErrNeedsClarification.Error() + ": " + e.Code }
func (e *ClarifyError) Is(target error) bool {
	return target == ErrNeedsClarification
}

// Candidate is a Bot as dispatch sees it. The caller filters out disabled Bots.
type Candidate struct {
	Handle         string
	Responsibility string
	Role           string
}

// Rule maps keywords to a Bot. Matching is a case-insensitive substring search.
type Rule struct {
	Handle   string
	Keywords []string
}

// Input is one dispatch request. Text is untrusted user text.
type Input struct {
	Text          string
	Explicit      string      // handle given out of band; wins over a leading @handle in Text
	Candidates    []Candidate // every Bot of the scope, workers and reviewers
	Excluded      []string    // handles that must not be chosen, e.g. earlier failed attempts
	Rules         []Rule      // checked in order
	DefaultHandle string      // fallback when no classifier answer is available
}

// Classifier picks one handle among the candidates, which are all eligible
// workers. It returns the handle, a short reason and the model that decided.
// Implementations must honour ctx; the caller validates the answer.
type Classifier interface {
	Classify(ctx context.Context, text string, candidates []Candidate) (handle, reason, model string, err error)
}

// Dispatcher turns an Input into a task.Assignment.
type Dispatcher struct {
	classifier Classifier
	logger     *slog.Logger
}

// New returns a Dispatcher. A nil classifier means rules and the default
// handle decide alone; a nil logger discards logs.
func New(classifier Classifier, logger *slog.Logger) *Dispatcher {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Dispatcher{classifier: classifier, logger: logger}
}

// Decide returns the assignment for in, in this order: explicit handle, no
// candidate / single candidate, keyword rules, classifier, default handle. The
// task service fills TaskID, Attempt and DecidedAt; everything else is set here
// and passes task.Assignment.Validate. Errors: control.ErrInvalid for a
// malformed input, ErrNoCandidate, ErrNeedsClarification, or ctx's error when
// the caller gave up.
func (d *Dispatcher) Decide(ctx context.Context, in Input) (task.Assignment, error) {
	if err := ctx.Err(); err != nil {
		return task.Assignment{}, err
	}
	eligible, excluded, err := prepare(in)
	if err != nil {
		return task.Assignment{}, err
	}
	pick := func(handle string, basis task.Basis, reason, model string) (task.Assignment, error) {
		a := task.Assignment{
			Assignee: handle, Candidates: handles(eligible), Excluded: excluded,
			Basis: basis, Model: model, Reason: truncate(reason, task.MaxReasonBytes),
		}
		probe := a
		probe.TaskID, probe.Attempt, probe.DecidedAt = "probe", 1, probeTime
		if probe.Validate() != nil {
			return task.Assignment{}, control.ErrInvalid
		}
		d.logger.InfoContext(ctx, "Super dispatch decided", "action", "dispatch.decided", "basis", string(basis))
		return a, nil
	}
	clarify := func(code string) (task.Assignment, error) {
		d.logger.InfoContext(ctx, "Super dispatch needs clarification", "action", "dispatch.clarify", "code", code)
		return task.Assignment{}, &ClarifyError{Code: code}
	}

	// 1. Explicit handle: any problem stops here, nothing else is tried.
	if want, ok := explicitHandle(in); ok {
		if find(eligible, want) {
			return pick(want, task.BasisExplicit, "显式指定", "")
		}
		switch {
		case contains(excluded, want):
			return clarify(CodeExplicitExcluded)
		case isNonWorker(in.Candidates, want):
			return clarify(CodeExplicitNotWorker)
		}
		return clarify(CodeExplicitUnknown)
	}
	// 2. Nothing or one thing to choose from.
	switch len(eligible) {
	case 0:
		return task.Assignment{}, ErrNoCandidate
	case 1:
		return pick(eligible[0].Handle, task.BasisRule, "唯一可选", "")
	}
	// 3. Keyword rules, first hit in order. A rule for a Bot that cannot be
	// chosen is skipped, not an error.
	lower := strings.ToLower(in.Text)
	for _, r := range in.Rules {
		if !find(eligible, r.Handle) {
			continue
		}
		for _, kw := range r.Keywords {
			if k := strings.ToLower(strings.TrimSpace(kw)); k != "" && strings.Contains(lower, k) {
				return pick(r.Handle, task.BasisRule, "关键词命中："+kw, "")
			}
		}
	}
	// 4. Model classifier. Any failure falls through to the default handle;
	// only the code is logged, never the text or the model's output.
	fallbackReason := "分类器未配置，使用默认对象"
	if d.classifier != nil {
		handle, reason, model, cerr := d.classifier.Classify(ctx, in.Text, append([]Candidate(nil), eligible...))
		if cerr == nil {
			switch {
			case !find(eligible, handle):
				cerr = errOutOfList
			case model == "" || !utf8.ValidString(model) || len(model) > task.MaxModelBytes:
				cerr = errBadModel
			default:
				return pick(handle, task.BasisLLM, cleanReason(reason, "模型选择"), model)
			}
		}
		if err := ctx.Err(); err != nil {
			return task.Assignment{}, err
		}
		code := codeClassifierFailed
		switch {
		case errors.Is(cerr, context.DeadlineExceeded):
			code = codeClassifierTimeout
		case cerr == errOutOfList:
			code = codeClassifierOutOfList
		case cerr == errBadModel:
			code = codeClassifierInvalid
		case errors.Is(cerr, execution.ErrBudget):
			code = codeClassifierBudget
		}
		d.logger.WarnContext(ctx, "Super dispatch classifier unusable", "action", "dispatch.classifier", "code", code)
		fallbackReason = "分类器失败，使用默认对象"
	}
	// 5. Default handle, if it can be chosen.
	if in.DefaultHandle != "" && find(eligible, in.DefaultHandle) {
		return pick(in.DefaultHandle, task.BasisFallback, fallbackReason, "")
	}
	return clarify(CodeNoUsableDefault)
}

// probeTime stands in for DecidedAt when checking the result against
// task.Assignment.Validate; the task service sets the real value.
var probeTime = time.Unix(1, 0)

var (
	errOutOfList = errors.New("classifier chose a handle outside the candidates")
	errBadModel  = errors.New("classifier returned no usable model name")
)

// prepare validates the input and returns the eligible workers and the
// de-duplicated exclusion list, both in input order and never nil.
func prepare(in Input) ([]Candidate, []string, error) {
	if strings.TrimSpace(in.Text) == "" || !utf8.ValidString(in.Text) {
		return nil, nil, control.ErrInvalid
	}
	excluded := []string{}
	for _, h := range in.Excluded {
		if !control.ValidID(h) {
			return nil, nil, control.ErrInvalid
		}
		if !contains(excluded, h) {
			excluded = append(excluded, h)
		}
	}
	seen := map[string]bool{}
	eligible := []Candidate{}
	for _, c := range in.Candidates {
		if !control.ValidID(c.Handle) || seen[c.Handle] || (c.Role != RoleWorker && c.Role != RoleReviewer) {
			return nil, nil, control.ErrInvalid
		}
		seen[c.Handle] = true
		if c.Role == RoleWorker && !contains(excluded, c.Handle) {
			eligible = append(eligible, c)
		}
	}
	// An assignment can record at most task.MaxHandles of each; refuse now
	// rather than after a model call.
	if len(eligible) > task.MaxHandles || len(excluded) > task.MaxHandles {
		return nil, nil, control.ErrInvalid
	}
	return eligible, excluded, nil
}

// explicitHandle returns the handle the caller named, either in Input.Explicit
// or as a leading @handle in the text. The token is the longest run of handle
// characters and dots, minus trailing dots, so "@bob." means bob but
// "@bob.smith" names nobody.
func explicitHandle(in Input) (string, bool) {
	if in.Explicit != "" {
		return in.Explicit, true
	}
	t := strings.TrimLeft(in.Text, " \t\r\n")
	if !strings.HasPrefix(t, "@") {
		return "", false
	}
	t = t[1:]
	end := 0
	for end < len(t) && (t[end] >= 'a' && t[end] <= 'z' || t[end] >= 'A' && t[end] <= 'Z' || t[end] >= '0' && t[end] <= '9' || strings.IndexByte("-_.", t[end]) >= 0) {
		end++
	}
	tok := strings.TrimRight(t[:end], ".")
	return tok, tok != ""
}

func isNonWorker(all []Candidate, handle string) bool {
	for _, c := range all {
		if c.Handle == handle {
			return c.Role != RoleWorker
		}
	}
	return false
}

func find(list []Candidate, handle string) bool {
	for _, c := range list {
		if c.Handle == handle {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func handles(list []Candidate) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = c.Handle
	}
	return out
}

// cleanReason makes model-written text safe for an audit record: valid UTF-8,
// no control characters, trimmed.
func cleanReason(s, empty string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if s = strings.TrimSpace(s); s == "" {
		return empty
	}
	return s
}

// truncate cuts s to at most max bytes without splitting a UTF-8 character.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
