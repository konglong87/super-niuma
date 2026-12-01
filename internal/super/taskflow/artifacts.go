package taskflow

import (
	"context"
	"errors"
	"sort"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// receipts lists the write receipts of a delivered worker Run, one per path,
// ordered by path. Only succeeded jobs count. A path written more than once
// (by one job, or by several) keeps the receipt of the write that finished
// last, because the file on disk holds that content; an older receipt would
// no longer match it.
func receipts(r control.Run) []execution.WriteReceipt {
	jobs := make([]control.Job, 0, len(r.Jobs))
	for _, j := range r.Jobs {
		if j.Status == control.JobSucceeded {
			jobs = append(jobs, j)
		}
	}
	sort.SliceStable(jobs, func(i, k int) bool {
		if jobs[i].FinishedAtMS != jobs[k].FinishedAtMS {
			return jobs[i].FinishedAtMS < jobs[k].FinishedAtMS
		}
		return jobs[i].Spec.ID < jobs[k].Spec.ID
	})
	byPath := map[string]execution.WriteReceipt{}
	for _, j := range jobs {
		for _, w := range j.Result.Writes {
			byPath[w.Path] = w
		}
	}
	out := make([]execution.WriteReceipt, 0, len(byPath))
	for _, w := range byPath {
		out = append(out, w)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].Path < out[k].Path })
	return out
}

// registerArtifacts records the files the delivered Run wrote as artifacts of
// the task, before the task goes to review. It is safe to run again after a
// crash at any point: registering content that is already the latest version
// is a no-op. A non-empty blocked is the reason the task cannot go on (the
// file no longer matches its receipt, or cannot be stored at all); any other
// error is a store problem the next Reconcile pass tries again.
func (s *Service) registerArtifacts(ctx context.Context, p control.Principal, t task.Task, r control.Run) (blocked string, err error) {
	if s.Artifacts == nil {
		return "", nil
	}
	for _, w := range receipts(r) {
		_, err = s.Artifacts.Register(ctx, artifact.RegisterInput{
			Scope: p.Scope, TaskID: t.ID, Attempt: t.Attempt, Producer: t.Assignee,
			WorkRoot: r.Grant.Workspace, Receipt: w,
		})
		switch {
		case err == nil:
		case errors.Is(err, artifact.ErrChanged):
			return "artifact " + clip(w.Path, 200) + " changed after the worker wrote it", nil
		case errors.Is(err, artifact.ErrInvalid):
			return "worker output cannot be registered as an artifact", nil
		default:
			return "", err
		}
	}
	return "", nil
}

// attemptRefs is the artifact references of the files the worker Run of one
// attempt delivered.
func (s *Service) attemptRefs(ctx context.Context, p control.Principal, taskID string, attempt int) (refSet, error) {
	if s.Artifacts == nil {
		return refSet{}, nil
	}
	l, err := s.Store.GetLink(ctx, p.Scope, taskID, attempt, KindWorker)
	if errors.Is(err, control.ErrNotFound) {
		return refSet{}, nil
	}
	if err != nil {
		return refSet{}, err
	}
	r, err := s.run(ctx, p, l)
	if errors.Is(err, control.ErrNotFound) {
		return refSet{}, nil
	}
	if err != nil {
		return refSet{}, err
	}
	return s.runRefs(ctx, p, taskID, r)
}

// runRefs turns the newest registered version of every file the delivered
// worker Run wrote into references a later Run may read. The set is ordered by
// path and cut to execution.MaxArtifacts; a file the engine would not accept
// as a reference is left out. Both count as omitted. The result depends only
// on registered versions, so a replayed Start sees the same set.
func (s *Service) runRefs(ctx context.Context, p control.Principal, taskID string, r control.Run) (refSet, error) {
	written := map[string]bool{}
	for _, w := range receipts(r) {
		written[w.Path] = true
	}
	if s.Artifacts == nil || len(written) == 0 {
		return refSet{}, nil
	}
	list, err := s.Artifacts.List(ctx, p.Scope, taskID)
	if err != nil {
		return refSet{}, err
	}
	sort.Slice(list, func(i, k int) bool { return list[i].Path < list[k].Path })
	var out refSet
	for _, a := range list {
		if !written[a.Path] {
			continue
		}
		g := execution.ArtifactGrant{Ref: a.Ref.String(), Path: a.Path, SHA256: a.Ref.SHA256, Bytes: a.Bytes}
		if len(out.Grants) >= execution.MaxArtifacts || execution.ValidateArtifactGrants([]execution.ArtifactGrant{g}) != nil {
			out.Omitted++
			continue
		}
		out.Grants = append(out.Grants, g)
	}
	return out, nil
}
