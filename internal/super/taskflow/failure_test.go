package taskflow

import (
	"testing"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
)

// Every safe code a Failed Run can carry today, from control and execution,
// with whether it is a definite failure of the worker's attempt. A code that
// is not here is covered by the "unknown means no" check below.
func TestBotFailedClassifiesEverySafeCode(t *testing.T) {
	codes := map[string]bool{
		// the worker's own attempt
		"verification_failed":                   true,
		string(execution.CodeTimeout):           true,
		string(execution.CodeBudgetExceeded):    true,
		string(execution.CodeOutputTruncated):   true,
		string(execution.CodeOutputEmpty):       true,
		string(execution.CodeOutputUnsupported): true,
		string(execution.CodeOutputInvalid):     true,
		string(execution.CodeOutputTooLarge):    true,
		string(execution.CodeOutputRefused):     true,
		"execution_turn_limit":                  true,
		"execution_tool_limit":                  true,
		"execution_loop_detected":               true,

		// shutdown, leases, authority, stops
		control.SafeInterrupted:                false,
		control.SafeAuthorityRevoked:           false,
		control.SafeIntakeCancelled:            false,
		"lease_lost":                           false,
		"verification_lease_lost":              false,
		"delivery_outcome_unknown":             false,
		"root_stopped":                         false,
		"cancelled":                            false,
		"cancel_requested":                     false,
		"operator_abandoned_no_retry":          false,
		"operator_stop_confirmed":              false,
		"outcome_still_unknown":                false,
		"operator_abandoned":                   false,
		"usage_unknown":                        false,
		"budget_violation":                     false,
		"verification_unavailable":             false,
		"verification_revision_required":       false,
		"artifact_provenance_mismatch":         false,
		"execution_failed":                     false,
		string(execution.CodeOK):               false,
		string(execution.CodeUnknown):          false,
		string(execution.CodeInvalidRequest):   false,
		string(execution.CodeUnavailable):      false, // recoverable, not the bot's
		string(execution.CodeAuthorityRevoked): false,
		string(execution.CodeBudgetDenied):     false,
		string(execution.CodeBudgetSettlement): false,
		string(execution.CodeCancelled):        false,
		string(execution.CodeNetwork):          false, // recoverable, not the bot's
		string(execution.CodeHTTPUnauthorized): false,
		string(execution.CodeHTTPForbidden):    false,
		string(execution.CodeHTTPRateLimited):  false,
		string(execution.CodeHTTPFailure):      false,
		string(execution.CodeBodyRead):         false,
		string(execution.CodeBodyTooLarge):     false,
		string(execution.CodeMediaType):        false,
		string(execution.CodeJSONInvalid):      false,
		string(execution.CodeUsageMissing):     false,
		string(execution.CodeUsageInvalid):     false,
		"":                                     false,
		"a_code_added_by_a_future_version":     false,
		"VERIFICATION_FAILED":                  false,
	}
	for code, want := range codes {
		if got := botFailed(control.Run{Status: control.Failed, SafeCode: code}); got != want {
			t.Errorf("code %q: botFailed = %v, want %v", code, got, want)
		}
	}
	// The table is exactly the allow-list: nothing it calls true is missing
	// from the code and nothing the code allows is missing from the table.
	for code := range attributable {
		if !codes[code] {
			t.Errorf("allow-listed code %q is not asserted true above", code)
		}
	}
}

func TestInterruptedJobVetoesAnAttributableRun(t *testing.T) {
	for _, jobCode := range []string{control.SafeInterrupted, "lease_lost"} {
		r := control.Run{Status: control.Failed, SafeCode: "verification_failed", Jobs: []control.Job{
			{Status: control.JobSucceeded}, {Status: control.JobFailed, SafeCode: jobCode},
		}}
		if botFailed(r) {
			t.Errorf("job code %q did not veto", jobCode)
		}
	}
	siblings := control.Run{Status: control.Failed, SafeCode: workerFaultCode, Jobs: []control.Job{
		{Status: control.JobFailed, SafeCode: workerFaultCode}, {Status: control.JobFailed, SafeCode: "root_stopped"}, {Status: control.JobQueued},
	}}
	if !botFailed(siblings) {
		t.Error("a sibling stopped by the failed root vetoed a real failure")
	}
}

const workerFaultCode = string(execution.CodeTimeout)

