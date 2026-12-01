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
}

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
