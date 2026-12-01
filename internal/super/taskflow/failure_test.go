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
		string(execution.CodeUnavailable):      false,
		string(execution.CodeAuthorityRevoked): false,
		string(execution.CodeBudgetDenied):     false,
		string(execution.CodeBudgetSettlement): false,
		string(execution.CodeCancelled):        false,
		string(execution.CodeNetwork):          false,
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
