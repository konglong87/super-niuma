package router

import (
	"context"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/control"
)

type fakeTeam struct {
	ready    bool
	readyErr error
	receipt  TaskReceipt
	err      error
	calls    []string // "id|text"
	scopes   []control.Principal
	origins  []Origin
}

// skillTeam is a fakeTeam that also takes /skill.
type skillTeam struct {
	fakeTeam
	skillCalls []string // "id|name|text"
}

func (f *skillTeam) SubmitSkill(_ context.Context, p control.Principal, id, name, text string, o Origin) (TaskReceipt, error) {
	f.skillCalls = append(f.skillCalls, id+"|"+name+"|"+text)
	f.origins = append(f.origins, o)
	return f.receipt, f.err
}

func (f *fakeTeam) Ready(_ context.Context, p control.Principal) (bool, error) {
	f.scopes = append(f.scopes, p)
	return f.ready, f.readyErr
}

func (f *fakeTeam) SubmitTask(_ context.Context, p control.Principal, id, text string, o Origin) (TaskReceipt, error) {
	f.calls = append(f.calls, id+"|"+text)
	f.origins = append(f.origins, o)
	return f.receipt, f.err
}

func teamFixture(t *testing.T, team *fakeTeam) (*Service, *memoryStore, Envelope) {
	t.Helper()
	s, m, _, e := fixture(t)
	WithTeam(team)(s)
	e.Text = "  please fix the login page  "
	return s, m, e
}

func TestFreeTextGoesToTeamWhenReady(t *testing.T) {
	team := &fakeTeam{ready: true, receipt: TaskReceipt{UsedLLM: true}}
	s, m, e := teamFixture(t, team)
	d, err := s.Handle(context.Background(), e)
	want := TaskID(e.Provider, e.Account, e.MessageID)
	if err != nil || d.Action != ActionTask || d.Code != CodeAccepted || d.TaskID != want || !d.UsedLLM || d.RunID != "" {
		t.Fatalf("decision %+v err %v", d, err)
	}
	if !ValidDecision(d) {
		t.Fatal("task decision rejected by ValidDecision")
	}
	if len(team.calls) != 1 || team.calls[0] != want+"|please fix the login page" || m.creates != 0 {
		t.Fatalf("calls %v creates %d", team.calls, m.creates)
	}
	if p := team.scopes[0]; p.Scope != "scope" || p.Owner != "owner" || p.LocalAdmin {
		t.Fatalf("principal %+v", p)
	}
	// A redelivered message (new event and nonce) maps to the same task.
	e.EventID, e.Nonce = "event-2", "nonce-2"
	again, err := s.Handle(context.Background(), e)
	if err != nil || again.TaskID != want || len(team.calls) != 2 || team.calls[1] != team.calls[0] {
		t.Fatalf("replay %+v %v %v", again, err, team.calls)
	}
	other := e
	other.MessageID = "message-2"
	if d, _ := s.Handle(context.Background(), other); d.TaskID == want {
		t.Fatal("different messages share a task ID")
	}
}

func TestFreeTextClarifiesWithoutTeam(t *testing.T) {
	for _, tc := range []struct {
		name string
		team *fakeTeam
	}{{"no team", nil}, {"no worker", &fakeTeam{ready: false}}} {
		t.Run(tc.name, func(t *testing.T) {
			s, m, _, e := fixture(t)
			if tc.team != nil {
				WithTeam(tc.team)(s)
			}
			e.Text = "please do something"
			d, err := s.Handle(context.Background(), e)
			if err != nil || d.Action != ActionClarification || d.Code != CodeClarification || d.TaskID != "" || d.UsedLLM || m.creates != 0 {
				t.Fatalf("%+v %v", d, err)
			}
			if tc.team != nil && len(tc.team.calls) != 0 {
				t.Fatal("submitted without a worker")
			}
		})
	}
}

