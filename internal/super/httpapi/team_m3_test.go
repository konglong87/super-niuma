package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

type everyoneWorks struct{}

func (everyoneWorks) EnabledWorker(context.Context, string, string) (bool, error) { return true, nil }

type skillCall struct {
	p                       control.Principal
	id, skill, text, handle string
}

// m3Handler serves the team routes over real SQLite services; submitting a
// skill is recorded rather than run.
func m3Handler(t *testing.T) (http.Handler, *Team, *[]skillCall) {
	t.Helper()
	store, err := sqlitestore.Open(context.Background(), filepath.Join(t.TempDir(), "private", "work-orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	calls := &[]skillCall{}
	tasks := task.NewService(store, nil)
	team := &Team{Bots: bot.NewService(store, nil), Tasks: tasks, Prompts: prompt.NewService(store, nil), Memories: botmemory.NewService(store, nil),
		Handoffs: handoff.NewService(store, everyoneWorks{}, store, nil)}
	team.Submit = func(ctx context.Context, p control.Principal, id, text, handle string) (Submission, error) {
		tk, err := tasks.Create(ctx, p, task.CreateInput{ID: id, Title: text})
		return Submission{Task: tk}, err
	}
	team.SubmitSkill = func(ctx context.Context, p control.Principal, id, skill, text, handle string) (Submission, error) {
		*calls = append(*calls, skillCall{p, id, skill, text, handle})
		if skill == "missing" {
			return Submission{}, control.ErrNotFound
		}
		tk, err := tasks.Create(ctx, p, task.CreateInput{ID: id, Title: skill})
		return Submission{Task: tk}, err
	}
	return NewHandler(Config{Service: workorder.NewService(store, logger), AllowedHost: testHost, Logger: logger, Team: team}), team, calls
}

func TestPromptRoutes(t *testing.T) {
	h, _, _ := m3Handler(t)
	create := `{"name":"weekly-report","kind":"skill","bot_handle":"writer","body":"Write the weekly report."}`
	w := serve(h, request(http.MethodPost, teamBase+"/prompts", create))
	if w.Code != http.StatusCreated {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
	skill := decodeJSON[prompt.Prompt](t, w.Body.Bytes())
	if skill.Scope != "team-a" || skill.Owner != "team-a" || skill.Kind != prompt.KindSkill || !skill.Enabled || skill.Version != 1 || skill.BotHandle != "writer" {
		t.Fatalf("created %+v", skill)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts", create)), http.StatusConflict, codeTeamConflict)
	routine := `{"name":"daily-check","kind":"routine","bot_handle":"coder","body":"Run the checks.","schedule":"30  9 * * *"}`
	w = serve(h, request(http.MethodPost, teamBase+"/prompts", routine))
	if w.Code != http.StatusCreated {
		t.Fatalf("routine %d %s", w.Code, w.Body)
	}
	if r := decodeJSON[prompt.Prompt](t, w.Body.Bytes()); r.Schedule != "30 9 * * *" || r.Kind != prompt.KindRoutine {
		t.Fatalf("routine %+v", r)
	}
	for _, bad := range []string{
		`{"name":"Bad Name","kind":"skill","body":"x"}`,
		`{"name":"no-body","kind":"skill","body":""}`,
		`{"name":"odd-kind","kind":"macro","body":"x"}`,
		`{"name":"no-bot","kind":"routine","body":"x","schedule":"* * * * *"}`,
		`{"name":"bad-cron","kind":"routine","bot_handle":"coder","body":"x","schedule":"every day"}`,
	} {
		requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts", bad)), http.StatusBadRequest, codeTeamInvalid)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts", `{"name":"x-skill","extra":"no"}`)), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts", `{"name":null}`)), http.StatusBadRequest, codeInvalidRequest)

	w = serve(h, request(http.MethodGet, teamBase+"/prompts", ""))
	if list := decodeJSON[struct{ Items []prompt.Prompt }](t, w.Body.Bytes()); w.Code != http.StatusOK || len(list.Items) != 2 {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/prompts/"+skill.ID, ""))
	if w.Code != http.StatusOK || decodeJSON[prompt.Prompt](t, w.Body.Bytes()).Name != "weekly-report" {
		t.Fatalf("get %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/prompts/prm-missing", "")), http.StatusNotFound, codeNotFound)

	// Update is a compare-and-swap on the version.
	update := `{"version":1,"bot_handle":"coder","body":"Write it twice."}`
	w = serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID, update))
	updated := decodeJSON[prompt.Prompt](t, w.Body.Bytes())
	if w.Code != http.StatusOK || updated.Version != 2 || updated.Body != "Write it twice." || updated.BotHandle != "coder" {
		t.Fatalf("update %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID, update)), http.StatusConflict, codeTeamConflict)

	w = serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID+"/disable", `{"version":2}`))
	if off := decodeJSON[prompt.Prompt](t, w.Body.Bytes()); w.Code != http.StatusOK || off.Enabled || off.Version != 3 {
		t.Fatalf("disable %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID+"/enable", `{"version":3}`))
	if on := decodeJSON[prompt.Prompt](t, w.Body.Bytes()); w.Code != http.StatusOK || !on.Enabled || on.Version != 4 {
		t.Fatalf("enable %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID+"/enable", `{"version":3}`)), http.StatusConflict, codeTeamConflict)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/prompts/"+skill.ID+"/enable", `{"version":4,"x":1}`)), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, serve(h, request(http.MethodPut, teamBase+"/prompts", `{}`)), http.StatusMethodNotAllowed, codeMethod)
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/prompts/"+skill.ID+"/enable", "")), http.StatusMethodNotAllowed, codeMethod)
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/prompts?state=x", "")), http.StatusBadRequest, codeInvalidRequest)
}

func TestMemoryRoutes(t *testing.T) {
	h, team, _ := m3Handler(t)
	ctx := context.Background()
	p := control.Principal{Scope: "team-a", Owner: "team-a"}

	// A person adds one directly; a bot's proposal arrives as a candidate.
	w := serve(h, request(http.MethodPost, teamBase+"/memories", `{"layer":"global","text":"Prefer short answers."}`))
	added := decodeJSON[botmemory.Entry](t, w.Body.Bytes())
	if w.Code != http.StatusCreated || added.State != botmemory.StateCandidate || added.Layer != botmemory.LayerGlobal || added.Version != 1 {
		t.Fatalf("add %d %s", w.Code, w.Body)
	}
	if again := serve(h, request(http.MethodPost, teamBase+"/memories", `{"layer":"global","text":"prefer   short answers."}`)); again.Code != http.StatusOK || decodeJSON[botmemory.Entry](t, again.Body.Bytes()).ID != added.ID {
		t.Fatalf("duplicate %d %s", again.Code, again.Body)
	}
	w = serve(h, request(http.MethodPost, teamBase+"/memories", `{"layer":"bot","key":"coder","text":"Run gofmt.","active":true}`))
	if active := decodeJSON[botmemory.Entry](t, w.Body.Bytes()); w.Code != http.StatusCreated || active.State != botmemory.StateActive {
		t.Fatalf("add active %d %s", w.Code, w.Body)
	}
	if _, _, err := team.Memories.Propose(ctx, p, botmemory.ProposeInput{Layer: botmemory.LayerUser, Key: "alice", Text: "Likes lists.", TaskID: "task-1"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"layer":"bot","text":"no key"}`, `{"layer":"galaxy","text":"x"}`, `{"layer":"global","text":""}`} {
		requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories", bad)), http.StatusBadRequest, codeTeamInvalid)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories", `{"layer":"global","text":"x","source":"forged"}`)), http.StatusBadRequest, codeInvalidRequest)

	list := func(query string) []botmemory.Entry {
		t.Helper()
		w := serve(h, request(http.MethodGet, teamBase+"/memories"+query, ""))
		if w.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, w.Code, w.Body)
		}
		return decodeJSON[struct{ Items []botmemory.Entry }](t, w.Body.Bytes()).Items
	}
	if got := list(""); len(got) != 2 {
		t.Fatalf("candidates by default: %+v", got)
	}
	if got := list("?state=active"); len(got) != 1 || got[0].Layer != botmemory.LayerBot {
		t.Fatalf("active: %+v", got)
	}
	if got := list("?state=rejected"); len(got) != 0 {
		t.Fatalf("rejected: %+v", got)
	}
	for _, q := range []string{"?state=bogus", "?state=active&state=candidate", "?other=1", "?state="} {
		requireError(t, serve(h, request(http.MethodGet, teamBase+"/memories"+q, "")), http.StatusBadRequest, codeInvalidRequest)
	}

	// Review: approve, then a stale approve conflicts; reject; archive.
	w = serve(h, request(http.MethodPost, teamBase+"/memories/"+added.ID+"/approve", `{"version":1}`))
	if ok := decodeJSON[botmemory.Entry](t, w.Body.Bytes()); w.Code != http.StatusOK || ok.State != botmemory.StateActive || ok.Version != 2 {
		t.Fatalf("approve %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories/"+added.ID+"/approve", `{"version":1}`)), http.StatusConflict, codeTeamConflict)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories/"+added.ID+"/reject", `{"version":2}`)), http.StatusConflict, codeTeamConflict)
	w = serve(h, request(http.MethodPost, teamBase+"/memories/"+added.ID+"/archive", `{"version":2}`))
	if gone := decodeJSON[botmemory.Entry](t, w.Body.Bytes()); w.Code != http.StatusOK || gone.State != botmemory.StateArchived {
		t.Fatalf("archive %d %s", w.Code, w.Body)
	}
	user := list("")[0]
	w = serve(h, request(http.MethodPost, teamBase+"/memories/"+user.ID+"/reject", `{"version":1}`))
	if no := decodeJSON[botmemory.Entry](t, w.Body.Bytes()); w.Code != http.StatusOK || no.State != botmemory.StateRejected {
		t.Fatalf("reject %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/memories/"+user.ID, ""))
	if got := decodeJSON[botmemory.Entry](t, w.Body.Bytes()); w.Code != http.StatusOK || got.Source != "task-1" || got.State != botmemory.StateRejected {
		t.Fatalf("get %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/memories/mem-missing", "")), http.StatusNotFound, codeNotFound)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories/mem-missing/approve", `{"version":1}`)), http.StatusNotFound, codeNotFound)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories/"+user.ID+"/approve", `{}`)), http.StatusBadRequest, codeTeamInvalid)
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/memories/"+user.ID+"/approve", "")), http.StatusMethodNotAllowed, codeMethod)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/memories/"+user.ID, `{}`)), http.StatusMethodNotAllowed, codeMethod)
}

func TestHandoffRoutes(t *testing.T) {
	h, team, _ := m3Handler(t)
	ctx := context.Background()
	p := control.Principal{Scope: "team-a", Owner: "team-a"}
	if _, err := team.Tasks.Create(ctx, p, task.CreateInput{ID: "parent-1", Title: "parent"}); err != nil {
		t.Fatal(err)
	}
	ok, err := team.Handoffs.Propose(ctx, p, handoff.Proposal{ParentTask: "parent-1", From: "coder", To: "writer", Text: "continue", Refs: []string{"art-1@1"}, Seq: 1})
	if err != nil || ok.State != handoff.StateAccepted {
		t.Fatalf("%+v %v", ok, err)
	}
	refused, err := team.Handoffs.Propose(ctx, p, handoff.Proposal{ParentTask: "parent-1", From: "coder", To: "coder", Text: "me again", Seq: 2})
	if err != nil || refused.State != handoff.StateRejected {
		t.Fatalf("%+v %v", refused, err)
	}

	w := serve(h, request(http.MethodGet, teamBase+"/tasks/parent-1/handoffs", ""))
	list := decodeJSON[struct{ Items []handoff.Handoff }](t, w.Body.Bytes()).Items
	if w.Code != http.StatusOK || len(list) != 2 || list[0].ID != ok.ID || list[1].Reason != handoff.ReasonSelfHandoff {
		t.Fatalf("by parent %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/tasks/"+ok.ChildTask+"/handoff", ""))
	if got := decodeJSON[handoff.Handoff](t, w.Body.Bytes()); w.Code != http.StatusOK || got.ID != ok.ID || got.ParentTask != "parent-1" || got.To != "writer" || len(got.Refs) != 1 {
		t.Fatalf("by child %d %s", w.Code, w.Body)
	}
	// The rejected one has a derived child ID that never became a task, yet the audit is found by it.
	w = serve(h, request(http.MethodGet, teamBase+"/tasks/"+refused.ChildTask+"/handoff", ""))
	if got := decodeJSON[handoff.Handoff](t, w.Body.Bytes()); w.Code != http.StatusOK || got.State != handoff.StateRejected {
		t.Fatalf("rejected by child %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/tasks/no-parent/handoffs", "")), http.StatusNotFound, codeNotFound)
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/tasks/parent-1/handoff", "")), http.StatusNotFound, codeNotFound)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/tasks/parent-1/handoffs", `{}`)), http.StatusMethodNotAllowed, codeMethod)
}

func TestTaskSubmissionWithASkill(t *testing.T) {
	h, _, calls := m3Handler(t)
	w := serve(h, request(http.MethodPost, teamBase+"/tasks", `{"skill":"weekly-report","text":"summarize the sprint","handle":"writer"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls %+v", *calls)
	}
	c := (*calls)[0]
	if c.p != (control.Principal{Scope: "team-a", Owner: "team-a"}) || c.skill != "weekly-report" || c.text != "summarize the sprint" || c.handle != "writer" || c.id != taskID("test-key") {
		t.Fatalf("call %+v", c)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/tasks", `{"skill":"missing","text":"x"}`)), http.StatusNotFound, codeNotFound)
	// Without a skill the plain path is used.
	plain := request(http.MethodPost, teamBase+"/tasks", `{"text":"plain"}`)
	plain.Header.Set("Idempotency-Key", "another-key")
	if w = serve(h, plain); w.Code != http.StatusOK || len(*calls) != 2 {
		t.Fatalf("%d %s %d", w.Code, w.Body, len(*calls))
	}
}

func TestM3RoutesAnswer503WithoutTheirService(t *testing.T) {
	h, team, _ := m3Handler(t)
	team.Prompts, team.Memories, team.Handoffs, team.SubmitSkill = nil, nil, nil, nil
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/prompts", ""},
		{http.MethodPost, "/prompts", `{"name":"a-skill","kind":"skill","body":"x"}`},
		{http.MethodGet, "/memories", ""},
		{http.MethodPost, "/memories/mem-1/approve", `{"version":1}`},
		{http.MethodGet, "/tasks/t1/handoffs", ""},
		{http.MethodGet, "/tasks/t1/handoff", ""},
		{http.MethodPost, "/tasks", `{"skill":"weekly-report","text":"x"}`},
	} {
		requireError(t, serve(h, request(tc.method, teamBase+tc.path, tc.body)), http.StatusServiceUnavailable, codeUnavailable)
	}
	// The routes that were already there keep working.
	if w := serve(h, request(http.MethodGet, teamBase+"/bots", "")); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
