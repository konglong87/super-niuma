package platform

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// writerOnlyRoster accepts one handoff target.
type writerOnlyRoster struct{}

func (writerOnlyRoster) EnabledWorker(_ context.Context, _, handle string) (bool, error) {
	return handle == "writer", nil
}

type auditFixture struct {
	team  *Team
	store *sqlitestore.Store
	p     control.Principal
	clock atomic.Int64 // current time, in ms
	base  int64
	tasks *task.Service
	mem   *botmemory.Service
	hand  *handoff.Service
}

// at moves the clock to base+k ms. Records written under one k share a
// millisecond, which is the case the cursor has to get right.
func (f *auditFixture) at(k int64) { f.clock.Store(f.base + k) }

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlitestore.Open(context.Background(), filepath.Join(root, "state", "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := &auditFixture{store: store, p: control.Principal{Scope: "s1", Owner: "o1"}, base: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).UnixMilli()}
	f.at(0)
	clk := func() time.Time { return time.UnixMilli(f.clock.Load()).UTC() }
	f.tasks = task.NewService(store, clk)
	f.mem = botmemory.NewService(store, clk)
	f.hand = handoff.NewService(store, writerOnlyRoster{}, store, clk)
	f.team = &Team{store: store}
	return f
}

func routeTo(handle string) task.Assignment {
	return task.Assignment{Assignee: handle, Candidates: []string{handle}, Excluded: []string{}, Basis: task.BasisRule, Reason: "fixture"}
}

// populate writes records of every source, many of them in the same millisecond.
func (f *auditFixture) populate(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Tasks: creation, routing and the first steps, spread over three milliseconds.
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("task-%d", i)
		f.at(int64(i % 3))
		tk, err := f.tasks.Create(ctx, f.p, task.CreateInput{ID: id, Title: "title " + id})
		must(err)
		f.at(int64(i%3) + 1)
		tk, err = f.tasks.Route(ctx, f.p, id, tk.Version, routeTo("coder"))
		must(err)
		tk, err = f.tasks.Start(ctx, f.p, id, tk.Version, "started")
		must(err)
		if i%2 == 0 {
			_, err = f.tasks.Block(ctx, f.p, id, tk.Version, "run failed: fixture")
			must(err)
		}
	}
	// Handoffs: rejected ones need no roster, accepted ones target "writer".
	for i := 1; i <= 4; i++ {
		f.at(int64(i % 3))
		_, err := f.hand.Propose(ctx, f.p, handoff.Proposal{ParentTask: fmt.Sprintf("parent-%d", i), From: "coder", To: "nobody", Text: "x", Refs: []string{}, Seq: 1})
		must(err)
	}
	for seq := 1; seq <= 3; seq++ {
		f.at(1)
		_, err := f.hand.Propose(ctx, f.p, handoff.Proposal{ParentTask: "task-0", From: "coder", To: "writer", Text: fmt.Sprintf("follow-up %d", seq), Refs: []string{}, Seq: seq})
		must(err)
	}
	// Memories: 130 notes in one millisecond, some of them reviewed later and
	// some in that same millisecond (no separate "updated" entry then).
	f.at(1)
	var entries []botmemory.Entry
	for i := 0; i < 130; i++ {
		e, _, err := f.mem.Add(ctx, f.p, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: fmt.Sprintf("note %03d", i)})
		must(err)
		entries = append(entries, e)
	}
	f.at(2)
	for i := 0; i < 10; i++ {
		_, err := f.mem.Approve(ctx, f.p, entries[i].ID, entries[i].Version)
		must(err)
	}
	for i := 10; i < 14; i++ {
		_, err := f.mem.Reject(ctx, f.p, entries[i].ID, entries[i].Version)
		must(err)
	}
	f.at(1)
	_, _, err := f.mem.Add(ctx, f.p, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "active at once", Active: true})
	must(err)
}

