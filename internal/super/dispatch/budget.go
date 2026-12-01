package dispatch

import (
	"context"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
)

// UsageLedger is the durable per-scope, per-day (UTC) token account the
// classifier's budget is kept in. Reserve fails when what is used plus what is
// reserved plus the new reservation would pass limit; the check and the
// booking must be one atomic step.
type UsageLedger interface {
	ReserveClassifierUsage(ctx context.Context, scope, day string, input, output, limit int) error
	SettleClassifierUsage(ctx context.Context, scope, day string, reservedInput, reservedOutput, actualInput, actualOutput int) error
}

const usageDayLayout = "2006-01-02"

type heldUsage struct {
	day           string
	input, output int
}

// LedgerBudget is an execution.Budget that charges one scope's daily token
// allowance. It follows the control plane's semantics: every model request
// reserves first; settling replaces the reservation with the real usage, and
// a request whose usage is unknown keeps its whole reservation charged.
type LedgerBudget struct {
	ledger UsageLedger
	scope  string
	limit  int
	now    func() time.Time

	mu   sync.Mutex
	held map[string]heldUsage
}

// NewLedgerBudget returns a budget of dailyTokens per UTC day for scope, or an
// error when dailyTokens is not positive. A nil now means time.Now.
func NewLedgerBudget(ledger UsageLedger, scope string, dailyTokens int, now func() time.Time) (*LedgerBudget, error) {
	if ledger == nil || !control.ValidID(scope) || dailyTokens < 1 {
		return nil, control.ErrInvalid
	}
	if now == nil {
		now = time.Now
	}
	return &LedgerBudget{ledger: ledger, scope: scope, limit: dailyTokens, now: now, held: map[string]heldUsage{}}, nil
}

// Reserve implements execution.Budget. Any refusal or ledger failure is
// execution.ErrBudget: a classification nobody can pay for must not run.
func (b *LedgerBudget) Reserve(ctx context.Context, id string, input, output int) error {
	if !control.ValidID(id) || input < 0 || output < 1 || input > control.MaxBudgetTokens || output > control.MaxBudgetTokens {
		return execution.ErrBudget
	}
	day := b.now().UTC().Format(usageDayLayout)
	b.mu.Lock()
	_, dup := b.held[id]
	b.mu.Unlock()
	if dup {
		return execution.ErrBudget
	}
	if err := b.ledger.ReserveClassifierUsage(ctx, b.scope, day, input, output, b.limit); err != nil {
		return execution.ErrBudget
	}
	b.mu.Lock()
	b.held[id] = heldUsage{day: day, input: input, output: output}
	b.mu.Unlock()
	return nil
}

// Settle implements execution.Budget. Unknown usage leaves the reservation in
// the ledger as the day's charge; known usage replaces it, even when it is
// larger than what was reserved.
func (b *LedgerBudget) Settle(ctx context.Context, id string, u execution.Usage, known bool) error {
	b.mu.Lock()
	h, ok := b.held[id]
	delete(b.held, id)
	b.mu.Unlock()
	if !ok {
		return execution.ErrBudget
	}
	if !known {
		return nil
	}
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.InputTokens > control.MaxBudgetTokens || u.OutputTokens > control.MaxBudgetTokens {
		return execution.ErrBudget
	}
	if err := b.ledger.SettleClassifierUsage(ctx, b.scope, h.day, h.input, h.output, u.InputTokens, u.OutputTokens); err != nil {
		return execution.ErrBudget
	}
	return nil
}
