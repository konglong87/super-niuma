package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
)

// teamDTOFixturePath is the sample the web client tests read. It lives next to
// the client so a change on either side shows up in review.
const teamDTOFixturePath = "../web/src/v2/super/team/__fixtures__/team-dto.json"

var rfc3339Text = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$`)

// teamDTOSample runs the real platform and returns one JSON sample of every
// type that crosses into the webview, plus the values that vary from run to run.
func teamDTOSample(t *testing.T) (sample map[string]any, random []string) {
	t.Helper()
	f := newTeamFixture(t, true)
	ctx := context.Background()
	f.bot(t, "coder")
	f.bot(t, "writer")
	f.bot(t, "tester") // holds no task: its current is null
	pause := func() { time.Sleep(3 * time.Millisecond) }

	f.task(t, "t-blocked", "migrate the database", "writer", task.Blocked)
	pause()
	f.task(t, "t-1", "fix the login bug", "coder", task.Running)
	pause()
	long := strings.Repeat("界", 2000) // 6000 bytes, cut to 2 KiB
	f.task(t, "t-long", long, "writer", task.Routed)
	pause()
	f.task(t, "t-clarify", "tidy up", "", task.Recorded)
	if err := f.store.UpdateInput(ctx, f.p.Scope, taskflow.Input{TaskID: "t-clarify", Text: "tidy up", Clarify: true}); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(f.root, "artifact-work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "out.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	receipt := execution.WriteReceipt{Path: "out.txt", SHA256: hex.EncodeToString(sum[:]), Bytes: 5, AttemptID: "exec-1"}
	if _, err := f.team.Artifacts.Register(ctx, artifact.RegisterInput{Scope: f.p.Scope, TaskID: "t-1", Attempt: 1, Producer: "coder", WorkRoot: work, Receipt: receipt}); err != nil {
		t.Fatal(err)
	}
	h, err := f.team.Handoffs.Propose(ctx, f.p, handoff.Proposal{ParentTask: "t-1", From: "coder", To: "writer", Text: "please document", Refs: []string{}, Seq: 1})
	if err != nil {
		t.Fatal(err)
	}
	pause()
	f.task(t, h.ChildTask, "child request", "writer", task.Routed)
	if _, _, err = f.team.Memory.Propose(ctx, f.p, botmemory.ProposeInput{Layer: botmemory.LayerBot, Key: "coder", Text: "prefers small commits", TaskID: "t-1"}); err != nil {
		t.Fatal(err)
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := f.a.GetSuperTeam()
	must(err)
	tasks, err := f.a.ListSuperTasks(nil, 0)
	must(err)
	running, err := f.a.GetSuperTask("t-1")
	must(err)
	child, err := f.a.GetSuperTask(h.ChildTask)
	must(err)
	cut, err := f.a.GetSuperTask("t-long")
	must(err)
	clarify, err := f.a.GetSuperTask("t-clarify")
	must(err)
	submission, err := f.a.SubmitSuperTask("sample-key", "tidy up the readme", "", "")
	must(err)
	skill, err := f.a.CreateSuperPrompt(PromptInput{Name: "polish", Kind: "skill", Body: "Polish this carefully."})
	must(err)
	routine, err := f.a.CreateSuperPrompt(PromptInput{Name: "daily-check", Kind: "routine", BotHandle: "coder", Body: "Check the build.", Schedule: "0 9 * * *"})
	must(err)
	if skill, err = f.a.SetSuperPromptEnabled(skill.ID, skill.Version, false); err != nil {
		t.Fatal(err)
	}
	prompts, err := f.a.ListSuperPrompts()
	must(err)
	candidates, err := f.a.ListSuperMemories("")
	must(err)
	active, err := f.a.AddSuperMemory(MemoryInput{Layer: "global", Text: "answer in short sentences", Active: true})
	must(err)
	audit, err := f.a.GetSuperAudit("", 5)
	must(err)

	if running.Task.State != "running" || running.HandoffIn != nil || len(running.HandoffsOut) != 1 || len(running.Artifacts) != 1 || len(running.Events) == 0 || len(running.Assignments) == 0 {
		t.Fatalf("sample detail is not rich enough: %+v", running)
	}
	if child.HandoffIn == nil || !cut.TextTruncated || !clarify.Clarify || audit.Next == "" || len(snapshot.Bots) != 3 {
		t.Fatalf("sample is missing a variant: %+v %+v %+v %+v", child, cut, clarify, audit)
	}
	withCurrent := 0
	for _, b := range snapshot.Bots {
		if b.Current != nil {
			withCurrent++
		}
	}
	if withCurrent == 0 {
		t.Fatal("no bot with a current task in the sample")
	}
	random = []string{skill.ID, routine.ID, audit.Next}
	sample = map[string]any{
		"snapshot":       snapshot,
		"tasks":          tasks,
		"detail":         running,
		"detail_child":   child,
		"detail_cut":     cut,
		"detail_clarify": clarify,
		"submission":     submission,
		"prompts":        prompts,
		"memories":       append(candidates, active),
		"audit":          audit,
		"inputs": map[string]any{
			"bot":    BotInput{Handle: "coder", DisplayName: "Coder", Responsibility: "Fixes bugs.", ProfileID: "worker", Role: "worker"},
			"prompt": PromptInput{Name: "daily-check", Kind: "routine", BotHandle: "coder", Body: "Check the build.", Schedule: "0 9 * * *"},
			"memory": MemoryInput{Layer: "global", Key: "", Text: "answer in short sentences", Active: true},
		},
	}
	return sample, random
}

// teamDTOJSON is the sample as the page receives it, with what changes from run
// to run (times, random ids, the audit cursor) replaced by fixed values.
func teamDTOJSON(t *testing.T, sample map[string]any, random []string) []byte {
	t.Helper()
	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	for i, value := range random {
		if value == "" {
			t.Fatal("empty value to replace")
		}
		raw = bytes.ReplaceAll(raw, []byte(`"`+value+`"`), []byte(fmt.Sprintf(`"random-%d"`, i+1)))
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	var fix func(any) any
	fix = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				x[k] = fix(e)
			}
		case []any:
			for i, e := range x {
				x[i] = fix(e)
			}
		case string:
			if rfc3339Text.MatchString(x) {
				return "2026-12-01T00:00:00.000Z"
			}
		}
		return v
	}
	out, err := json.MarshalIndent(fix(decoded), "", "  ") // map keys are sorted
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

// checkSampleShape fails when a sampled object has other JSON names than the Go
// type declares, so a field added to a view cannot be left out of the sample.
func checkSampleShape(t *testing.T, path string, sample any, rt reflect.Type) {
	t.Helper()
	for rt.Kind() == reflect.Pointer {
		if sample == nil {
			return
		}
		rt = rt.Elem()
	}
	switch rt.Kind() {
	case reflect.Struct:
		object, ok := sample.(map[string]any)
		if !ok {
			t.Fatalf("%s: %T is not an object", path, sample)
		}
		var want, got []string
		for i := 0; i < rt.NumField(); i++ {
			name := strings.Split(rt.Field(i).Tag.Get("json"), ",")[0]
			want = append(want, name)
			if value, present := object[name]; present {
				checkSampleShape(t, path+"."+name, value, rt.Field(i).Type)
			}
		}
		for name := range object {
			got = append(got, name)
		}
		sort.Strings(want)
		sort.Strings(got)
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("%s: sample fields %v, Go type %s has %v", path, got, rt.Name(), want)
		}
	case reflect.Slice:
		items, ok := sample.([]any)
		if !ok {
			t.Fatalf("%s: %v is not an array", path, sample) // a Go nil slice would be null here
		}
		for i, item := range items {
			checkSampleShape(t, fmt.Sprintf("%s[%d]", path, i), item, rt.Elem())
		}
	}
}

// TestSuperTeamDTOFixture keeps web/src/v2/super/team/__fixtures__/team-dto.json
// equal to what the real platform returns. The web tests read the same file, so
// the client types cannot drift from these views unnoticed. After changing a
// view on purpose, regenerate it:
//
//	UPDATE_TEAM_FIXTURE=1 go test ./desktop-v2 -run TestSuperTeamDTOFixture
func TestSuperTeamDTOFixture(t *testing.T) {
	sample, random := teamDTOSample(t)
	data := teamDTOJSON(t, sample, random)

	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	inputs := decoded["inputs"].(map[string]any)
	for name, want := range map[string]struct {
		sample any
		typ    reflect.Type
	}{
		"snapshot":       {decoded["snapshot"], reflect.TypeOf(TeamSnapshot{})},
		"tasks":          {decoded["tasks"], reflect.TypeOf([]TaskView{})},
		"detail":         {decoded["detail"], reflect.TypeOf(TaskDetail{})},
		"detail_child":   {decoded["detail_child"], reflect.TypeOf(TaskDetail{})},
		"detail_cut":     {decoded["detail_cut"], reflect.TypeOf(TaskDetail{})},
		"detail_clarify": {decoded["detail_clarify"], reflect.TypeOf(TaskDetail{})},
		"submission":     {decoded["submission"], reflect.TypeOf(TaskSubmission{})},
		"prompts":        {decoded["prompts"], reflect.TypeOf([]PromptView{})},
		"memories":       {decoded["memories"], reflect.TypeOf([]MemoryView{})},
		"audit":          {decoded["audit"], reflect.TypeOf(AuditPageView{})},
		"input.bot":      {inputs["bot"], reflect.TypeOf(BotInput{})},
		"input.prompt":   {inputs["prompt"], reflect.TypeOf(PromptInput{})},
		"input.memory":   {inputs["memory"], reflect.TypeOf(MemoryInput{})},
	} {
		checkSampleShape(t, name, want.sample, want.typ)
	}
	// Nothing of this machine may reach a file that is committed.
	for _, local := range []string{os.TempDir(), filepath.ToSlash(os.TempDir()), "/Users/", "/home/"} {
		if strings.Contains(string(data), local) {
			t.Fatalf("sample contains the local path %q", local)
		}
	}

	if os.Getenv("UPDATE_TEAM_FIXTURE") == "1" {
		if err := os.MkdirAll(filepath.Dir(teamDTOFixturePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(teamDTOFixturePath, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	current, err := os.ReadFile(teamDTOFixturePath)
	if err != nil {
		t.Fatalf("%v; generate it with UPDATE_TEAM_FIXTURE=1", err)
	}
	if !bytes.Equal(current, data) {
		t.Fatalf("%s differs from what the platform returns; regenerate it with UPDATE_TEAM_FIXTURE=1 go test ./desktop-v2 -run TestSuperTeamDTOFixture and update the web types", teamDTOFixturePath)
	}
}