func TestFreeTextCarriesTheOrigin(t *testing.T) {
	team := &fakeTeam{ready: true}
	s, _, e := teamFixture(t, team)
	if _, err := s.Handle(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if len(team.origins) != 1 || team.origins[0] != (Origin{Chat: e.Chat, User: e.Sender}) {
		t.Fatalf("origin %+v", team.origins)
	}
}

func TestSkillCommandSubmitsThroughTheTeam(t *testing.T) {
	team := &skillTeam{fakeTeam: fakeTeam{ready: true, receipt: TaskReceipt{}}}
	s, m, _, e := fixture(t)
	WithTeam(team)(s)
	e.Text = "/skill weekly-report\n  summarize the week \n"
	d, err := s.Handle(context.Background(), e)
	want := TaskID(e.Provider, e.Account, e.MessageID)
	if err != nil || d.Action != ActionTask || d.Code != CodeAccepted || d.TaskID != want || d.UsedLLM || !ValidDecision(d) {
		t.Fatalf("%+v %v", d, err)
	}
	if len(team.skillCalls) != 1 || team.skillCalls[0] != want+"|weekly-report|summarize the week" || len(team.calls) != 0 || m.creates != 0 {
		t.Fatalf("calls %v %v", team.skillCalls, team.calls)
	}
	if team.origins[0] != (Origin{Chat: e.Chat, User: e.Sender}) {
		t.Fatalf("origin %+v", team.origins)
	}
}

func TestSkillCommandRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		team       Team
		code       string
		action     string
		wantErr    bool
	}{
		{"no text", "/skill only-name", &skillTeam{fakeTeam: fakeTeam{ready: true}}, CodeInvalid, ActionRejected, true},
		{"no name", "/skill", &skillTeam{fakeTeam: fakeTeam{ready: true}}, CodeInvalid, ActionRejected, true},
		{"team without skills", "/skill a-skill hello", &fakeTeam{ready: true}, CodeCommand, ActionRejected, true},
		{"team not ready", "/skill a-skill hello", &skillTeam{}, CodeClarification, ActionClarification, false},
		{"unknown skill", "/skill a-skill hello", &skillTeam{fakeTeam: fakeTeam{ready: true, err: control.ErrNotFound}}, CodeDenied, ActionRejected, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _, e := fixture(t)
			WithTeam(tc.team)(s)
			e.Text = tc.text
			d, err := s.Handle(context.Background(), e)
			if (err != nil) != tc.wantErr || d.Action != tc.action || d.Code != tc.code || d.TaskID != "" {
				t.Fatalf("%+v %v", d, err)
			}
		})
	}
	// Without a team at all the command is unsupported, like any unknown one.
	s, _, _, e := fixture(t)
	e.Text = "/skill a-skill hello"
	if d, err := s.Handle(context.Background(), e); err == nil || d.Code != CodeCommand {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestEmptyFreeTextNeverReachesTeam(t *testing.T) {
	team := &fakeTeam{ready: true}
	s, _, e := teamFixture(t, team)
	e.Text = "   "
	d, err := s.Handle(context.Background(), e)
	if err != nil || d.Action != ActionClarification || d.Code != CodeClarification || len(team.calls) != 0 || len(team.scopes) != 0 {
		t.Fatalf("%+v %v calls=%v", d, err, team.calls)
	}
}

func TestFreeTextAsksForHandleWhenDispatchCannotChoose(t *testing.T) {
	team := &fakeTeam{ready: true, receipt: TaskReceipt{Clarify: true}}
	s, _, e := teamFixture(t, team)
	d, err := s.Handle(context.Background(), e)
	if err != nil || d.Action != ActionClarification || d.Code != CodeHandleRequired || d.TaskID == "" || d.UsedLLM {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestFreeTextTeamErrorsAreSafe(t *testing.T) {
	for _, tc := range []struct {
		name string
		team *fakeTeam
		code string
	}{
		{"ready unavailable", &fakeTeam{readyErr: control.ErrUnavailable}, CodeUnavailable},
		{"submit conflict", &fakeTeam{ready: true, err: control.ErrConflict}, CodeConflict},
		{"submit invalid", &fakeTeam{ready: true, err: control.ErrInvalid}, CodeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, e := teamFixture(t, tc.team)
			d, err := s.Handle(context.Background(), e)
			if err == nil || d.Action != ActionRejected || d.Code != tc.code || d.TaskID != "" {
				t.Fatalf("%+v %v", d, err)
			}
		})
	}
}

func TestCommandsStillBypassTeam(t *testing.T) {
	team := &fakeTeam{ready: true}
	s, m, e := teamFixture(t, team)
	e.Text = "/run private objective"
	d, err := s.Handle(context.Background(), e)
	if err != nil || d.Action != ActionRun || d.UsedLLM || m.creates != 1 || len(team.calls) != 0 || len(team.scopes) != 0 {
		t.Fatalf("%+v %v calls=%v", d, err, team.calls)
	}
}

func TestValidDecisionOpensUsedLLMOnlyForTasks(t *testing.T) {
	ok := []Decision{
		{Action: ActionTask, Code: CodeAccepted, TaskID: "chat-1", UsedLLM: true},
		{Action: ActionTask, Code: CodeAccepted, TaskID: "chat-1"},
		{Action: ActionStatus, Code: "status_running", RunID: "run-1"},
		{Action: ActionCancel, Code: CodeCancelled, RunID: "run-1"},
	}
	for _, d := range ok {
		if !ValidDecision(d) {
			t.Errorf("rejected %+v", d)
		}
	}
	bad := []Decision{
		{Action: ActionStatus, Code: "status_running", RunID: "run-1", UsedLLM: true},
		{Action: ActionCancel, Code: CodeCancelled, RunID: "run-1", UsedLLM: true},
		{Action: ActionRun, Code: CodeAccepted, RunID: "run-1", UsedLLM: true},
		{Action: ActionStatus, Code: "status_running", RunID: "run-1", TaskID: "chat-1"},
		{Action: ActionTask, Code: CodeAccepted},
		{Action: ActionTask, Code: CodeAccepted, TaskID: "chat-1", RunID: "run-1"},
		{Action: ActionTask, Code: CodeClarification, TaskID: "chat-1"},
		{Action: ActionTask, Code: CodeAccepted, TaskID: "bad id"},
	}
	for _, d := range bad {
		if ValidDecision(d) {
			t.Errorf("accepted %+v", d)
		}
	}
}
