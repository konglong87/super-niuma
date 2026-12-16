package gateway

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageTapReadsEveryProtocol(t *testing.T) {
	cases := map[string]struct {
		sse     bool
		body    string
		in, out int
	}{
		"chat json":       {false, `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":4}}`, 11, 4},
		"chat stream":     {true, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":3}}\n\ndata: [DONE]\n\n", 9, 3},
		"responses":       {true, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":20,\"output_tokens\":6}}}\n\n", 20, 6},
		"anthropic":       {true, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":30,\"output_tokens\":1}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":12}}\n\n", 30, 12},
		"no usage at all": {false, `{"error":"x"}`, 0, 0},
	}
	for name, c := range cases {
		tap := &usageTap{sse: c.sse}
		// Feed in small pieces: lines arrive split across reads.
		for i := 0; i < len(c.body); i += 7 {
			tap.feed([]byte(c.body[i:min(i+7, len(c.body))]))
		}
		if in, out := tap.finish(); in != c.in || out != c.out {
			t.Errorf("%s: got %d/%d want %d/%d", name, in, out, c.in, c.out)
		}
	}
}

func TestDecisionsCarryTokensReroutesAndReachTheRecorder(t *testing.T) {
	limited := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "slow", http.StatusTooManyRequests) })
	good := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
	})
	resp := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {})
	p := newProxy([]Route{route("resp", resp, ProtocolResponses), route("limited", limited, ProtocolChat), route("good", good, ProtocolChat)}, Settings{})
	var recorded []Decision
	p.OnRecord = func(d Decision) { recorded = append(recorded, d) }
	call(p, http.MethodPost, "/v1/chat/completions", `{"model":"never-stuck"}`)
	if len(recorded) != 1 {
		t.Fatalf("recorded %d", len(recorded))
	}
	d := recorded[0]
	if !d.Rerouted || d.InputTokens != 5 || d.OutputTokens != 2 || d.Route != "good" {
		t.Fatalf("decision = %+v", d)
	}
	// A route skipped only for speaking another protocol is not a reroute.
	p2 := newProxy([]Route{route("resp", resp, ProtocolResponses), route("good", good, ProtocolChat)}, Settings{})
	p2.OnRecord = func(d Decision) { recorded = append(recorded, d) }
	call(p2, http.MethodPost, "/v1/chat/completions", `{"model":"never-stuck"}`)
	if recorded[1].Rerouted {
		t.Fatalf("protocol skip counted as a reroute: %+v", recorded[1])
	}
}

func TestStoreKeepsDaysAndDropsOldFiles(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: dir}
	old := filepath.Join(dir, "requests-2000-01-01.jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.Local)
	yesterday := now.Add(-24 * time.Hour)
	for _, d := range []Decision{{At: yesterday, Model: "a", Status: 200}, {At: now.Add(-time.Hour), Model: "b", Status: 200}, {At: now, Model: "c", Status: 500}} {
		if err := s.Append(d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("files older than the kept days must be removed")
	}
	info, err := os.Stat(dayFile(dir, now))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("day file mode = %v, %v", info, err)
	}
	all, err := s.Since(yesterday.Add(-time.Minute), now)
	if err != nil || len(all) != 3 || all[0].Model != "c" || all[2].Model != "a" {
		t.Fatalf("all = %+v, %v", all, err)
	}
	today, _ := s.Since(time.Date(2026, 12, 16, 0, 0, 0, 0, time.Local), now)
	if len(today) != 2 {
		t.Fatalf("today = %+v", today)
	}
}

