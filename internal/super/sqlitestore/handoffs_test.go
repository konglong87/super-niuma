package sqlitestore

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
)

var (
	hoAlice = control.Principal{Scope: "team", Owner: "alice"}
	hoBob   = control.Principal{Scope: "team", Owner: "bob"}
	hoOther = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

// hoRoster is a fake roster of enabled workers per scope.
type hoRoster map[string][]string

func (r hoRoster) EnabledWorker(_ context.Context, scope, handle string) (bool, error) {
	for _, h := range r[scope] {
		if h == handle {
			return true, nil
		}
	}
	return false, nil
}

var hoWorkers = []string{"bot-a", "bot-b", "bot-c", "bot-d", "bot-e"}

func handoffService(s *Store, roster hoRoster) *handoff.Service {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return handoff.NewService(s, roster, s, func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) })
}

func newHandoffService(t *testing.T) (*Store, *handoff.Service) {
	t.Helper()
	s, _ := openTestStore(t)
	return s, handoffService(s, hoRoster{"team": hoWorkers, "elsewhere": hoWorkers})
}

func hoProposal(parent, from, to string, seq int) handoff.Proposal {
	return handoff.Proposal{ParentTask: parent, From: from, To: to, Text: "Please review the draft.", Refs: []string{"art-1@1"}, Seq: seq}
}

func mustPropose(t *testing.T, svc *handoff.Service, p control.Principal, in handoff.Proposal) handoff.Handoff {
	t.Helper()
	h, err := svc.Propose(context.Background(), p, in)
	if err != nil {
		t.Fatalf("propose %+v: %v", in, err)
	}
	return h
}

func wantVerdict(t *testing.T, h handoff.Handoff, state handoff.State, reason handoff.Reason) {
	t.Helper()
	if h.State != state || h.Reason != reason {
		t.Fatalf("verdict %s/%q, want %s/%q (%+v)", h.State, h.Reason, state, reason, h)
	}
}

func TestHandoffAcceptedRecordIsStoredAndQueryable(t *testing.T) {
	ctx := context.Background()
	_, svc := newHandoffService(t)
	h := mustPropose(t, svc, hoAlice, hoProposal("task-1", "bot-a", "bot-b", 1))
	wantVerdict(t, h, handoff.StateAccepted, "")
	if h.Depth != 1 || h.Scope != "team" || h.Owner != "alice" || h.ParentTask != "task-1" || h.From != "bot-a" || h.To != "bot-b" || !reflect.DeepEqual(h.Refs, []string{"art-1@1"}) {
		t.Fatalf("record: %+v", h)
	}
	if h.ChildTask != handoff.ChildTaskID("task-1", 1) || len(h.ChildTask) > handoff.MaxTaskIDBytes {
		t.Fatalf("child task %q", h.ChildTask)
	}
	byID, err := svc.Get(ctx, hoAlice, h.ID)
	if err != nil || !reflect.DeepEqual(byID, h) {
		t.Fatalf("Get: %+v %v", byID, err)
	}
	byChild, err := svc.ByChild(ctx, hoAlice, h.ChildTask)
	if err != nil || !reflect.DeepEqual(byChild, h) {
		t.Fatalf("ByChild: %+v %v", byChild, err)
	}
	list, err := svc.ByParent(ctx, hoAlice, "task-1")
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], h) {
		t.Fatalf("ByParent: %+v %v", list, err)
	}
	if _, err = svc.Get(ctx, hoAlice, "hof-missing"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if list, err = svc.ByParent(ctx, hoAlice, "no-such-task"); err != nil || len(list) != 0 {
		t.Fatalf("empty parent: %+v %v", list, err)
	}
}

