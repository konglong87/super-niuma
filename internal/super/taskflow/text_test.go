package taskflow

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
)

func TestClipKeepsRunesWholeAndWithinLimit(t *testing.T) {
	s := strings.Repeat("é", 100) // 200 bytes
	for _, max := range []int{15, 16, 17, 50, 199} {
		got := clip(s, max)
		if len(got) > max || !utf8.ValidString(got) || !strings.HasSuffix(got, "[truncated]") {
			t.Fatalf("max %d: %d bytes %q", max, len(got), got)
		}
	}
	if clip(s, 200) != s || clip("short", 100) != "short" {
		t.Fatal("clipped text that fits")
	}
}

func job(id, text string, deps ...string) control.Job {
	return control.Job{Spec: control.Node{ID: id, DependsOn: deps}, Status: control.JobSucceeded, Result: execution.Result{Text: text}}
}

func TestWorkerResultTakesFinalNodesInIDOrder(t *testing.T) {
	r := control.Run{Jobs: []control.Job{job("z-report", "Z"), job("a-plan", "PLAN"), job("b-code", "CODE", "a-plan"), job("a-docs", "DOCS", "a-plan")}}
	// a-plan feeds others; b-code, a-docs and z-report end the graph.
	want := "## a-docs\nDOCS\n\n## b-code\nCODE\n\n## z-report\nZ"
	if got := workerResult(r); got != want {
		t.Fatalf("got %q", got)
	}
	single := control.Run{Jobs: []control.Job{job("plan", "PLAN"), job("code", "ALL DONE", "plan")}}
	if got := workerResult(single); got != "ALL DONE" {
		t.Fatalf("got %q", got)
	}
	big := control.Run{Jobs: []control.Job{job("only", strings.Repeat("x", 3*MaxResultBytes))}}
	if got := workerResult(big); len(got) != MaxResultBytes || !strings.HasSuffix(got, "[truncated]") {
		t.Fatalf("not clipped: %d", len(got))
	}
	failedSink := control.Run{Jobs: []control.Job{{Spec: control.Node{ID: "x"}, Status: control.JobFailed, Result: execution.Result{Text: "never"}}}}
	if got := workerResult(failedSink); got != "" {
		t.Fatalf("took the text of a failed node: %q", got)
	}
}

func TestVerdictNeedsExactlyOneFinalNode(t *testing.T) {
	two := control.Run{Jobs: []control.Job{job("a", approveText), job("b", approveText)}}
	if _, ok := verdictText(two); ok {
		t.Fatal("two final nodes are not a verdict")
	}
	if text, ok := verdictText(control.Run{Jobs: []control.Job{job("a", approveText)}}); !ok || text != approveText {
		t.Fatal("single node")
	}
}

const approveText = `{"decision":"approve","findings":[]}`

func TestParseVerdict(t *testing.T) {
	good := map[string]Verdict{
		approveText:                              {Approve: true},
		`  {"decision":"approve"}` + "\n":        {Approve: true},
		`{"decision":"approve","findings":null}`: {Approve: true},
		`{"decision":"request_changes","findings":[{"summary":" fix the loop "},{"summary":"add a test"}]}`: {Findings: []Finding{{"fix the loop"}, {"add a test"}}},
	}
	for in, want := range good {
		got, err := parseVerdict(in)
		if err != nil || got.Approve != want.Approve || len(got.Findings) != len(want.Findings) {
			t.Fatalf("%q: %+v %v", in, got, err)
		}
		for i := range want.Findings {
			if got.Findings[i] != want.Findings[i] {
				t.Fatalf("%q: %+v", in, got)
			}
		}
	}
	bad := []string{
		"", "approve", "null", "[]", `{}`, `{"decision":""}`, `{"decision":"APPROVE"}`, `{"decision":1}`,
		`{"decision":"approve"} extra`, `{"decision":"approve"}{"decision":"approve"}`,
		`{"decision":"approve","reason":"why"}`,
		`{"decision":"request_changes"}`,
		`{"decision":"request_changes","findings":[{"summary":""}]}`,
		`{"decision":"request_changes","findings":[{"summary":"  "}]}`,
		`{"decision":"request_changes","findings":[{}]}`,
		`{"decision":"request_changes","findings":[{"summary":"a","severity":"high"}]}`,
		`{"decision":"request_changes","findings":["a"]}`,
		`{"decision":"request_changes","findings":[{"summary":"a\u0000b"}]}`,
		`{"decision":"request_changes","findings":[{"summary":"` + strings.Repeat("a", MaxFindingBytes+1) + `"}]}`,
		`{"decision":"request_changes","findings":[` + strings.Repeat(`{"summary":"a"},`, MaxFindings) + `{"summary":"a"}]}`,
	}
	for _, in := range bad {
		if _, err := parseVerdict(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	atLimit := `{"decision":"request_changes","findings":[{"summary":"` + strings.Repeat("a", MaxFindingBytes) + `"}` + strings.Repeat(`,{"summary":"a"}`, MaxFindings-1) + `]}`
	if v, err := parseVerdict(atLimit); err != nil || len(v.Findings) != MaxFindings {
		t.Fatalf("limits are inclusive: %v", err)
	}
}

func TestTitleOf(t *testing.T) {
	if got := titleOf("\n  \n  first line  \nsecond"); got != "first line" {
		t.Fatal(got)
	}
	if got := titleOf(strings.Repeat("é", 200)); len(got) > 256 || !utf8.ValidString(got) || got == "" {
		t.Fatalf("%d", len(got))
	}
	if titleOf(" \n ") != "" {
		t.Fatal("blank text has a title")
	}
}

func TestObjectivesStayInsideTheRunLimit(t *testing.T) {
	text := strings.Repeat("t", MaxTextBytes)
	var findings []Finding
	for i := 0; i < MaxFindings; i++ {
		findings = append(findings, Finding{strings.Repeat("f", MaxFindingBytes)})
	}
	if n := len(workerObjective(text, findings, refSet{}, "")); n > control.MaxObjectiveBytes {
		t.Fatalf("worker objective %d bytes", n)
	}
	if n := len(reviewObjective(text, strings.Repeat("r", MaxResultBytes), refSet{})); n > control.MaxObjectiveBytes {
		t.Fatalf("review objective %d bytes", n)
	}
}
