package dispatch

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// memLedger is an in-memory UsageLedger with the same rules as the durable one:
// the limit check and the booking are one step under the lock.
type memLedger struct {
	mu   sync.Mutex
	rows map[string]*[4]int // scope|day -> reserved in/out, actual in/out
}

func (m *memLedger) row(scope, day string) *[4]int {
	if m.rows == nil {
		m.rows = map[string]*[4]int{}
	}
	k := scope + "|" + day
	if m.rows[k] == nil {
		m.rows[k] = &[4]int{}
	}
	return m.rows[k]
}

func (m *memLedger) ReserveClassifierUsage(_ context.Context, scope, day string, in, out, limit int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.row(scope, day)
	if r[0]+r[1]+r[2]+r[3]+in+out > limit {
		return errors.New("limit")
	}
	r[0] += in
	r[1] += out
	return nil
}

func (m *memLedger) SettleClassifierUsage(_ context.Context, scope, day string, rin, rout, ain, aout int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.row(scope, day)
	r[0] -= rin
	r[1] -= rout
	r[2] += ain
	r[3] += aout
	return nil
}

func (m *memLedger) get(scope, day string) [4]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.row(scope, day)
}

func newBudget(t *testing.T, l UsageLedger, limit int, now func() time.Time) *LedgerBudget {
	t.Helper()
	b, err := NewLedgerBudget(l, "team", limit, now)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func clockAt(t *time.Time) func() time.Time { return func() time.Time { return *t } }

func TestLedgerBudgetReserveSettleAndUnknownUsage(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	l := &memLedger{}
	b := newBudget(t, l, 1000, clockAt(&now))
	const day = "2026-12-01"

	if err := b.Reserve(ctx, "r.1", 300, 100); err != nil {
		t.Fatal(err)
	}
	if got := l.get("team", day); got != [4]int{300, 100, 0, 0} {
		t.Fatalf("after reserve %v", got)
	}
	// Known usage replaces the reservation.
	if err := b.Settle(ctx, "r.1", execution.Usage{InputTokens: 120, OutputTokens: 30}, true); err != nil {
		t.Fatal(err)
	}
	if got := l.get("team", day); got != [4]int{0, 0, 120, 30} {
		t.Fatalf("after settle %v", got)
	}
	// Unknown usage keeps the whole reservation charged.
	if err := b.Reserve(ctx, "r.2", 400, 100); err != nil {
		t.Fatal(err)
	}
	if err := b.Settle(ctx, "r.2", execution.Usage{InputTokens: 1, OutputTokens: 1}, false); err != nil {
		t.Fatal(err)
	}
	if got := l.get("team", day); got != [4]int{400, 100, 120, 30} {
		t.Fatalf("after unknown settle %v", got)
	}
	// 650 used or held: 350 left. 351 is refused, 350 fits exactly.
	if err := b.Reserve(ctx, "r.3", 300, 51); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("over the limit: %v", err)
	}
	if err := b.Reserve(ctx, "r.4", 300, 50); err != nil {
		t.Fatal(err)
	}
	if err := b.Reserve(ctx, "r.5", 1, 1); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("full: %v", err)
	}
	// Real usage above the reservation is recorded in full and tightens later checks.
	if err := b.Settle(ctx, "r.4", execution.Usage{InputTokens: 900, OutputTokens: 60}, true); err != nil {
		t.Fatal(err)
	}
	if got := l.get("team", day); got != [4]int{400, 100, 1020, 90} {
		t.Fatalf("after overrun %v", got)
	}
}

func TestLedgerBudgetRejectsBadCalls(t *testing.T) {
	ctx := context.Background()
	l := &memLedger{}
	b := newBudget(t, l, 1000, nil)
	for _, c := range []struct {
		id      string
		in, out int
	}{{"", 1, 1}, {"bad id", 1, 1}, {"a", -1, 1}, {"a", 1, 0}, {"a", 1, 3000000}} {
		if err := b.Reserve(ctx, c.id, c.in, c.out); !errors.Is(err, execution.ErrBudget) {
			t.Errorf("%+v accepted: %v", c, err)
		}
	}
	if err := b.Reserve(ctx, "a", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.Reserve(ctx, "a", 1, 1); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("duplicate id: %v", err)
	}
	if err := b.Settle(ctx, "nope", execution.Usage{}, true); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("unknown id: %v", err)
	}
	if err := b.Settle(ctx, "a", execution.Usage{InputTokens: -1}, true); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("negative usage: %v", err)
	}
	if _, err := NewLedgerBudget(nil, "team", 1, nil); err == nil {
		t.Fatal("nil ledger accepted")
	}
	if _, err := NewLedgerBudget(l, "team", 0, nil); err == nil {
		t.Fatal("zero allowance accepted")
	}
	if _, err := NewLedgerBudget(l, "Bad Scope", 1, nil); err == nil {
		t.Fatal("bad scope accepted")
	}
}