func TestHandoffEveryRejectionReasonIsRecorded(t *testing.T) {
	ctx := context.Background()
	_, svc := newHandoffService(t)
	// bot-a -> bot-b -> bot-c, so "bot-b" is an ancestor of the task bot-c works on.
	first := mustPropose(t, svc, hoAlice, hoProposal("root", "bot-a", "bot-b", 1))
	second := mustPropose(t, svc, hoAlice, hoProposal(first.ChildTask, "bot-b", "bot-c", 1))
	deep := second.ChildTask
	long := strings.Repeat("x", handoff.MaxTextBytes+1)
	cases := []struct {
		name   string
		parent string
		mutate func(*handoff.Proposal)
		reason handoff.Reason
	}{
		{"empty text", "root", func(p *handoff.Proposal) { p.Text = "" }, handoff.ReasonTextInvalid},
		{"blank text", "root", func(p *handoff.Proposal) { p.Text = " \n\t " }, handoff.ReasonTextInvalid},
		{"oversized text", "root", func(p *handoff.Proposal) { p.Text = long }, handoff.ReasonTextInvalid},
		{"control character", "root", func(p *handoff.Proposal) { p.Text = "bad\x00text" }, handoff.ReasonTextInvalid},
		{"invalid utf8", "root", func(p *handoff.Proposal) { p.Text = "bad\xff" }, handoff.ReasonTextInvalid},
		{"malformed ref", "root", func(p *handoff.Proposal) { p.Refs = []string{"not-a-ref"} }, handoff.ReasonRefsInvalid},
		{"duplicate ref", "root", func(p *handoff.Proposal) { p.Refs = []string{"a@1", "a@1"} }, handoff.ReasonRefsInvalid},
		{"too many refs", "root", func(p *handoff.Proposal) {
			p.Refs = nil
			for i := 1; i <= handoff.MaxRefs+1; i++ {
				p.Refs = append(p.Refs, fmt.Sprintf("art@%d", i))
			}
		}, handoff.ReasonRefsInvalid},
		{"self handoff", "root", func(p *handoff.Proposal) { p.To = p.From }, handoff.ReasonSelfHandoff},
		{"target not in roster", "root", func(p *handoff.Proposal) { p.To = "ghost-bot" }, handoff.ReasonTargetUnknown},
		{"cycle to ancestor", first.ChildTask, func(p *handoff.Proposal) { p.To = "bot-a" }, handoff.ReasonCycle},
		{"depth exceeded", deep, func(p *handoff.Proposal) { p.From, p.To = "bot-c", "bot-d" }, handoff.ReasonDepthExceeded},
	}
	for i, tc := range cases {
		in := hoProposal(tc.parent, "bot-a", "bot-b", 10+i)
		if tc.parent == first.ChildTask {
			in.From = "bot-b"
		}
		tc.mutate(&in)
		h := mustPropose(t, svc, hoAlice, in)
		if h.State != handoff.StateRejected || h.Reason != tc.reason {
			t.Errorf("%s: got %s/%q, want rejected/%q", tc.name, h.State, h.Reason, tc.reason)
			continue
		}
		stored, err := svc.Get(ctx, hoAlice, h.ID)
		if err != nil || !reflect.DeepEqual(stored, h) {
			t.Errorf("%s: rejected record not stored: %+v %v", tc.name, stored, err)
		}
	}
}

func TestHandoffFanoutBoundary(t *testing.T) {
	_, svc := newHandoffService(t)
	for seq := 1; seq <= handoff.MaxChildren; seq++ {
		wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("busy", "bot-a", "bot-b", seq)), handoff.StateAccepted, "")
	}
	sixth := mustPropose(t, svc, hoAlice, hoProposal("busy", "bot-a", "bot-b", 6))
	wantVerdict(t, sixth, handoff.StateRejected, handoff.ReasonFanoutExceeded)
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("busy", "bot-a", "bot-c", 7)), handoff.StateRejected, handoff.ReasonFanoutExceeded)
	// Another parent has its own budget.
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("calm", "bot-a", "bot-b", 1)), handoff.StateAccepted, "")
	list, err := svc.ByParent(context.Background(), hoAlice, "busy")
	if err != nil || len(list) != 7 {
		t.Fatalf("audit trail: %d %v", len(list), err)
	}
	for i, h := range list {
		if h.Seq != i+1 {
			t.Fatalf("not in seq order: %+v", list)
		}
	}
}