// Every safe code a Failed Run can carry today, with whether a worker Run and a
// review Run that fail with it are started again after a delay. A code that is
// not listed is covered by the "unknown means no" check.
func TestRecoverableRunClassifiesEverySafeCode(t *testing.T) {
	type verdict struct{ worker, review bool }
	codes := map[string]verdict{
		// the model line, not the bot or the task
		string(execution.CodeHTTPRateLimited): {true, true},
		string(execution.CodeUnavailable):     {true, true},
		string(execution.CodeNetwork):         {true, true},
		string(execution.CodeHTTPFailure):     {true, true},
		// an empty answer is a flaky reviewer, but a worker's own failure
		string(execution.CodeOutputEmpty): {false, true},

		// the bot's own attempt
		"verification_failed":                   {},
		string(execution.CodeTimeout):           {},
		string(execution.CodeBudgetExceeded):    {},
		string(execution.CodeOutputTruncated):   {},
		string(execution.CodeOutputUnsupported): {},
		string(execution.CodeOutputInvalid):     {},
		string(execution.CodeOutputTooLarge):    {},
		string(execution.CodeOutputRefused):     {},
		"execution_turn_limit":                  {},

		// everything else needs a person
		control.SafeInterrupted:                   {},
		control.SafeAuthorityRevoked:              {},
		control.SafeIntakeCancelled:               {},
		"lease_lost":                              {},
		"verification_lease_lost":                 {},
		"delivery_outcome_unknown":                {},
		"root_stopped":                            {},
		"cancelled":                               {},
		"cancel_requested":                        {},
		"operator_abandoned_no_retry":             {},
		"operator_stop_confirmed":                 {},
		"outcome_still_unknown":                   {},
		"operator_abandoned":                      {},
		"usage_unknown":                           {},
		"budget_violation":                        {},
		"verification_unavailable":                {},
		"verification_revision_required":          {},
		"artifact_provenance_mismatch":            {},
		"execution_failed":                        {},
		string(execution.CodeOK):                  {},
		string(execution.CodeUnknown):             {},
		string(execution.CodeInvalidRequest):      {},
		string(execution.CodeAuthorityRevoked):    {},
		string(execution.CodeBudgetDenied):        {},
		string(execution.CodeBudgetSettlement):    {},
		string(execution.CodeCancelled):           {},
		string(execution.CodeHTTPUnauthorized):    {},
		string(execution.CodeHTTPForbidden):       {},
		string(execution.CodeBodyRead):            {},
		string(execution.CodeBodyTooLarge):        {},
		string(execution.CodeMediaType):           {},
		string(execution.CodeJSONInvalid):         {},
		string(execution.CodeUsageMissing):        {},
		string(execution.CodeUsageInvalid):        {},
		string(execution.CodeArtifactRefused):     {},
		string(execution.CodeArtifactUnavailable): {},
		string(execution.CodeArtifactTooLarge):    {},
		"":                                        {},
		"a_code_added_by_a_future_version":        {},
		"EXECUTION_HTTP_RATE_LIMITED":             {},
	}
	for code, want := range codes {
		r := control.Run{Status: control.Failed, SafeCode: code}
		if got := recoverableRun(r, KindWorker); got != want.worker {
			t.Errorf("code %q: worker recoverable = %v, want %v", code, got, want.worker)
		}
		if got := recoverableRun(r, KindReview); got != want.review {
			t.Errorf("code %q: review recoverable = %v, want %v", code, got, want.review)
		}
	}
	// The table is exactly the allow-lists.
	for code := range recoverable {
		if !codes[code].worker || !codes[code].review {
			t.Errorf("recoverable code %q is not asserted true above", code)
		}
	}
	for code := range reviewRecoverable {
		if !codes[code].review {
			t.Errorf("review-recoverable code %q is not asserted true above", code)
		}
	}
	// A recoverable code is never also the bot's failure: the two paths exclude each other.
	for code := range recoverable {
		if attributable[code] {
			t.Errorf("code %q is both recoverable and attributable", code)
		}
	}
	// Every code a Run can carry from execution is classified above.
	for _, c := range []execution.ErrorCode{
		execution.CodeOK, execution.CodeUnknown, execution.CodeInvalidRequest, execution.CodeUnavailable, execution.CodeAuthorityRevoked,
		execution.CodeBudgetDenied, execution.CodeBudgetExceeded, execution.CodeBudgetSettlement, execution.CodeCancelled, execution.CodeTimeout,
		execution.CodeNetwork, execution.CodeHTTPUnauthorized, execution.CodeHTTPForbidden, execution.CodeHTTPRateLimited, execution.CodeHTTPFailure,
		execution.CodeBodyRead, execution.CodeBodyTooLarge, execution.CodeMediaType, execution.CodeJSONInvalid, execution.CodeUsageMissing,
		execution.CodeUsageInvalid, execution.CodeOutputTruncated, execution.CodeOutputEmpty, execution.CodeOutputUnsupported,
		execution.CodeOutputInvalid, execution.CodeOutputTooLarge, execution.CodeOutputRefused,
		execution.CodeArtifactRefused, execution.CodeArtifactUnavailable, execution.CodeArtifactTooLarge,
	} {
		if _, ok := codes[string(c)]; !ok {
			t.Errorf("execution code %q is not classified", c)
		}
	}
}

func TestInterruptedJobVetoesARecoverableRun(t *testing.T) {
	for _, jobCode := range []string{control.SafeInterrupted, "lease_lost"} {
		r := control.Run{Status: control.Failed, SafeCode: string(execution.CodeHTTPRateLimited), Jobs: []control.Job{{Status: control.JobFailed, SafeCode: jobCode}}}
		if recoverableRun(r, KindWorker) || recoverableRun(r, KindReview) {
			t.Errorf("job code %q did not veto", jobCode)
		}
	}
}
