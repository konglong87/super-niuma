package handoff

import (
	"context"
	"errors"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

// Service validates proposals and reads the audit trail. Every call takes the
// caller's Principal: malformed input is control.ErrInvalid and another owner's
// record is control.ErrDenied.
type Service struct {
	store   Repository
	roster  Roster
	lineage Lineage
	now     func() time.Time
}

func NewService(store Repository, roster Roster, lineage Lineage, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, roster: roster, lineage: lineage, now: now}
}

func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

func validPrincipal(p control.Principal) bool {
	return control.ValidID(p.Scope) && control.ValidID(p.Owner)
}

// Propose checks a proposal and stores the verdict. A proposal that breaks a
// rule is stored as rejected with its reason and returned without an error;
// only malformed identities (parent task, seq, handles) are control.ErrInvalid
// and stored nowhere. The first rule that fails sets the reason, in this order:
// text, refs, self handoff, unknown target, cycle, depth, fan-out. Submitting
// the same (ParentTask, Seq) again returns the stored record unchanged.
func (s *Service) Propose(ctx context.Context, p control.Principal, in Proposal) (Handoff, error) {
	if !validPrincipal(p) || !validTaskID(in.ParentTask) || in.Seq < 1 || in.Seq > MaxSeq || !ValidHandle(in.From) || !ValidHandle(in.To) {
		return Handoff{}, control.ErrInvalid
	}
	chain, err := s.lineage.LineageHandoff(ctx, p.Scope, in.ParentTask)
	if err != nil {
		return Handoff{}, err
	}
	refs := append([]string{}, in.Refs...)
	h := Handoff{Scope: p.Scope, Owner: p.Owner, ID: HandoffID(in.ParentTask, in.Seq), ParentTask: in.ParentTask,
		ChildTask: ChildTaskID(in.ParentTask, in.Seq), Seq: in.Seq, From: in.From, To: in.To, Text: in.Text, Refs: refs,
		State: StateAccepted, Depth: chain.Depth + 1, CreatedAt: s.clock()}
	if !validText(in.Text, MaxTextBytes) {
		h.Text = "" // never store text that is oversized or unsafe, even for audit
	}
	if !validProposalText(in.Text) {
		h.Reason = ReasonTextInvalid
	} else if !validRefs(refs) {
		h.Reason, h.Refs = ReasonRefsInvalid, []string{}
	}
	if h.Reason == "" {
		if h.Reason, err = s.rule(ctx, p.Scope, h, chain); err != nil {
			return Handoff{}, err
		}
	}
	if h.Reason != "" {
		return s.reject(ctx, h, h.Reason)
	}
	stored, err := s.store.InsertHandoff(ctx, h)
	if errors.Is(err, control.ErrCapacity) {
		return s.reject(ctx, h, ReasonFanoutExceeded)
	}
	return stored, err
}

// rule applies the rules that depend on the roster and the lineage.
func (s *Service) rule(ctx context.Context, scope string, h Handoff, chain Chain) (Reason, error) {
	if h.To == h.From {
		return ReasonSelfHandoff, nil
	}
	ok, err := s.roster.EnabledWorker(ctx, scope, h.To)
	if err != nil {
		return "", err
	}
	if !ok {
		return ReasonTargetUnknown, nil
	}
	for _, handle := range chain.Handles {
		if handle == h.To {
			return ReasonCycle, nil
		}
	}
	if h.Depth > MaxDepth {
		return ReasonDepthExceeded, nil
	}
	return "", nil
}

func (s *Service) reject(ctx context.Context, h Handoff, reason Reason) (Handoff, error) {
	h.State, h.Reason = StateRejected, reason
	return s.store.InsertHandoff(ctx, h)
}

// Get returns one record by id.
func (s *Service) Get(ctx context.Context, p control.Principal, id string) (Handoff, error) {
	if !validPrincipal(p) || !control.ValidID(id) {
		return Handoff{}, control.ErrInvalid
	}
	h, err := s.store.GetHandoff(ctx, p.Scope, id)
	return owned(p, h, err)
}

// ByChild returns the record whose derived child task is childTask.
func (s *Service) ByChild(ctx context.Context, p control.Principal, childTask string) (Handoff, error) {
	if !validPrincipal(p) || !validTaskID(childTask) {
		return Handoff{}, control.ErrInvalid
	}
	h, err := s.store.GetHandoffByChild(ctx, p.Scope, childTask)
	return owned(p, h, err)
}

// ByParent returns the caller's records for a parent task in seq order.
func (s *Service) ByParent(ctx context.Context, p control.Principal, parentTask string) ([]Handoff, error) {
	if !validPrincipal(p) || !validTaskID(parentTask) {
		return nil, control.ErrInvalid
	}
	return s.store.ListHandoffsByParent(ctx, p.Scope, p.Owner, parentTask)
}

func owned(p control.Principal, h Handoff, err error) (Handoff, error) {
	if err != nil {
		return Handoff{}, err
	}
	if h.Owner != p.Owner {
		return Handoff{}, control.ErrDenied
	}
	return h, nil
}