// oracle rebuilds the whole timeline from the services' own read paths.
func (f *auditFixture) oracle(t *testing.T) []AuditItem {
	t.Helper()
	ctx := context.Background()
	var all []AuditItem
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("task-%d", i)
		events, err := f.tasks.Events(ctx, f.p, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			all = append(all, eventItem(e))
		}
		as, err := f.tasks.Assignments(ctx, f.p, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			all = append(all, assignmentItem(a))
		}
	}
	parents := []string{"task-0", "parent-1", "parent-2", "parent-3", "parent-4"}
	for _, parent := range parents {
		hs, err := f.hand.ByParent(ctx, f.p, parent)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hs {
			all = append(all, handoffItem(h))
		}
	}
	for _, st := range []botmemory.State{botmemory.StateCandidate, botmemory.StateActive, botmemory.StateRejected, botmemory.StateArchived} {
		es, err := f.mem.List(ctx, f.p, st)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			all = append(all, memoryItem(e, false))
			if !e.UpdatedAt.Equal(e.CreatedAt) {
				all = append(all, memoryItem(e, true))
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return auditLess(all[i], all[j]) })
	return all
}

type auditKey struct {
	rank int
	key1 string
	key2 int64
	at   int64
}

func keyOf(it AuditItem) auditKey { return auditKey{it.rank, it.key1, it.key2, it.At.UnixMilli()} }

func (f *auditFixture) pages(t *testing.T, limit int) []AuditItem {
	t.Helper()
	var out []AuditItem
	cursor := ""
	for n := 0; ; n++ {
		if n > 1000 {
			t.Fatal("paging does not end")
		}
		page, err := f.team.Audit(context.Background(), f.p, cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 || (limit > 0 && limit <= AuditPageMax && len(page.Items) > limit) || len(page.Items) > AuditPageMax {
			t.Fatalf("page size %d for limit %d", len(page.Items), limit)
		}
		out = append(out, page.Items...)
		if page.Next == "" {
			return out
		}
		cursor = page.Next
	}
}

func TestAuditPagesNeitherRepeatNorSkip(t *testing.T) {
	f := newAuditFixture(t)
	f.populate(t)
	want := f.oracle(t)
	if len(want) < 150 {
		t.Fatalf("fixture too small: %d items", len(want))
	}
	sameMS := 0
	for i := 1; i < len(want); i++ {
		if want[i].At.Equal(want[i-1].At) {
			sameMS++
		}
	}
	if sameMS < 100 {
		t.Fatalf("only %d neighbours share a millisecond", sameMS)
	}
	kinds := map[AuditKind]bool{}
	for _, it := range want {
		kinds[it.Kind] = true
	}
	if len(kinds) != 4 {
		t.Fatalf("kinds covered %v", kinds)
	}
	for _, limit := range []int{1, 2, 3, 7, 50, 99, 100} {
		got := f.pages(t, limit)
		if len(got) != len(want) {
			t.Fatalf("limit %d: %d items, want %d", limit, len(got), len(want))
		}
		seen := map[auditKey]bool{}
		for i := range got {
			k := keyOf(got[i])
			if seen[k] {
				t.Fatalf("limit %d: item %d repeats %+v", limit, i, k)
			}
			seen[k] = true
			if k != keyOf(want[i]) || got[i].Kind != want[i].Kind || got[i].Summary != want[i].Summary || got[i].Detail != want[i].Detail {
				t.Fatalf("limit %d: item %d is %+v, want %+v", limit, i, got[i], want[i])
			}
		}
	}
}

func TestAuditCursorPagesFromEveryPosition(t *testing.T) {
	f := newAuditFixture(t)
	f.populate(t)
	want := f.oracle(t)
	// Resume after every item of the oracle's order: the cursor of item i must
	// lead to exactly the items after it.
	for i := 0; i < len(want); i += 7 {
		cursor := encodeCursor(want[i])
		page, err := f.team.Audit(context.Background(), f.p, cursor, AuditPageMax)
		if err != nil {
			t.Fatal(err)
		}
		rest := want[i+1:]
		if len(rest) > AuditPageMax {
			rest = rest[:AuditPageMax]
		}
		if len(page.Items) != len(rest) {
			t.Fatalf("after %d: %d items, want %d", i, len(page.Items), len(rest))
		}
		for j := range rest {
			if keyOf(page.Items[j]) != keyOf(rest[j]) {
				t.Fatalf("after %d: item %d differs", i, j)
			}
		}
	}
}

func TestAuditPageSizeAndCursorValidation(t *testing.T) {
	f := newAuditFixture(t)
	f.populate(t)
	ctx := context.Background()
	for _, c := range []struct{ limit, want int }{{0, AuditPageDefault}, {-3, AuditPageDefault}, {1, 1}, {100, 100}, {5000, AuditPageMax}} {
		page, err := f.team.Audit(ctx, f.p, "", c.limit)
		if err != nil || len(page.Items) != c.want || page.Next == "" {
			t.Fatalf("limit %d: %d items next %q %v", c.limit, len(page.Items), page.Next, err)
		}
	}
	good := encodeCursor(f.oracle(t)[0])
	for _, bad := range []string{"%%%", "e30", good + "A", "bm90LWpzb24", string(make([]byte, 600))} {
		if _, err := f.team.Audit(ctx, f.p, bad, 10); !errors.Is(err, control.ErrInvalid) {
			t.Fatalf("cursor %q: %v", bad, err)
		}
	}
	// Another principal sees none of it.
	page, err := f.team.Audit(ctx, control.Principal{Scope: "s1", Owner: "o2"}, "", 10)
	if err != nil || len(page.Items) != 0 || page.Next != "" || page.Items == nil {
		t.Fatalf("foreign owner: %+v %v", page, err)
	}
	if _, err = f.team.Audit(ctx, control.Principal{}, "", 10); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("empty principal: %v", err)
	}
}

