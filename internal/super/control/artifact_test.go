package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/execution"
)

type noopArtifactReader struct{}

func (noopArtifactReader) ReadArtifact(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("not used")
}

const testSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testArtifacts() []execution.ArtifactGrant {
	return []execution.ArtifactGrant{
		{Ref: "art-b@2", Path: "artifacts/b.md", SHA256: testSHA, Bytes: 10},
		{Ref: "art-a@1", Path: "artifacts/a.md", SHA256: testSHA, Bytes: 0},
	}
}

func startInput(t *testing.T, key string, artifacts []execution.ArtifactGrant) StartInput {
	return StartInput{Key: key, Objective: "objective", Grant: testGrant(t), Artifacts: artifacts}
}

var localPrincipal = Principal{Scope: LocalScope, Owner: LocalOwner}

func TestStartWithArtifactsAreIdempotentAndConflictOnADifferentSet(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	in := startInput(t, "with-artifacts", testArtifacts())
	g := in.Grant
	first, created, err := e.StartWith(ctx, localPrincipal, in)
	if err != nil || !created || len(first.Artifacts) != 2 {
		t.Fatalf("start: created=%v artifacts=%v err=%v", created, first.Artifacts, err)
	}
	if first.Artifacts[0].Ref != "art-a@1" {
		t.Fatalf("refs not stored in canonical order: %v", first.Artifacts)
	}
	// The same set in any order is the same request.
	reversed := in
	reversed.Artifacts = []execution.ArtifactGrant{testArtifacts()[1], testArtifacts()[0]}
	again, created, err := e.StartWith(ctx, localPrincipal, reversed)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay: created=%v err=%v", created, err)
	}
	for name, artifacts := range map[string][]execution.ArtifactGrant{
		"fewer":       testArtifacts()[:1],
		"none":        nil,
		"other ref":   {testArtifacts()[0], {Ref: "art-a@2", Path: "artifacts/a.md", SHA256: testSHA}},
		"other bytes": {testArtifacts()[0], {Ref: "art-a@1", Path: "artifacts/a.md", SHA256: testSHA, Bytes: 1}},
		"other path":  {testArtifacts()[0], {Ref: "art-a@1", Path: "artifacts/z.md", SHA256: testSHA}},
	} {
		in := in
		in.Artifacts = artifacts
		if _, _, err := e.StartWith(ctx, localPrincipal, in); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
	// Start is StartWith without references, under the same key rules.
	if _, _, err := e.Start(ctx, localPrincipal, "with-artifacts", "objective", "", g, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("Start over a run with refs: %v", err)
	}
	plain, _, err := e.Start(ctx, localPrincipal, "plain", "objective", "", g, nil)
	if err != nil || len(plain.Artifacts) != 0 {
		t.Fatalf("plain start: %+v %v", plain.Artifacts, err)
	}
	withG := func(artifacts []execution.ArtifactGrant) StartInput {
		return StartInput{Key: "plain", Objective: "objective", Grant: g, Artifacts: artifacts}
	}
	if _, _, err := e.StartWith(ctx, localPrincipal, withG(testArtifacts())); !errors.Is(err, ErrConflict) {
		t.Errorf("StartWith over a run without refs: %v", err)
	}
	if again, created, err := e.StartWith(ctx, localPrincipal, withG(nil)); err != nil || created || again.ID != plain.ID {
		t.Errorf("StartWith without refs is not Start: created=%v err=%v", created, err)
	}
}

