package dispatch

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

type fakeClassifier struct {
	handle, reason, model string
	err                   error
	block                 bool
	calls                 int
	gotCandidates         []Candidate
}

func (f *fakeClassifier) Classify(ctx context.Context, text string, c []Candidate) (string, string, string, error) {
	f.calls++
	f.gotCandidates = c
	if f.block {
		<-ctx.Done()
		return "", "", "", ctx.Err()
	}
	return f.handle, f.reason, f.model, f.err
}

func team() []Candidate {
	return []Candidate{
		{"alice", "写后端接口", RoleWorker},
		{"bob", "写前端页面", RoleWorker},
		{"carol", "审查代码", RoleReviewer},
		{"dave", "写文档", RoleWorker},
	}
}

func valid(t *testing.T, a task.Assignment) {
	t.Helper()
	a.TaskID, a.Attempt, a.DecidedAt = "t-1", 1, time.Now()
	if err := a.Validate(); err != nil {
		t.Fatalf("assignment does not validate: %v (%+v)", err, a)
	}
}

func TestExplicit(t *testing.T) {
	cases := []struct {
		name     string
		in       Input
		assignee string
		code     string // clarification code, empty for success
	}{
		{"param", Input{Text: "修一下登录", Explicit: "bob"}, "bob", ""},
		{"prefix", Input{Text: "@bob 修一下登录"}, "bob", ""},
		{"prefix after space and punctuation", Input{Text: "  @bob, 修一下登录"}, "bob", ""},
		{"trailing dot", Input{Text: "@bob. 修一下登录"}, "bob", ""},
		{"param beats prefix", Input{Text: "@alice 修一下登录", Explicit: "bob"}, "bob", ""},
		{"unknown param", Input{Text: "x", Explicit: "zed"}, "", CodeExplicitUnknown},
		{"unknown prefix", Input{Text: "@zed 修一下"}, "", CodeExplicitUnknown},
		{"dotted name is nobody", Input{Text: "@bob.smith 修一下"}, "", CodeExplicitUnknown},
		{"wrong case", Input{Text: "@Bob 修一下"}, "", CodeExplicitUnknown},
		{"excluded", Input{Text: "@bob 修一下", Excluded: []string{"bob"}}, "", CodeExplicitExcluded},
		{"not a worker", Input{Text: "@carol 修一下"}, "", CodeExplicitNotWorker},
		{"excluded reviewer reports excluded", Input{Text: "@carol 修一下", Excluded: []string{"carol"}}, "", CodeExplicitExcluded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			in.Candidates = team()
			in.Rules = []Rule{{"alice", []string{"登录"}}}
			in.DefaultHandle = "dave"
			cl := &fakeClassifier{handle: "alice", model: "m"}
			a, err := New(cl, nil).Decide(context.Background(), in)
			if cl.calls != 0 {
				t.Fatal("classifier must not run after an explicit handle")
			}
			if c.code != "" {
				var ce *ClarifyError
				if !errors.Is(err, ErrNeedsClarification) || !errors.As(err, &ce) || ce.Code != c.code {
					t.Fatalf("err = %v, want clarification %s", err, c.code)
				}
				return
			}
			if err != nil || a.Assignee != c.assignee || a.Basis != task.BasisExplicit || a.Model != "" {
				t.Fatalf("got %+v, %v", a, err)
			}
			valid(t, a)
		})
	}
}

func TestNoAndSingleCandidate(t *testing.T) {
	d := New(&fakeClassifier{}, nil)
	for name, in := range map[string]Input{
		"empty":        {Text: "x"},
		"only review":  {Text: "x", Candidates: []Candidate{{"carol", "r", RoleReviewer}}},
		"all excluded": {Text: "x", Candidates: team(), Excluded: []string{"alice", "bob", "dave"}},
	} {
		if _, err := d.Decide(context.Background(), in); !errors.Is(err, ErrNoCandidate) {
			t.Fatalf("%s: err = %v, want ErrNoCandidate", name, err)
		}
	}
	cl := &fakeClassifier{}
	a, err := New(cl, nil).Decide(context.Background(), Input{Text: "x", Candidates: team(), Excluded: []string{"alice", "dave"}, Rules: []Rule{{"bob", []string{"never"}}}})
	if err != nil || a.Assignee != "bob" || a.Basis != task.BasisRule || a.Reason != "唯一可选" || cl.calls != 0 {
		t.Fatalf("got %+v, %v, calls %d", a, err, cl.calls)
	}
	if !reflect.DeepEqual(a.Candidates, []string{"bob"}) || !reflect.DeepEqual(a.Excluded, []string{"alice", "dave"}) {
		t.Fatalf("candidates/excluded = %v / %v", a.Candidates, a.Excluded)
	}
	valid(t, a)
}

