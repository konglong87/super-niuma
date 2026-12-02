package taskflow

import (
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
)

// attributable lists the safe codes of a Failed Run that can be put down to
// the worker's own attempt: the work failed independent verification, the
// attempt ran out of time or budget, or the model's output was unusable.
// Anything else - infrastructure, provider, authority, lease or shutdown
// problems, and every code not listed here - is not the bot's definite
// failure, so the task is blocked for a person to look at, not reassigned.
var attributable = map[string]bool{
	"verification_failed":                   true,
	string(execution.CodeTimeout):           true,
	string(execution.CodeBudgetExceeded):    true,
	string(execution.CodeOutputTruncated):   true,
	string(execution.CodeOutputEmpty):       true,
	string(execution.CodeOutputUnsupported): true,
	string(execution.CodeOutputInvalid):     true,
	string(execution.CodeOutputTooLarge):    true,
	string(execution.CodeOutputRefused):     true,
	// The run used up its turns without a final answer: the bot's own failure.
	// TODO: this is the literal of the safe code the execution package adds in
	// the same milestone; once that change is merged, refer to the constant.
	"execution_turn_limit": true,
}

// recoverable lists the safe codes of a Failed Run that say the model line, not
// the bot or the task, was at fault, and that a later attempt may well not hit:
// the provider throttled the request, the line was unreachable, or the
// upstream kept answering with an error after the executor's own retries ran
// out. Such a Run is started again after a delay instead of being blocked or
// counted against the bot. A code that is not listed here, and every code in
// attributable, never takes this path.
var recoverable = map[string]bool{
	string(execution.CodeHTTPRateLimited): true,
	string(execution.CodeUnavailable):     true,
	string(execution.CodeNetwork):         true,
	string(execution.CodeHTTPFailure):     true,
}

// reviewRecoverable lists the codes that are recoverable for a review Run on
// top of recoverable: a reviewer that answers with nothing is a flaky model,
// not a verdict, so the review is asked again. A worker that does the same is
// the bot's failure (see attributable).
var reviewRecoverable = map[string]bool{
	string(execution.CodeOutputEmpty): true,
}

// Safe codes recorded when a delivered review Run did not carry a usable
// verdict. They are produced here, never by a Run.
const (
	codeVerdictEmpty   = "review_verdict_empty"
	codeVerdictInvalid = "review_verdict_invalid"
)

// interruptions are job-level codes that prove the process, not the bot, ended
// an attempt. One of them vetoes an attributable Run code.
var interruptions = map[string]bool{
	control.SafeInterrupted: true,
	"lease_lost":            true,
}

// botFailed reports whether a Failed Run is a definite failure of the worker's
// attempt. When in doubt it says no.
func botFailed(r control.Run) bool {
	if !attributable[r.SafeCode] {
		return false
	}
	for _, j := range r.Jobs {
		if interruptions[j.SafeCode] {
			return false
		}
	}
	return true
}

// recoverableRun reports whether a Failed Run of the given kind failed in a way
// that is worth starting again later. Like botFailed it says no when in doubt;
// an interruption of the process vetoes it the same way.
func recoverableRun(r control.Run, kind Kind) bool {
	if !recoverable[r.SafeCode] && !(kind == KindReview && reviewRecoverable[r.SafeCode]) {
		return false
	}
	for _, j := range r.Jobs {
		if interruptions[j.SafeCode] {
			return false
		}
	}
	return true
}