func TestLedgerBudgetResetsEachUTCDay(t *testing.T) {
	ctx := context.Background()
	// 23:30 at UTC-5 is already the next day in UTC.
	zone := time.FixedZone("west", -5*3600)
	now := time.Date(2026, 12, 1, 18, 59, 0, 0, zone) // 23:59 UTC on Dec 1
	l := &memLedger{}
	b := newBudget(t, l, 100, clockAt(&now))
	if err := b.Reserve(ctx, "d1", 50, 50); err != nil {
		t.Fatal(err)
	}
	if err := b.Reserve(ctx, "d1b", 1, 1); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("day one is full: %v", err)
	}
	now = now.Add(2 * time.Minute) // 00:01 UTC on Dec 2
	if err := b.Reserve(ctx, "d2", 50, 50); err != nil {
		t.Fatalf("a new UTC day starts empty: %v", err)
	}
	if got := l.get("team", "2026-12-01"); got != [4]int{50, 50, 0, 0} {
		t.Fatalf("day one %v", got)
	}
	if got := l.get("team", "2026-12-02"); got != [4]int{50, 50, 0, 0} {
		t.Fatalf("day two %v", got)
	}
	// A request settles against the day it reserved on, even after midnight.
	if err := b.Settle(ctx, "d1", execution.Usage{InputTokens: 10, OutputTokens: 5}, true); err != nil {
		t.Fatal(err)
	}
	if got := l.get("team", "2026-12-01"); got != [4]int{0, 0, 10, 5} {
		t.Fatalf("day one after settle %v", got)
	}
	if got := l.get("team", "2026-12-02"); got != [4]int{50, 50, 0, 0} {
		t.Fatalf("day two must not change: %v", got)
	}
}

func TestLedgerBudgetNeverOvershootsUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	l := &memLedger{}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	b := newBudget(t, l, 1000, clockAt(&now))
	var granted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "c." + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26))
			if b.Reserve(ctx, id, 80, 20) == nil {
				granted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if granted.Load() != 10 {
		t.Fatalf("granted %d reservations of 100 against 1000", granted.Load())
	}
	got := l.get("team", "2026-12-01")
	if got[0]+got[1] != 1000 {
		t.Fatalf("ledger holds %v", got)
	}
}

func TestExecClassifierChargesTheBudget(t *testing.T) {
	ctx := context.Background()
	l := &memLedger{}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	b := newBudget(t, l, 100000, clockAt(&now))
	ex := &budgetExecutor{text: `{"handle":"bob","reason":"前端"}`, usage: &execution.Usage{InputTokens: 40, OutputTokens: 10}}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "classify-1", Workspace: "/work/empty", Budget: b})
	if err != nil {
		t.Fatal(err)
	}
	// With a budget the classifier is no longer limited to one request, and
	// every Classify call is charged.
	for i := 0; i < 3; i++ {
		if _, _, _, err := c.Classify(ctx, "做个页面", team()[:2]); err != nil {
			t.Fatal(err)
		}
	}
	if got := l.get("team", "2026-12-01"); got != [4]int{0, 0, 120, 30} {
		t.Fatalf("ledger %v", got)
	}
	if ex.reserved[0] <= 0 || ex.reserved[1] != classifierMaxTokens {
		t.Fatalf("reserved %v", ex.reserved)
	}
}

func TestExecClassifierBudgetRefusalFallsBackToDefault(t *testing.T) {
	ctx := context.Background()
	l := &memLedger{}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	b := newBudget(t, l, 100, clockAt(&now)) // less than one request's reservation
	ex := &budgetExecutor{text: `{"handle":"bob","reason":"SECRET-MODEL-OUTPUT"}`}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "classify-1", Workspace: "/work/empty", Budget: b})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	d := New(c, slog.New(slog.NewTextHandler(&buf, nil)))
	in := Input{Text: "SECRET-TASK-TEXT 做个页面", Candidates: team(), DefaultHandle: "dave"}

	a, err := d.Decide(ctx, in)
	if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback || a.Model != "" {
		t.Fatalf("default bot expected: %+v %v", a, err)
	}
	if ex.sent != 0 {
		t.Fatal("the model must not be asked once the budget refuses")
	}
	logs := buf.String()
	if !strings.Contains(logs, "classifier_budget") {
		t.Fatalf("missing budget code in logs: %s", logs)
	}
	for _, leak := range []string{"SECRET-TASK-TEXT", "SECRET-MODEL-OUTPUT"} {
		if strings.Contains(logs, leak) {
			t.Fatalf("log leaks %q", leak)
		}
	}

	// No default Bot: a person has to choose.
	in.DefaultHandle = ""
	_, err = d.Decide(ctx, in)
	var ce *ClarifyError
	if !errors.As(err, &ce) || ce.Code != CodeNoUsableDefault {
		t.Fatalf("clarification expected: %v", err)
	}
}

func TestExecClassifierWithoutBudgetStaysOneShot(t *testing.T) {
	ex := &budgetExecutor{text: `{"handle":"bob","reason":""}`, second: true}
	c, err := NewExecClassifier(ExecConfig{Executor: ex, Model: "classify-1", Workspace: "/work/empty"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = c.Classify(context.Background(), "x", team()[:2]); !errors.Is(err, execution.ErrBudget) {
		t.Fatalf("a second reservation of one call must be refused: %v", err)
	}
}

// budgetExecutor plays the model: it reserves like the real meter does, then
// settles with the usage it was given (or reports none).
type budgetExecutor struct {
	text     string
	usage    *execution.Usage
	second   bool // try a second reservation in one call
	sent     int
	reserved [2]int
}

func (f *budgetExecutor) Execute(ctx context.Context, r execution.Request) (execution.Result, error) {
	id := r.AttemptID + ".model.1"
	in, out := 500, r.MaxOutputTokens
	if err := r.Budget.Reserve(ctx, id, in, out); err != nil {
		return execution.Result{}, err
	}
	f.sent++
	f.reserved = [2]int{in, out}
	if f.second {
		if err := r.Budget.Reserve(ctx, r.AttemptID+".model.2", in, out); err != nil {
			return execution.Result{}, err
		}
	}
	if f.usage != nil {
		if err := r.Budget.Settle(ctx, id, *f.usage, true); err != nil {
			return execution.Result{}, err
		}
		return execution.Result{Text: f.text, Usage: *f.usage, UsageKnown: true}, nil
	}
	if err := r.Budget.Settle(ctx, id, execution.Usage{}, false); err != nil {
		return execution.Result{}, err
	}
	return execution.Result{Text: f.text}, nil
}
