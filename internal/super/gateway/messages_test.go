package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/konglong87/super-niuma/internal/config"
)

// openAIStream answers like an OpenAI Chat Completions stream: some text,
// then one tool call split over two chunks.
func openAIStream(t *testing.T, got *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got != nil {
			_ = json.NewDecoder(r.Body).Decode(got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{
			`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Let me "},"finish_reason":null}]}`,
			`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"look."},"finish_reason":null}]}`,
			`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
			`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":null}]}`,
			`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`,
		} {
			_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func chatRoute(name, url string) Route {
	p := config.ProviderConfig{Name: name, Type: "openai-compatible", BaseURL: url, APIKey: name + "-key", Model: name + "-model"}
	return newRoute(name, p, false)
}

const claudeRequest = `{"model":"never-stuck","max_tokens":512,"stream":true,
"system":[{"type":"text","text":"You are Claude Code."}],
"tools":[{"name":"read","description":"Read a file","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}},{"type":"web_search_20250305","name":"web_search"}],
"messages":[
 {"role":"user","content":"open a.txt"},
 {"role":"assistant","content":[{"type":"tool_use","id":"toolu_0","name":"read","input":{"path":"b.txt"}}]},
 {"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_0","content":[{"type":"text","text":"no such file"}]}]}
]}`

type sseEvent struct {
	Name string
	Data map[string]any
}

func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var out []sseEvent
	for _, chunk := range strings.Split(strings.TrimSpace(body), "\n\n") {
		var ev sseEvent
		for _, line := range strings.Split(chunk, "\n") {
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				ev.Name = name
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				if err := json.Unmarshal([]byte(data), &ev.Data); err != nil {
					t.Fatalf("bad data %q: %v", data, err)
				}
			}
		}
		if ev.Data["type"] != ev.Name {
			t.Fatalf("event %q carries type %v", ev.Name, ev.Data["type"])
		}
		out = append(out, ev)
	}
	return out
}

func TestMessagesStreamFromAnOpenAIRoute(t *testing.T) {
	var got map[string]any
	up := openAIStream(t, &got)
	p := newProxy([]Route{chatRoute("glm", up.URL)}, Settings{})
	rec := call(p, http.MethodPost, "/v1/messages?beta=true", claudeRequest, func(r *http.Request) { r.Header.Set("User-Agent", "claude-cli/2.1.0 (external, cli)") })
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("code=%d type=%q body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	events := parseSSE(t, rec.Body.String())
	var names []string
	for _, e := range events {
		names = append(names, e.Name)
	}
	want := "message_start content_block_start content_block_delta content_block_delta content_block_stop content_block_start content_block_delta content_block_stop message_delta message_stop"
	if strings.Join(names, " ") != want {
		t.Fatalf("events = %v", names)
	}
	if model := events[0].Data["message"].(map[string]any)["model"]; model != "never-stuck" {
		t.Fatalf("message_start model = %v", model)
	}
	tool := events[5].Data["content_block"].(map[string]any)
	if tool["type"] != "tool_use" || tool["id"] != "call_1" || tool["name"] != "read" || events[5].Data["index"] != float64(1) {
		t.Fatalf("tool block = %+v", events[5].Data)
	}
	if delta := events[6].Data["delta"].(map[string]any); delta["type"] != "input_json_delta" || delta["partial_json"] != `{"path":"a.txt"}` {
		t.Fatalf("tool input = %+v", delta)
	}
	final := events[8].Data
	if final["delta"].(map[string]any)["stop_reason"] != "tool_use" || final["usage"].(map[string]any)["output_tokens"] != float64(7) {
		t.Fatalf("message_delta = %+v", final)
	}

	// What the OpenAI route received.
	if got["model"] != "glm-model" {
		t.Fatalf("upstream model = %v", got["model"])
	}
	raw, _ := json.Marshal(got)
	for _, want := range []string{`"You are Claude Code."`, `"name":"read"`, `"tool_call_id":"toolu_0"`, `"no such file"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("upstream request lacks %s: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), "web_search") {
		t.Errorf("server tools must not reach an OpenAI route: %s", raw)
	}
	decisions, _, _ := p.Recent()
	if decisions[0].Route != "glm" || decisions[0].Agent != "claude-cli/2.1.0" || decisions[0].Path != "/v1/messages" {
		t.Fatalf("decision = %+v", decisions[0])
	}
}

func TestMessagesFallBackBeforeAnswering(t *testing.T) {
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
	}))
	defer denied.Close()
	up := openAIStream(t, nil)
	p := newProxy([]Route{chatRoute("denied", denied.URL), chatRoute("good", up.URL)}, Settings{})
	rec := call(p, http.MethodPost, "/v1/messages", claudeRequest)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "message_stop") {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	decisions, _, _ := p.Recent()
	if decisions[0].Route != "good" || len(decisions[0].Attempts) != 2 || !strings.HasPrefix(decisions[0].Attempts[0].Reason, "upstream:") {
		t.Fatalf("decision = %+v", decisions[0])
	}
}

func TestMessagesWithoutStreamingReturnAMessage(t *testing.T) {
	up := openAIStream(t, nil)
	p := newProxy([]Route{chatRoute("glm", up.URL)}, Settings{})
	rec := call(p, http.MethodPost, "/v1/messages", strings.Replace(claudeRequest, `"stream":true`, `"stream":false`, 1))
	var msg map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &msg); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	content := msg["content"].([]any)
	if msg["type"] != "message" || msg["stop_reason"] != "tool_use" || len(content) != 2 || content[0].(map[string]any)["text"] != "Let me look." {
		t.Fatalf("message = %+v", msg)
	}
}

func TestMessagesPassThroughToAnthropicRoutes(t *testing.T) {
	var got map[string]any
	var headers http.Header
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		headers = r.Header.Clone()
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer native.Close()
	route := newRoute("claude", config.ProviderConfig{Type: "anthropic", BaseURL: native.URL, APIKey: "sk-ant", Model: "claude-x"}, false)
	if route.Protocol != ProtocolAnthropic {
		t.Fatalf("protocol = %q", route.Protocol)
	}
	p := newProxy([]Route{route}, Settings{})
	body := `{"model":"claude","max_tokens":10,"stream":true,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"from an OpenAI route","signature":""},{"type":"thinking","thinking":"kept","signature":"sig"},{"type":"text","text":"hi"}]}]}`
	rec := call(p, http.MethodPost, "/v1/messages", body, func(r *http.Request) {
		r.Header.Set("anthropic-version", "2023-06-01")
		r.Header.Set("anthropic-beta", "some-future-beta-2027")
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "message_stop") {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if headers.Get("x-api-key") != "sk-ant" || headers.Get("anthropic-beta") != "some-future-beta-2027" || headers.Get("anthropic-version") != "2023-06-01" || headers.Get("Authorization") != "" {
		t.Fatalf("headers = %v", headers)
	}
	raw, _ := json.Marshal(got)
	if got["model"] != "claude-x" || strings.Contains(string(raw), "from an OpenAI route") || !strings.Contains(string(raw), `"kept"`) {
		t.Fatalf("forwarded = %s", raw)
	}
}

func TestCountTokensAndModelsForAnthropicCallers(t *testing.T) {
	p := newProxy([]Route{{Name: "glm", Model: "glm-5"}}, Settings{})
	rec := call(p, http.MethodPost, "/v1/messages/count_tokens", `{"model":"x","messages":[{"role":"user","content":[{"type":"text","text":"`+strings.Repeat("a", 400)+`"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+strings.Repeat("Q", 4000)+`"}}]}]}`)
	var counted map[string]int
	if err := json.Unmarshal(rec.Body.Bytes(), &counted); err != nil || counted["input_tokens"] < 90 || counted["input_tokens"] > 130 {
		t.Fatalf("count = %s", rec.Body)
	}
	rec = call(p, http.MethodGet, "/v1/models", "")
	for _, want := range []string{`"type":"model"`, `"display_name":"永不卡住"`, `"has_more":false`, `"first_id":"never-stuck"`, `"object":"list"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("models lack %s: %s", want, rec.Body)
		}
	}
	if rec := call(p, http.MethodPost, "/v1/messages", `{"model":"nope","messages":[]}`); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"type":"error"`) {
		t.Fatalf("unknown model = %d %s", rec.Code, rec.Body)
	}
}