func TestHandoffDepthBoundary(t *testing.T) {
	ctx := context.Background()
	s, svc := newHandoffService(t)
	one := mustPropose(t, svc, hoAlice, hoProposal("root", "bot-a", "bot-b", 1))
	two := mustPropose(t, svc, hoAlice, hoProposal(one.ChildTask, "bot-b", "bot-c", 1))
	wantVerdict(t, one, handoff.StateAccepted, "")
	wantVerdict(t, two, handoff.StateAccepted, "")
	if one.Depth != 1 || two.Depth != 2 {
		t.Fatalf("depths %d %d", one.Depth, two.Depth)
	}
	three := mustPropose(t, svc, hoAlice, hoProposal(two.ChildTask, "bot-c", "bot-d", 1))
	wantVerdict(t, three, handoff.StateRejected, handoff.ReasonDepthExceeded)
	if three.Depth != 3 {
		t.Fatalf("rejected depth %d", three.Depth)
	}
	chain, err := s.LineageHandoff(ctx, "team", two.ChildTask)
	if err != nil || chain.Depth != 2 || !reflect.DeepEqual(chain.Handles, []string{"bot-a", "bot-b", "bot-c"}) {
		t.Fatalf("lineage of the grandchild: %+v %v", chain, err)
	}
	// The rejected child is no task, so it adds nothing to the lineage.
	if chain, err = s.LineageHandoff(ctx, "team", three.ChildTask); err != nil || chain.Depth != 0 || len(chain.Handles) != 0 {
		t.Fatalf("lineage of a rejected child: %+v %v", chain, err)
	}
	if chain, err = s.LineageHandoff(ctx, "team", "root"); err != nil || chain.Depth != 0 || len(chain.Handles) != 0 {
		t.Fatalf("lineage of a root: %+v %v", chain, err)
	}
}

func TestHandoffCycleDetection(t *testing.T) {
	_, svc := newHandoffService(t)
	// A -> B -> A.
	ab := mustPropose(t, svc, hoAlice, hoProposal("loop-1", "bot-a", "bot-b", 1))
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal(ab.ChildTask, "bot-b", "bot-a", 1)), handoff.StateRejected, handoff.ReasonCycle)
	// A -> B -> C -> A.
	abc1 := mustPropose(t, svc, hoAlice, hoProposal("loop-2", "bot-a", "bot-b", 1))
	abc2 := mustPropose(t, svc, hoAlice, hoProposal(abc1.ChildTask, "bot-b", "bot-c", 1))
	wantVerdict(t, abc2, handoff.StateAccepted, "")
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal(abc2.ChildTask, "bot-c", "bot-a", 1)), handoff.StateRejected, handoff.ReasonCycle)
	// A middle ancestor is caught too.
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal(abc2.ChildTask, "bot-c", "bot-b", 2)), handoff.StateRejected, handoff.ReasonCycle)
	// Handing a sibling branch to the same target is not a cycle.
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("loop-2", "bot-a", "bot-b", 2)), handoff.StateAccepted, "")
}

func TestHandoffProposeIsIdempotent(t *testing.T) {
	ctx := context.Background()
	_, svc := newHandoffService(t)
	first := mustPropose(t, svc, hoAlice, hoProposal("idem", "bot-a", "bot-b", 1))
	again := mustPropose(t, svc, hoAlice, hoProposal("idem", "bot-a", "bot-b", 1))
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("not identical:\n%+v\n%+v", first, again)
	}
	// The stored record wins even when the retry differs.
	changed := hoProposal("idem", "bot-a", "bot-c", 1)
	changed.Text = "Something else."
	if got := mustPropose(t, svc, hoAlice, changed); !reflect.DeepEqual(first, got) {
		t.Fatalf("retry changed the record: %+v", got)
	}
	// So does a rejected one: it stays rejected after the fault is fixed.
	bad := hoProposal("idem", "bot-a", "bot-a", 2)
	rejected := mustPropose(t, svc, hoAlice, bad)
	wantVerdict(t, rejected, handoff.StateRejected, handoff.ReasonSelfHandoff)
	if got := mustPropose(t, svc, hoAlice, hoProposal("idem", "bot-a", "bot-b", 2)); !reflect.DeepEqual(rejected, got) {
		t.Fatalf("rejected retry changed: %+v", got)
	}
	if list, err := svc.ByParent(ctx, hoAlice, "idem"); err != nil || len(list) != 2 {
		t.Fatalf("records: %d %v", len(list), err)
	}
	// A retry after the fan-out filled up still returns the accepted record.
	for seq := 2; seq <= handoff.MaxChildren+1; seq++ {
		mustPropose(t, svc, hoAlice, hoProposal("idem2", "bot-a", "bot-b", seq))
	}
	firstOfFull := mustPropose(t, svc, hoAlice, hoProposal("idem2", "bot-a", "bot-b", 2))
	wantVerdict(t, firstOfFull, handoff.StateAccepted, "")
	// A different owner cannot replay someone else's key.
	if _, err := svc.Propose(ctx, hoBob, hoProposal("idem", "bot-a", "bot-b", 1)); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner: %v", err)
	}
}