func TestAuditItemShapes(t *testing.T) {
	f := newAuditFixture(t)
	ctx := context.Background()
	tk, err := f.tasks.Create(ctx, f.p, task.CreateInput{ID: "task-a", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	f.at(1)
	if _, err = f.tasks.Route(ctx, f.p, "task-a", tk.Version, routeTo("coder")); err != nil {
		t.Fatal(err)
	}
	f.at(2)
	e, _, err := f.mem.Propose(ctx, f.p, botmemory.ProposeInput{Layer: botmemory.LayerBot, Key: "coder", Text: "prefers tabs", TaskID: "task-a"})
	if err != nil {
		t.Fatal(err)
	}
	f.at(3)
	if _, err = f.mem.Approve(ctx, f.p, e.ID, e.Version); err != nil {
		t.Fatal(err)
	}
	page, err := f.team.Audit(ctx, f.p, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	type shape struct {
		kind                       AuditKind
		task, actor, summary, text string
		at                         int64
	}
	got := []shape{}
	for _, it := range page.Items {
		got = append(got, shape{it.Kind, it.TaskID, it.Actor, it.Summary, it.Detail, it.At.UnixMilli() - f.base})
	}
	want := []shape{
		{AuditMemory, "task-a", "o1", "active", "[bot] prefers tabs", 3},
		{AuditMemory, "task-a", "o1", "created", "[bot] prefers tabs", 2},
		{AuditAssignment, "task-a", "coder", "rule", "fixture", 1},
		{AuditTaskEvent, "task-a", "o1", "recorded->routed", "fixture", 1},
		{AuditTaskEvent, "task-a", "o1", "->recorded", "", 0},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("item %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAuditDetailIsCutOnACharacterBoundary(t *testing.T) {
	long := ""
	for len(long) < 3000 {
		long += "界"
	}
	got := clip(long)
	if len(got) > auditDetailMax || len(got)%3 != 0 || got != long[:len(got)] {
		t.Fatalf("clip returned %d bytes", len(got))
	}
	if clip("short") != "short" {
		t.Fatal("short text changed")
	}
}