func TestRules(t *testing.T) {
	rules := []Rule{
		{"zed", []string{"接口"}}, // not in the roster: skipped
		{"bob", []string{"页面", "CSS"}},
		{"alice", []string{"接口", "api"}},
		{"dave", []string{"  ", ""}}, // blank keywords never match
	}
	cases := []struct {
		text, want string
	}{
		{"做一个页面和接口", "bob"},                // order, not position in text
		{"调整 css 样式", "bob"},               // case-insensitive, rule keyword upper
		{"Add an API for orders", "alice"}, // case-insensitive, text upper
	}
	for _, c := range cases {
		cl := &fakeClassifier{}
		a, err := New(cl, nil).Decide(context.Background(), Input{Text: c.text, Candidates: team(), Rules: rules})
		if err != nil || a.Assignee != c.want || a.Basis != task.BasisRule || a.Model != "" || cl.calls != 0 {
			t.Fatalf("%q: got %+v, %v, calls %d", c.text, a, err, cl.calls)
		}
		valid(t, a)
	}
	// An excluded rule target is skipped and the next rule can still hit.
	a, err := New(nil, nil).Decide(context.Background(), Input{Text: "页面 接口", Candidates: team(), Rules: rules, Excluded: []string{"bob"}})
	if err != nil || a.Assignee != "alice" || a.Basis != task.BasisRule {
		t.Fatalf("got %+v, %v", a, err)
	}
	// Excluded handles are listed but never offered.
	if !reflect.DeepEqual(a.Candidates, []string{"alice", "dave"}) || !reflect.DeepEqual(a.Excluded, []string{"bob"}) {
		t.Fatalf("candidates/excluded = %v / %v", a.Candidates, a.Excluded)
	}
}

func TestClassifier(t *testing.T) {
	in := Input{Text: "没有命中任何规则的需求", Candidates: team(), DefaultHandle: "dave", Excluded: []string{"alice"}}
	cl := &fakeClassifier{handle: "bob", reason: "前端相关", model: "m-1"}
	a, err := New(cl, nil).Decide(context.Background(), in)
	if err != nil || a.Assignee != "bob" || a.Basis != task.BasisLLM || a.Model != "m-1" || a.Reason != "前端相关" {
		t.Fatalf("got %+v, %v", a, err)
	}
	valid(t, a)
	// Only eligible workers are offered: no excluded alice, no reviewer carol.
	var offered []string
	for _, c := range cl.gotCandidates {
		offered = append(offered, c.Handle)
	}
	if !reflect.DeepEqual(offered, []string{"bob", "dave"}) {
		t.Fatalf("classifier saw %v", offered)
	}
}

func TestClassifierFailuresFallBack(t *testing.T) {
	cases := map[string]*fakeClassifier{
		"out of range": {handle: "zed", model: "m"},
		"reviewer":     {handle: "carol", model: "m"},
		"excluded":     {handle: "alice", model: "m"},
		"error":        {err: errors.New("boom")},
		"timeout":      {err: context.DeadlineExceeded},
		"no model":     {handle: "bob"},
		"huge model":   {handle: "bob", model: strings.Repeat("m", task.MaxModelBytes+1)},
	}
	for name, cl := range cases {
		t.Run(name, func(t *testing.T) {
			in := Input{Text: "无规则", Candidates: team(), Excluded: []string{"alice"}, DefaultHandle: "dave"}
			a, err := New(cl, nil).Decide(context.Background(), in)
			if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback || a.Model != "" || cl.calls != 1 {
				t.Fatalf("got %+v, %v", a, err)
			}
			valid(t, a)
			in.DefaultHandle = ""
			if _, err = New(cl, nil).Decide(context.Background(), in); !errors.Is(err, ErrNeedsClarification) {
				t.Fatalf("no default: err = %v", err)
			}
		})
	}
}

