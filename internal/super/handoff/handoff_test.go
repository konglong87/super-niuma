package handoff

import (
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

func TestDerivedIDsAreDeterministicAndShort(t *testing.T) {
	long := strings.Repeat("p", MaxTaskIDBytes)
	if ChildTaskID(long, 1) != ChildTaskID(long, 1) || ChildTaskID(long, 1) == ChildTaskID(long, 2) || ChildTaskID("a", 1) == ChildTaskID("b", 1) {
		t.Fatal("child id is not a function of (parent, seq)")
	}
	if got := ChildTaskID(long, MaxSeq); len(got) > MaxTaskIDBytes || !control.ValidID(got) {
		t.Fatalf("child id %q", got)
	}
	if ChildTaskID("a", 1) == HandoffID("a", 1) {
		t.Fatal("record id and child id must differ")
	}
	// "ab"+"1" must not collide with "a"+"b1".
	if ChildTaskID("ab", 1) == ChildTaskID("a", 11) {
		t.Fatal("ambiguous encoding")
	}
}

func valid() Handoff {
	return Handoff{Scope: "team", Owner: "alice", ID: HandoffID("p", 1), ParentTask: "p", ChildTask: ChildTaskID("p", 1), Seq: 1,
		From: "bot-a", To: "bot-b", Text: "do it", Refs: []string{"art-1@1"}, State: StateAccepted, Depth: 1, CreatedAt: time.Unix(1, 0)}
}

func TestHandoffValidate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	rejected := valid()
	rejected.State, rejected.Reason, rejected.Text, rejected.Depth = StateRejected, ReasonDepthExceeded, "", 3
	if err := rejected.Validate(); err != nil {
		t.Fatalf("rejected: %v", err)
	}
	mutations := map[string]func(*Handoff){
		"foreign child id":     func(h *Handoff) { h.ChildTask = "other-task" },
		"foreign record id":    func(h *Handoff) { h.ID = "hof-other" },
		"accepted with reason": func(h *Handoff) { h.Reason = ReasonCycle },
		"rejected no reason":   func(h *Handoff) { h.State = StateRejected },
		"unknown reason":       func(h *Handoff) { h.State, h.Reason = StateRejected, "mystery" },
		"unknown state":        func(h *Handoff) { h.State = "pending" },
		"accepted blank text":  func(h *Handoff) { h.Text = "  " },
		"accepted bad ref":     func(h *Handoff) { h.Refs = []string{"nope"} },
		"nil refs":             func(h *Handoff) { h.Refs = nil },
		"zero depth":           func(h *Handoff) { h.Depth = 0 },
		"bad handle":           func(h *Handoff) { h.To = "B" },
		"zero seq":             func(h *Handoff) { h.Seq = 0 },
		"zero time":            func(h *Handoff) { h.CreatedAt = time.Time{} },
		"oversized text":       func(h *Handoff) { h.Text = strings.Repeat("x", MaxTextBytes+1) },
	}
	for name, mutate := range mutations {
		h := valid()
		mutate(&h)
		if h.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidReasonCoversEveryCode(t *testing.T) {
	for _, r := range []Reason{ReasonTargetUnknown, ReasonSelfHandoff, ReasonDepthExceeded, ReasonFanoutExceeded, ReasonCycle, ReasonTextInvalid, ReasonRefsInvalid} {
		if !ValidReason(r) {
			t.Errorf("%s", r)
		}
	}
	if ValidReason("") || ValidReason("other") {
		t.Fatal("unknown reason accepted")
	}
}