func TestSummarize(t *testing.T) {
	decisions := []Decision{
		{Agent: "claude-cli/2.1", Route: "good", Status: 200, MS: 100, InputTokens: 10, OutputTokens: 5, Rerouted: true,
			Attempts: []Attempt{{Route: "limited", Status: 429, Reason: "upstream 429"}, {Route: "good", Status: 200, Reason: "answered"}}},
		{Agent: "claude-cli/2.1", Route: "good", Status: 200, MS: 300, InputTokens: 1, OutputTokens: 1,
			Attempts: []Attempt{{Route: "resp", Reason: "skipped: speaks openai-responses"}, {Route: "good", Status: 200, Reason: "answered"}}},
		{Agent: "codex", Status: 502, MS: 200, Attempts: []Attempt{{Route: "limited", Reason: "skipped: cooling down for 30s"}}},
	}
	got := Summarize(decisions)
	if got.Requests != 3 || got.Rerouted != 1 || got.Failed != 1 || got.InputTokens != 11 || got.OutputTokens != 6 || got.AverageMS != 200 {
		t.Fatalf("totals = %+v", got)
	}
	if got.Agents[0].Agent != "claude-cli/2.1" || got.Agents[0].Requests != 2 || got.Agents[1].Failed != 1 {
		t.Fatalf("agents = %+v", got.Agents)
	}
	var names []string
	for _, r := range got.Routes {
		names = append(names, r.Route)
	}
	if strings.Join(names, ",") != "good,limited" || got.Routes[0].Answered != 2 || got.Routes[1].Failed != 2 {
		t.Fatalf("routes = %+v", got.Routes)
	}
}

func TestBucketsKeepEmptySlicesAndCountTokens(t *testing.T) {
	start := time.Date(2026, 12, 16, 0, 0, 0, 0, time.Local)
	decisions := []Decision{
		{At: start.Add(30 * time.Minute), Status: 200, InputTokens: 10, OutputTokens: 2},
		{At: start.Add(2*time.Hour + time.Minute), Status: 502},
		{At: start.Add(2*time.Hour + 5*time.Minute), Status: 200, InputTokens: 5, OutputTokens: 1},
		{At: start.Add(-time.Minute), Status: 200, InputTokens: 99},
	}
	got := Buckets(decisions, start, start.Add(3*time.Hour), time.Hour)
	if len(got) != 3 || got[0].Requests != 1 || got[0].InputTokens != 10 || got[1].Requests != 0 || got[2].Requests != 2 || got[2].Failed != 1 || got[2].InputTokens != 5 {
		t.Fatalf("hourly = %+v", got)
	}
	days := Buckets(decisions, start.AddDate(0, 0, -6), start.AddDate(0, 0, 1), 24*time.Hour)
	if len(days) != 7 || days[6].Requests != 3 || days[5].InputTokens != 99 || !days[6].Start.Equal(start) {
		t.Fatalf("daily = %+v", days)
	}
}

func TestOpenRouterQuota(t *testing.T) {
	var auth string
	or := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/key" {
			t.Errorf("path = %s", r.URL.Path)
		}
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"data":{"label":"sk-or-v1-abc...","usage":0.25,"limit":null,"limit_remaining":null,"is_free_tier":true,"free_model_daily_requests":{"used":9,"limit":50,"remaining":41}}}`)
	})
	openrouter := route("openrouter", or, ProtocolChat)
	openrouter.BaseURL = or.URL
	// Quotas only asks OpenRouter's host; point the test route there by name.
	q := openRouterQuota(t.Context(), http.DefaultClient, openrouter)
	if q.Error != "" || auth != "Bearer openrouter-key" || q.FreeTier == nil || !*q.FreeTier || q.FreeDailyLimit != 50 || q.FreeUsed == nil || *q.FreeUsed != 9 || q.Usage == nil || *q.Usage != 0.25 || q.Limit != nil {
		t.Fatalf("quota = %+v auth=%q", q, auth)
	}
	routes := []Route{{Name: "a", BaseURL: "https://openrouter.ai/api/v1", apiKey: "k"}, {Name: "b", BaseURL: "https://openrouter.ai/api/v1", apiKey: "k"}, {Name: "c", BaseURL: "https://other.example/v1", apiKey: "x"}}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
	})}
	got := Quotas(t.Context(), client, routes, []Decision{{Route: "a", Status: 200}, {Route: "a", Status: 200}, {Route: "a", Status: 500}})
	if len(got) != 1 || got[0].Route != "a" || got[0].UsedToday != 2 || got[0].Error != "OpenRouter answered 401" {
		t.Fatalf("quotas = %+v", got)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