func TestStartWithRejectsInvalidArtifacts(t *testing.T) {
	ok := testArtifacts()[0]
	with := func(f func(*execution.ArtifactGrant)) []execution.ArtifactGrant {
		g := ok
		f(&g)
		return []execution.ArtifactGrant{g}
	}
	many := make([]execution.ArtifactGrant, execution.MaxArtifacts+1)
	for i := range many {
		many[i] = execution.ArtifactGrant{Ref: fmt.Sprintf("art-%d@1", i), Path: "artifacts/f.md", SHA256: testSHA}
	}
	cases := map[string][]execution.ArtifactGrant{
		"over the limit": many,
		"bad ref":        with(func(g *execution.ArtifactGrant) { g.Ref = "art-a" }),
		"zero version":   with(func(g *execution.ArtifactGrant) { g.Ref = "art-a@0" }),
		"bad path":       with(func(g *execution.ArtifactGrant) { g.Path = "../x" }),
		"absolute path":  with(func(g *execution.ArtifactGrant) { g.Path = "/x" }),
		"uppercase sha":  with(func(g *execution.ArtifactGrant) { g.SHA256 = strings.ToUpper(testSHA) }),
		"short sha":      with(func(g *execution.ArtifactGrant) { g.SHA256 = "abc" }),
		"negative bytes": with(func(g *execution.ArtifactGrant) { g.Bytes = -1 }),
		"duplicate ref":  {ok, ok},
	}
	e := testEngine()
	for name, artifacts := range cases {
		if _, _, err := e.StartWith(context.Background(), localPrincipal, startInput(t, "invalid", artifacts)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
	// The limit itself is allowed.
	exact := make([]execution.ArtifactGrant, execution.MaxArtifacts)
	for i := range exact {
		exact[i] = execution.ArtifactGrant{Ref: fmt.Sprintf("art-%d@1", i), Path: "artifacts/f.md", SHA256: testSHA}
	}
	if _, _, err := e.StartWith(context.Background(), localPrincipal, startInput(t, "exact", exact)); err != nil {
		t.Errorf("%d refs: %v", execution.MaxArtifacts, err)
	}
}

func TestRunWithoutArtifactsFieldStillReadsValidatesAndExecutes(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	run, _, err := e.Start(ctx, localPrincipal, "old", "objective", "", testGrant(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A Run stored before the field existed has no artifacts key at all, and a
	// Run without references serializes exactly like one.
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, present := fields["artifacts"]; present {
		t.Fatal("a Run without references serializes an artifacts key")
	}
	var old Run
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRun(old); err != nil || len(old.Artifacts) != 0 || !SameIntent(old, run) {
		t.Fatalf("old run: err=%v artifacts=%v", err, old.Artifacts)
	}
	var seen []execution.Request
	e.Executor = fakeExecutor{fn: func(_ context.Context, r execution.Request) (execution.Result, error) {
		seen = append(seen, r)
		return execution.Result{Text: "fixture", UsageKnown: true}, nil
	}}
	if _, err := e.Step(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.GetRun(ctx, run.Scope, run.ID)
	if len(seen) != 1 || len(seen[0].Artifacts) != 0 || got.Jobs[0].Status != JobSucceeded {
		t.Fatalf("old run did not execute normally: requests=%d status=%s", len(seen), got.Jobs[0].Status)
	}
}

func TestWorkerPassesArtifactsScopeAndReaderToEveryJob(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	reader := noopArtifactReader{}
	e.Artifacts = reader
	g := testGrant(t)
	g.Nodes = []Node{
		{ID: "one", Instruction: "first", MaxTurns: 1, MaxOutputTokens: 10},
		{ID: "two", Instruction: "second", DependsOn: []string{"one"}, MaxTurns: 1, MaxOutputTokens: 10},
	}
	var mu sync.Mutex
	got := map[string]execution.Request{}
	e.Executor = fakeExecutor{fn: func(_ context.Context, r execution.Request) (execution.Result, error) {
		mu.Lock()
		got[r.JobID] = r
		mu.Unlock()
		return execution.Result{Text: "fixture", UsageKnown: true}, nil
	}}
	in := StartInput{Key: "pass", Objective: "objective", Grant: g, Artifacts: testArtifacts()}
	run, _, err := e.StartWith(ctx, localPrincipal, in)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if worked, err := e.Step(ctx, "worker"); err != nil || !worked {
			t.Fatalf("step %d: worked=%v err=%v", i, worked, err)
		}
	}
	if len(got) != 2 {
		t.Fatalf("jobs executed: %d", len(got))
	}
	for id, r := range got {
		if r.Scope != run.Scope || r.ArtifactReader != execution.ArtifactReader(reader) || len(r.Artifacts) != 2 || r.Artifacts[0] != run.Artifacts[0] || r.Artifacts[1] != run.Artifacts[1] {
			t.Errorf("job %s request: scope=%q artifacts=%v", id, r.Scope, r.Artifacts)
		}
	}
}

func TestMissingArtifactReaderFailsTheJobWithoutRetry(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	calls := 0
	e.Executor = fakeExecutor{fn: func(context.Context, execution.Request) (execution.Result, error) {
		calls++
		return execution.Result{Text: "fixture", UsageKnown: true}, nil
	}}
	run, _, err := e.StartWith(ctx, localPrincipal, startInput(t, "no-reader", testArtifacts()))
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := e.Step(ctx, "worker"); err != nil || !worked {
		t.Fatalf("step: worked=%v err=%v", worked, err)
	}
	got, _ := e.Store.GetRun(ctx, run.Scope, run.ID)
	if calls != 0 || got.Status != Failed || got.SafeCode != SafeArtifactsUnavailable || got.Jobs[0].Status != JobFailed || got.Jobs[0].SafeCode != "artifacts_unavailable" {
		t.Fatalf("calls=%d status=%s run code=%q job=%s/%q", calls, got.Status, got.SafeCode, got.Jobs[0].Status, got.Jobs[0].SafeCode)
	}
	for i := 0; i < 3; i++ {
		if _, err := e.Step(ctx, "worker"); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := e.Store.GetRun(ctx, run.Scope, run.ID)
	if calls != 0 || after.Version != got.Version || after.Jobs[0].Attempts != 1 {
		t.Fatalf("failed run was retried: calls=%d attempts=%d version %d→%d", calls, after.Jobs[0].Attempts, got.Version, after.Version)
	}
}

func TestRunWithoutArtifactsNeedsNoReader(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	run, _, err := e.Start(ctx, localPrincipal, "plain", "objective", "", testGrant(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Step(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.GetRun(ctx, run.Scope, run.ID)
	if got.Jobs[0].Status != JobSucceeded {
		t.Fatalf("job %s/%q", got.Jobs[0].Status, got.Jobs[0].SafeCode)
	}
}

type noopProposalSink struct{}

func (noopProposalSink) ProposeMemory(context.Context, string, string, execution.MemoryProposal) error {
	return nil
}
func (noopProposalSink) ProposeHandoff(context.Context, string, string, execution.HandoffProposal) error {
	return nil
}

func TestWorkerPassesProposalSinkScopeAndRunToEveryJob(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	sink := noopProposalSink{}
	e.Proposals = sink
	g := testGrant(t)
	g.Nodes = []Node{
		{ID: "one", Instruction: "first", MaxTurns: 1, MaxOutputTokens: 10},
		{ID: "two", Instruction: "second", DependsOn: []string{"one"}, MaxTurns: 1, MaxOutputTokens: 10},
	}
	var mu sync.Mutex
	got := map[string]execution.Request{}
	e.Executor = fakeExecutor{fn: func(_ context.Context, r execution.Request) (execution.Result, error) {
		mu.Lock()
		got[r.JobID] = r
		mu.Unlock()
		return execution.Result{Text: "fixture", UsageKnown: true}, nil
	}}
	run, _, err := e.StartWith(ctx, localPrincipal, StartInput{Key: "sink", Objective: "objective", Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if worked, err := e.Step(ctx, "worker"); err != nil || !worked {
			t.Fatalf("step %d: worked=%v err=%v", i, worked, err)
		}
	}
	if len(got) != 2 {
		t.Fatalf("jobs executed: %d", len(got))
	}
	for id, r := range got {
		if r.Proposals != execution.ProposalSink(sink) || r.Scope != run.Scope || r.RunID != run.ID {
			t.Errorf("job %s request: sink=%v scope=%q run=%q", id, r.Proposals, r.Scope, r.RunID)
		}
	}
}

func TestWorkerWithoutProposalSinkLeavesRequestsUnchanged(t *testing.T) {
	ctx := context.Background()
	e := testEngine()
	var seen []execution.Request
	e.Executor = fakeExecutor{fn: func(_ context.Context, r execution.Request) (execution.Result, error) {
		seen = append(seen, r)
		return execution.Result{Text: "fixture", UsageKnown: true}, nil
	}}
	if _, _, err := e.Start(ctx, localPrincipal, "nosink", "objective", "", testGrant(t), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Step(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Proposals != nil {
		t.Fatalf("requests=%d proposals=%v", len(seen), seen)
	}
}