func TestHandoffScopeAndOwnerIsolation(t *testing.T) {
	ctx := context.Background()
	s, svc := newHandoffService(t)
	for seq := 1; seq <= handoff.MaxChildren; seq++ {
		mustPropose(t, svc, hoAlice, hoProposal("shared", "bot-a", "bot-b", seq))
	}
	wantVerdict(t, mustPropose(t, svc, hoAlice, hoProposal("shared", "bot-a", "bot-b", 6)), handoff.StateRejected, handoff.ReasonFanoutExceeded)
	// The same parent id in another scope has its own budget and records.
	other := mustPropose(t, svc, hoOther, hoProposal("shared", "bot-a", "bot-b", 1))
	wantVerdict(t, other, handoff.StateAccepted, "")
	if list, err := svc.ByParent(ctx, hoOther, "shared"); err != nil || len(list) != 1 {
		t.Fatalf("other scope list: %+v %v", list, err)
	}
	// Both scopes derive the same record id; each reads its own row.
	if mine, err := svc.Get(ctx, hoAlice, other.ID); err != nil || mine.Scope != "team" {
		t.Fatalf("own scope get: %+v %v", mine, err)
	}
	if theirs, err := svc.Get(ctx, hoOther, other.ID); err != nil || theirs.Scope != "elsewhere" || !reflect.DeepEqual(theirs, other) {
		t.Fatalf("other scope get: %+v %v", theirs, err)
	}
	// A task handed off in one scope has no ancestry in another.
	child := other.ChildTask
	if chain, err := s.LineageHandoff(ctx, "unrelated", child); err != nil || chain.Depth != 0 {
		t.Fatalf("lineage leaked across scopes: %+v %v", chain, err)
	}
	// The roster is consulted per scope.
	scoped := handoffService(s, hoRoster{"team": {"bot-a", "bot-b"}, "elsewhere": {"bot-a"}})
	wantVerdict(t, mustPropose(t, scoped, hoOther, hoProposal("rost", "bot-a", "bot-b", 1)), handoff.StateRejected, handoff.ReasonTargetUnknown)
	wantVerdict(t, mustPropose(t, scoped, hoAlice, hoProposal("rost", "bot-a", "bot-b", 1)), handoff.StateAccepted, "")
	// Another owner in the same scope sees nothing and is denied direct reads.
	if list, err := svc.ByParent(ctx, hoBob, "shared"); err != nil || len(list) != 0 {
		t.Fatalf("bob list: %+v %v", list, err)
	}
	first, _ := svc.ByParent(ctx, hoAlice, "shared")
	if _, err := svc.Get(ctx, hoBob, first[0].ID); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("bob get: %v", err)
	}
	if _, err := svc.ByChild(ctx, hoBob, first[0].ChildTask); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("bob by child: %v", err)
	}
	if _, err := svc.ByChild(ctx, control.Principal{Scope: "nowhere", Owner: "alice"}, first[0].ChildTask); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("foreign scope by child: %v", err)
	}
}

func TestHandoffConcurrentProposalsRespectFanout(t *testing.T) {
	ctx := context.Background()
	_, svc := newHandoffService(t)
	const workers = 24
	var wg sync.WaitGroup
	results := make([]handoff.Handoff, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = svc.Propose(ctx, hoAlice, hoProposal("storm", "bot-a", "bot-b", i+1))
		}()
	}
	wg.Wait()
	accepted, rejected := 0, 0
	for i, h := range results {
		if errs[i] != nil {
			t.Fatalf("proposal %d: %v", i+1, errs[i])
		}
		switch {
		case h.State == handoff.StateAccepted:
			accepted++
		case h.Reason == handoff.ReasonFanoutExceeded:
			rejected++
		default:
			t.Fatalf("unexpected verdict: %+v", h)
		}
	}
	if accepted != handoff.MaxChildren || rejected != workers-handoff.MaxChildren {
		t.Fatalf("accepted %d rejected %d", accepted, rejected)
	}
	list, err := svc.ByParent(ctx, hoAlice, "storm")
	if err != nil || len(list) != workers {
		t.Fatalf("audit trail: %d %v", len(list), err)
	}
	// Retrying the same key from many goroutines yields one record.
	var same sync.WaitGroup
	got := make([]handoff.Handoff, 8)
	for i := range got {
		same.Add(1)
		go func() {
			defer same.Done()
			got[i], _ = svc.Propose(ctx, hoAlice, hoProposal("twin", "bot-a", "bot-b", 1))
		}()
	}
	same.Wait()
	for _, h := range got {
		if !reflect.DeepEqual(h, got[0]) || h.State != handoff.StateAccepted {
			t.Fatalf("racing retries differ: %+v vs %+v", h, got[0])
		}
	}
	if list, err = svc.ByParent(ctx, hoAlice, "twin"); err != nil || len(list) != 1 {
		t.Fatalf("twin records: %d %v", len(list), err)
	}
}