func TestClassifierDeadline(t *testing.T) {
	// A classifier that honours a context deadline falls back like any failure.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	cl := &fakeClassifier{block: true}
	// The caller's own deadline expiring is the caller giving up, not a
	// classifier failure.
	if _, err := New(cl, nil).Decide(ctx, Input{Text: "x", Candidates: team(), DefaultHandle: "dave"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the caller's deadline", err)
	}
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cl := &fakeClassifier{}
	if _, err := New(cl, nil).Decide(ctx, Input{Text: "x", Candidates: team()}); !errors.Is(err, context.Canceled) || cl.calls != 0 {
		t.Fatalf("err = %v, calls %d", err, cl.calls)
	}
}

func TestFallbackWithoutClassifier(t *testing.T) {
	in := Input{Text: "无规则", Candidates: team(), DefaultHandle: "dave"}
	a, err := New(nil, nil).Decide(context.Background(), in)
	if err != nil || a.Assignee != "dave" || a.Basis != task.BasisFallback {
		t.Fatalf("got %+v, %v", a, err)
	}
	valid(t, a)
	for name, def := range map[string]string{"unset": "", "excluded": "bob", "reviewer": "carol", "unknown": "zed"} {
		in := in
		in.DefaultHandle = def
		in.Excluded = []string{"bob"}
		var ce *ClarifyError
		if _, err := New(nil, nil).Decide(context.Background(), in); !errors.As(err, &ce) || ce.Code != CodeNoUsableDefault {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestReasonTruncatedOnRuneBoundary(t *testing.T) {
	for _, reason := range []string{
		strings.Repeat("好", 400), // 1200 bytes, every cut point inside a rune except multiples of 3
		"a" + strings.Repeat("好", 400),
		"aa" + strings.Repeat("好", 400),
		strings.Repeat("a", 2000),
	} {
		cl := &fakeClassifier{handle: "bob", reason: reason, model: "m"}
		a, err := New(cl, nil).Decide(context.Background(), Input{Text: "x", Candidates: team()})
		if err != nil || a.Basis != task.BasisLLM {
			t.Fatalf("got %+v, %v", a, err)
		}
		if len(a.Reason) > task.MaxReasonBytes || len(a.Reason) < task.MaxReasonBytes-3 || !utf8.ValidString(a.Reason) {
			t.Fatalf("reason: %d bytes, valid utf8 %v", len(a.Reason), utf8.ValidString(a.Reason))
		}
		if !strings.HasPrefix(reason, a.Reason) {
			t.Fatal("reason is not a prefix of the original")
		}
		valid(t, a)
	}
	for in, want := range map[string]string{"": "模型选择", " \n\t": "模型选择", "a\x00b\nc\xffd": "a b cd"} {
		cl := &fakeClassifier{handle: "bob", reason: in, model: "m"}
		a, _ := New(cl, nil).Decide(context.Background(), Input{Text: "x", Candidates: team()})
		if a.Reason != want {
			t.Fatalf("reason %q -> %q, want %q", in, a.Reason, want)
		}
		valid(t, a)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("a好b", 2); got != "a" {
		t.Fatalf("got %q", got)
	}
	if got := truncate("好", 0); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := truncate("abc", 3); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestExclusionList(t *testing.T) {
	in := Input{Text: "x", Candidates: team(), Excluded: []string{"alice", "alice", "bob"}, DefaultHandle: "alice"}
	cl := &fakeClassifier{handle: "dave", model: "m"}
	a, err := New(cl, nil).Decide(context.Background(), in)
	if err != nil || a.Assignee != "dave" || !reflect.DeepEqual(a.Excluded, []string{"alice", "bob"}) || !reflect.DeepEqual(a.Candidates, []string{"dave"}) {
		t.Fatalf("got %+v, %v", a, err)
	}
	valid(t, a)
}

func TestInvalidInput(t *testing.T) {
	many := make([]Candidate, task.MaxHandles+1)
	for i := range many {
		many[i] = Candidate{Handle: "w" + strings.Repeat("x", i), Role: RoleWorker}
	}
	cases := map[string]Input{
		"blank text":      {Text: " \n", Candidates: team()},
		"bad utf8":        {Text: "a\xff", Candidates: team()},
		"bad handle":      {Text: "x", Candidates: []Candidate{{"a b", "", RoleWorker}}},
		"duplicate":       {Text: "x", Candidates: append(team(), team()[0])},
		"bad role":        {Text: "x", Candidates: []Candidate{{"alice", "", "boss"}}},
		"bad excluded":    {Text: "x", Candidates: team(), Excluded: []string{"a b"}},
		"too many to log": {Text: "x", Candidates: many, DefaultHandle: "w"},
	}
	for name, in := range cases {
		cl := &fakeClassifier{handle: "alice", model: "m"}
		if _, err := New(cl, nil).Decide(context.Background(), in); !errors.Is(err, control.ErrInvalid) || cl.calls != 0 {
			t.Fatalf("%s: err = %v, calls %d, want ErrInvalid before any classifier call", name, err, cl.calls)
		}
	}
}

func TestLogsOnlyBasisAndCode(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	secret := "SECRET-USER-TEXT"
	cl := &fakeClassifier{handle: "bob", reason: "SECRET-MODEL-OUTPUT", model: "m"}
	d := New(cl, log)
	if _, err := d.Decide(context.Background(), Input{Text: secret, Candidates: team()}); err != nil {
		t.Fatal(err)
	}
	cl.handle = "zed"
	if _, err := d.Decide(context.Background(), Input{Text: secret, Candidates: team(), DefaultHandle: "dave"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Decide(context.Background(), Input{Text: "@zed " + secret, Candidates: team()}); err == nil {
		t.Fatal("want clarification")
	}
	out := buf.String()
	for _, banned := range []string{"SECRET", "zed", "bob"} {
		if strings.Contains(out, banned) {
			t.Fatalf("log leaks %q:\n%s", banned, out)
		}
	}
	for _, want := range []string{"basis=llm", "basis=fallback", "code=classifier_out_of_range", "code=explicit_unknown"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
}
