package platform

import (
	"context"
	"errors"
	"slices"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// runProposalLimit is how many proposals of each kind one Run may make. The
// kernel counts per attempt of a job, so a retried job starts again from zero;
// this count is kept per Run and does not reset.
const runProposalLimit = execution.MaxProposalsPerKind

// repairBatch is how many unstarted handoffs one repair pass picks up.
const repairBatch = 20

var _ execution.ProposalSink = (*Team)(nil)

// proposer is who made a proposal: the worker Run's task, the attempt it ran
// for and the bot that was assigned to it.
type proposer struct {
	p        control.Principal
	task     task.Task
	assignee string
	input    taskflow.Input
}

// proposerOf finds the task behind a Run and counts the proposal against the
// Run's limit. Only a worker Run of a task may propose anything; review Runs,
// classifier turns and plain /run Runs are refused. Errors are never shown to
// the model.
func (t *Team) proposerOf(ctx context.Context, scope, runID, kind string) (proposer, error) {
	if !control.ValidID(scope) || !control.ValidID(runID) {
		return proposer{}, control.ErrInvalid
	}
	link, err := t.store.GetLinkByRun(ctx, scope, runID)
	if err != nil {
		return proposer{}, err
	}
	if link.Kind != taskflow.KindWorker {
		return proposer{}, control.ErrDenied
	}
	p := control.Principal{Scope: scope, Owner: scope}
	tk, err := t.Tasks.Get(ctx, p, link.TaskID)
	if err != nil {
		return proposer{}, err
	}
	// Only the attempt that is live may propose. The task is Routed for a
	// moment after its Run exists and before the flow marks it Running.
	if tk.Attempt != link.Attempt || (tk.State != task.Routed && tk.State != task.Running) {
		return proposer{}, control.ErrConflict
	}
	assignments, err := t.Tasks.Assignments(ctx, p, tk.ID)
	if err != nil {
		return proposer{}, err
	}
	who := ""
	for _, a := range assignments {
		if a.Attempt == link.Attempt {
			who = a.Assignee
		}
	}
	if who == "" {
		return proposer{}, control.ErrNotFound
	}
	input, err := t.store.GetInput(ctx, scope, tk.ID)
	if err != nil {
		return proposer{}, err
	}
	ok, err := t.store.BumpProposal(ctx, scope, runID, kind, runProposalLimit)
	if err != nil {
		return proposer{}, err
	}
	if !ok {
		return proposer{}, control.ErrCapacity
	}
	return proposer{p: control.Principal{Scope: scope, Owner: tk.Owner}, task: tk, assignee: who, input: input}, nil
}

// ProposeMemory records a worker's memory proposal as a candidate that a
// person reviews. The key follows the layer: none for global, the assigned bot
// for bot, and the chat or person the task came from for chat and user; a task
// without that origin cannot propose into the layer.
func (t *Team) ProposeMemory(ctx context.Context, scope, runID string, m execution.MemoryProposal) error {
	who, err := t.proposerOf(ctx, scope, runID, sqlitestore.ProposalMemory)
	if err != nil {
		return err
	}
	layer := botmemory.Layer(m.Layer)
	var key string
	switch layer {
	case botmemory.LayerGlobal:
	case botmemory.LayerBot:
		key = who.assignee
	case botmemory.LayerChat:
		key = who.input.Origin.Chat
	case botmemory.LayerUser:
		key = who.input.Origin.User
	default:
		return control.ErrInvalid
	}
	if layer != botmemory.LayerGlobal && key == "" {
		return control.ErrInvalid
	}
	_, _, err = t.Memory.Propose(ctx, who.p, botmemory.ProposeInput{Layer: layer, Key: key, Text: m.Text, TaskID: who.task.ID})
	return err
}

// ProposeHandoff records a worker's handoff proposal in the audit, whatever the
// outcome, and, when the handoff is accepted, creates the child task. The
// sequence number is the number of handoffs the parent already has plus one,
// taken under a lock so two proposals never share one; the table's unique key
// on (parent, seq) backs that up. An identical proposal is recorded once. A
// child task that could not be created now is created by repairHandoffs.
func (t *Team) ProposeHandoff(ctx context.Context, scope, runID string, h execution.HandoffProposal) error {
	who, err := t.proposerOf(ctx, scope, runID, sqlitestore.ProposalHandoff)
	if err != nil {
		return err
	}
	t.handoffMu.Lock()
	existing, err := t.Handoffs.ByParent(ctx, who.p, who.task.ID)
	if err != nil {
		t.handoffMu.Unlock()
		return err
	}
	for _, e := range existing {
		if e.From == who.assignee && e.To == h.Handle && e.Text == h.Text && slices.Equal(e.Refs, h.Refs) {
			t.handoffMu.Unlock()
			return nil
		}
	}
	rec, err := t.Handoffs.Propose(ctx, who.p, handoff.Proposal{ParentTask: who.task.ID, From: who.assignee, To: h.Handle, Text: h.Text, Refs: slices.Clone(h.Refs), Seq: len(existing) + 1})
	t.handoffMu.Unlock()
	if err != nil {
		return err
	}
	if rec.State != handoff.StateAccepted {
		return nil
	}
	if err = t.startChild(ctx, who.p, rec, who.input.Origin); err != nil {
		t.logger.WarnContext(ctx, "Super handoff child not started yet", "action", "team.handoff", "scope", scope, "code", reconcileCode(err))
	}
	return nil
}

// startChild submits the task an accepted handoff stands for. The task ID is
// the one the handoff derived, so doing it twice changes nothing.
func (t *Team) startChild(ctx context.Context, p control.Principal, h handoff.Handoff, origin taskflow.Origin) error {
	_, err := t.Flow.Submit(ctx, p, taskflow.SubmitInput{ID: h.ChildTask, Text: h.Text, Handle: h.To, Origin: origin, Refs: slices.Clone(h.Refs)})
	return err
}

// repairHandoffs creates the child tasks of accepted handoffs that have none:
// the process stopped after the handoff was recorded and before its task was.
func (t *Team) repairHandoffs(ctx context.Context) {
	cfg, err := t.service.config.load()
	if err != nil || cfg.Team == nil {
		return
	}
	for _, scope := range teamScopes(cfg) {
		if ctx.Err() != nil {
			return
		}
		pending, err := t.store.ListHandoffsWithoutTask(ctx, scope, repairBatch)
		if err != nil {
			t.logger.WarnContext(ctx, "Super handoff repair incomplete", "action", "team.handoff_repair", "scope", scope, "code", reconcileCode(err))
			continue
		}
		for _, h := range pending {
			p := control.Principal{Scope: scope, Owner: h.Owner}
			var origin taskflow.Origin
			if parent, err := t.store.GetInput(ctx, scope, h.ParentTask); err == nil {
				origin = parent.Origin
			}
			if err := t.startChild(ctx, p, h, origin); err != nil {
				if ctx.Err() != nil {
					return
				}
				t.logger.WarnContext(ctx, "Super handoff child not started", "action", "team.handoff_repair", "scope", scope, "code", reconcileCode(err))
			}
		}
	}
}

// handoffRoster tells the handoff service which bots can take work.
type handoffRoster struct{ t *Team }

func (r handoffRoster) EnabledWorker(ctx context.Context, scope, handle string) (bool, error) {
	b, err := r.t.Bots.Get(ctx, control.Principal{Scope: scope, Owner: scope}, handle)
	if errors.Is(err, control.ErrNotFound) || errors.Is(err, control.ErrDenied) || errors.Is(err, control.ErrInvalid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return b.Enabled && b.Role == bot.RoleWorker, nil
}

// checkWorker accepts a handle that names a bot able to take tasks.
func (t *Team) checkWorker(ctx context.Context, p control.Principal, handle string) error {
	b, err := t.Bots.Get(ctx, p, handle)
	if err != nil {
		return err
	}
	if b.Role != bot.RoleWorker {
		return control.ErrInvalid
	}
	return nil
}

// resolveRefs turns the artifact references a task was submitted with into the
// grants its worker Run may read. A reference that is unknown in the scope is
// not found; the answer for one reference never changes.
func (t *Team) resolveRefs(ctx context.Context, p control.Principal, refs []string) ([]execution.ArtifactGrant, error) {
	out := make([]execution.ArtifactGrant, 0, len(refs))
	for _, text := range refs {
		ref, err := artifact.ParseRef(text)
		if err != nil {
			return nil, control.ErrInvalid
		}
		a, err := t.store.GetArtifact(ctx, p.Scope, ref)
		switch {
		case errors.Is(err, artifact.ErrNotFound):
			return nil, control.ErrNotFound
		case errors.Is(err, artifact.ErrInvalid):
			return nil, control.ErrInvalid
		case err != nil:
			return nil, err
		}
		out = append(out, execution.ArtifactGrant{Ref: a.Ref.String(), Path: a.Path, SHA256: a.Ref.SHA256, Bytes: a.Bytes})
	}
	return out, nil
}