func TestHandoffMalformedIdentityIsInvalidAndNotStored(t *testing.T) {
	ctx := context.Background()
	_, svc := newHandoffService(t)
	bad := []handoff.Proposal{
		hoProposal("", "bot-a", "bot-b", 1),
		hoProposal("has space", "bot-a", "bot-b", 1),
		hoProposal(strings.Repeat("p", handoff.MaxTaskIDBytes+1), "bot-a", "bot-b", 1),
		hoProposal("task", "Bot A", "bot-b", 1),
		hoProposal("task", "bot-a", "B", 1),
		hoProposal("task", "bot-a", "bot-b", 0),
		hoProposal("task", "bot-a", "bot-b", handoff.MaxSeq+1),
	}
	for _, in := range bad {
		if _, err := svc.Propose(ctx, hoAlice, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := svc.Propose(ctx, control.Principal{}, hoProposal("task", "bot-a", "bot-b", 1)); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("empty principal: %v", err)
	}
	if list, err := svc.ByParent(ctx, hoAlice, "task"); err != nil || len(list) != 0 {
		t.Fatalf("stored something: %+v %v", list, err)
	}
	// The longest legal parent still yields a child id within the request-key limit.
	long := strings.Repeat("p", handoff.MaxTaskIDBytes)
	h := mustPropose(t, svc, hoAlice, hoProposal(long, "bot-a", "bot-b", handoff.MaxSeq))
	if len(h.ChildTask) > handoff.MaxTaskIDBytes || h.ChildTask == handoff.ChildTaskID(long, 1) {
		t.Fatalf("child id %q", h.ChildTask)
	}
}

func TestHandoffTableIsAppendOnlyAndRefusesBadRows(t *testing.T) {
	store, service := newHandoffService(t)
	h := mustPropose(t, service, hoAlice, hoProposal("audit", "bot-a", "bot-b", 1))
	for _, q := range []string{
		"UPDATE super_handoffs SET text='tampered'",
		"DELETE FROM super_handoffs",
		"INSERT INTO super_handoffs VALUES('team','x','alice','p','c',1,'bot-a','bot-b','t','[]','maybe','',1,0)",
		"INSERT INTO super_handoffs VALUES('team','x','alice','p','c',1,'bot-a','bot-b','t','[]','accepted','oops',1,0)",
		"INSERT INTO super_handoffs VALUES('team','x','alice','p','c',1,'bot-a','bot-b','t','[]','rejected','',1,0)",
		"INSERT INTO super_handoffs VALUES('team','x','alice','p','c',0,'bot-a','bot-b','t','[]','accepted','',1,0)",
		"INSERT INTO super_handoffs VALUES('team','x','alice','p','" + h.ChildTask + "',2,'bot-a','bot-b','t','[]','accepted','',1,0)",
	} {
		if _, err := store.db.Exec(q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	got, err := service.Get(context.Background(), hoAlice, h.ID)
	if err != nil || !reflect.DeepEqual(got, h) {
		t.Fatalf("record changed: %+v %v", got, err)
	}
}

func TestHandoffCorruptRowIsUnavailable(t *testing.T) {
	ctx := context.Background()
	s, svc := newHandoffService(t)
	h := mustPropose(t, svc, hoAlice, hoProposal("rot", "bot-a", "bot-b", 1))
	// The immutability trigger blocks edits, so rot has to be forced in by dropping it.
	for _, q := range []string{"DROP TRIGGER super_handoffs_no_update", "UPDATE super_handoffs SET refs='not json'"} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Get(ctx, hoAlice, h.ID); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("Get: %v", err)
	}
	if _, err := svc.ByParent(ctx, hoAlice, "rot"); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("ByParent: %v", err)
	}
	if _, err := s.LineageHandoff(ctx, "team", h.ChildTask); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("Lineage: %v", err)
	}
}
