package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/konglong87/super-niuma/internal/anthropic"
	"github.com/konglong87/super-niuma/internal/config"
)

// Anthropic Messages callers (Claude Code) reach every route kind: native
// Anthropic routes get the request as it is; OpenAI-compatible routes go
// through the same converter the agent uses, and the answer is written back
// as an Anthropic message or event stream.

const defaultAnthropicVersion = "2023-06-01"

type inboundMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type inboundMessages struct {
	Model     string                    `json:"model"`
	MaxTokens int                       `json:"max_tokens"`
	System    json.RawMessage           `json:"system"`
	Messages  []inboundMessage          `json:"messages"`
	Tools     []json.RawMessage         `json:"tools"`
	Thinking  *anthropic.ThinkingConfig `json:"thinking"`
	Stream    bool                      `json:"stream"`
}

type inboundToolResult struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Content json.RawMessage `json:"content"`
}

// toInternal turns a Messages request into the agent's request type. Fields
// the converter has no use for (tool_choice, temperature, stop sequences,
// metadata) are dropped; images inside tool results keep only their text.
func toInternal(in inboundMessages, model string) (anthropic.MessagesRequest, error) {
	req := anthropic.MessagesRequest{Model: model, MaxTokens: in.MaxTokens, Thinking: in.Thinking, Stream: true}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 4096
	}
	if len(in.System) > 0 && string(in.System) != "null" {
		var text string
		if err := json.Unmarshal(in.System, &text); err == nil {
			req.System = text
		} else if err := json.Unmarshal(in.System, &req.SystemBlocks); err != nil {
			return req, fmt.Errorf("system must be a string or a list of text blocks")
		}
	}
	for _, m := range in.Messages {
		param := anthropic.MessageParam{Role: m.Role}
		var text string
		if err := json.Unmarshal(m.Content, &text); err == nil {
			param.Content = []anthropic.ContentBlock{{Type: "text", Text: text}}
		} else {
			var raw []json.RawMessage
			if err := json.Unmarshal(m.Content, &raw); err != nil {
				return req, fmt.Errorf("message content must be a string or a list of blocks")
			}
			for _, item := range raw {
				var block anthropic.ContentBlock
				if err := json.Unmarshal(item, &block); err != nil {
					// tool_result content may be a list; read it on its own.
					var tr inboundToolResult
					if json.Unmarshal(item, &tr) != nil || tr.Type != "tool_result" {
						return req, fmt.Errorf("unreadable content block")
					}
					_ = json.Unmarshal(item, &struct {
						ToolUseID *string `json:"tool_use_id"`
						IsError   *bool   `json:"is_error"`
					}{&block.ToolUseID, &block.IsError})
					block.Type = "tool_result"
					block.Content = toolResultText(tr.Content)
				}
				param.Content = append(param.Content, block)
			}
		}
		req.Messages = append(req.Messages, param)
	}
	for _, raw := range in.Tools {
		var tool struct {
			Type string `json:"type"`
			anthropic.ToolDefinition
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			return req, fmt.Errorf("unreadable tool definition")
		}
		// Server tools (web search and the like) only exist on Anthropic's API.
		if tool.Type != "" && tool.Type != "custom" {
			continue
		}
		if len(tool.InputSchema) == 0 {
			tool.InputSchema = json.RawMessage(`{"type":"object"}`)
		}
		req.Tools = append(req.Tools, tool.ToolDefinition)
	}
	return req, nil
}

func toolResultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []inboundToolResult
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

func clientFor(route Route) *anthropic.Client {
	p := route.provider
	return anthropic.NewClient(config.Config{
		Provider: p.Type, ProviderProtocol: p.Protocol, BaseURL: p.BaseURL, APIKey: p.APIKey,
		AuthToken: p.AuthToken, Responses: p.Responses, SelectedProvider: route.Name,
	})
}

// messageStream writes an Anthropic event stream as the converter reports.
type messageStream struct {
	w        http.ResponseWriter
	flusher  http.Flusher
	model    string
	started  bool
	index    int
	open     string // type of the content block now open, "" when none
	thinking bool
}

func (s *messageStream) event(name string, payload map[string]any) error {
	payload["type"] = name
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	if s.flusher != nil {
		s.flusher.Flush()
	}
	return nil
}

func (s *messageStream) begin() error {
	if s.started {
		return nil
	}
	s.started = true
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	s.w.WriteHeader(http.StatusOK)
	return s.event("message_start", map[string]any{"message": map[string]any{
		"id": newMessageID(), "type": "message", "role": "assistant", "model": s.model,
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
	}})
}

func (s *messageStream) openBlock(kind string, block map[string]any) error {
	if s.open == kind {
		return nil
	}
	if err := s.closeBlock(); err != nil {
		return err
	}
	s.open = kind
	return s.event("content_block_start", map[string]any{"index": s.index, "content_block": block})
}

func (s *messageStream) closeBlock() error {
	if s.open == "" {
		return nil
	}
	s.open = ""
	err := s.event("content_block_stop", map[string]any{"index": s.index})
	s.index++
	return err
}

func (s *messageStream) callbacks() anthropic.StreamCallbacks {
	return anthropic.StreamCallbacks{
		OnText: func(text string) error {
			if err := s.begin(); err != nil {
				return err
			}
			if err := s.openBlock("text", map[string]any{"type": "text", "text": ""}); err != nil {
				return err
			}
			return s.event("content_block_delta", map[string]any{"index": s.index, "delta": map[string]any{"type": "text_delta", "text": text}})
		},
		OnThinking: func(text string) error {
			if err := s.begin(); err != nil {
				return err
			}
			if err := s.openBlock("thinking", map[string]any{"type": "thinking", "thinking": "", "signature": ""}); err != nil {
				return err
			}
			s.thinking = true
			return s.event("content_block_delta", map[string]any{"index": s.index, "delta": map[string]any{"type": "thinking_delta", "thinking": text}})
		},
	}
}

// finish emits tool calls, the stop reason and usage, then message_stop.
func (s *messageStream) finish(result *anthropic.StreamResult) error {
	if err := s.begin(); err != nil {
		return err
	}
	if err := s.closeBlock(); err != nil {
		return err
	}
	stop := "end_turn"
	usage := anthropic.Usage{}
	if result != nil {
		usage = result.Usage
		if result.StopReason != "" {
			stop = result.StopReason
		}
		for _, block := range result.Message.Content {
			if block.Type != "tool_use" {
				continue
			}
			stop = "tool_use"
			input := string(block.Input)
			if strings.TrimSpace(input) == "" {
				input = "{}"
			}
			if err := s.event("content_block_start", map[string]any{"index": s.index, "content_block": map[string]any{"type": "tool_use", "id": block.ID, "name": block.Name, "input": map[string]any{}}}); err != nil {
				return err
			}
			if err := s.event("content_block_delta", map[string]any{"index": s.index, "delta": map[string]any{"type": "input_json_delta", "partial_json": input}}); err != nil {
				return err
			}
			if err := s.event("content_block_stop", map[string]any{"index": s.index}); err != nil {
				return err
			}
			s.index++
		}
	}
	if err := s.event("message_delta", map[string]any{
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens, "cache_read_input_tokens": usage.CacheReadInputTokens},
	}); err != nil {
		return err
	}
	return s.event("message_stop", map[string]any{})
}

func (s *messageStream) fail(kind, message string) {
	_ = s.closeBlock()
	_ = s.event("error", map[string]any{"error": map[string]any{"type": kind, "message": message}})
}

func newMessageID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "msg_gw_" + hex.EncodeToString(b)
}

func (p *Proxy) messages(w http.ResponseWriter, r *http.Request, snap Snapshot) {
	start := p.now()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(body) > maxRequestBody {
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large or unreadable")
		return
	}
	var in inboundMessages
	var payload map[string]any
	if json.Unmarshal(body, &in) != nil || json.Unmarshal(body, &payload) != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "request body must be a Messages API JSON object")
		return
	}
	decision := Decision{At: start, Path: r.URL.Path, Model: in.Model, Agent: agentName(r), Streaming: in.Stream}
	routes, ok := candidates(snap, in.Model)
	if !ok {
		decision.Status = http.StatusNotFound
		p.record(decision)
		writeAnthropicError(w, http.StatusNotFound, "not_found_error", fmt.Sprintf("model %q is neither a route group nor a route; GET /v1/models lists them", in.Model))
		return
	}
	cooldown := time.Duration(snap.Settings.cooldown()) * time.Second

	var last *http.Response
	var lastBody []byte
	var lastErr string
	for _, route := range routes {
		attempt := Attempt{Route: route.Name}
		switch {
		case route.Protocol != ProtocolAnthropic && route.Protocol != ProtocolChat && route.Protocol != ProtocolResponses:
			attempt.Reason = "skipped: speaks " + emptyAs(route.Protocol, "an unknown protocol")
		case route.apiKey == "" || route.BaseURL == "" || route.Model == "":
			attempt.Reason = "skipped: route is missing its key, address or model"
		case p.coolingFor(route.Name) > 0:
			attempt.Reason = fmt.Sprintf("skipped: cooling down for %s", p.coolingFor(route.Name).Round(time.Second))
		}
		if attempt.Reason != "" {
			decision.Attempts = append(decision.Attempts, attempt)
			continue
		}
		tryStart := p.now()

		if route.Protocol == ProtocolAnthropic {
			payload["model"] = route.Model
			dropUnsignedThinking(payload)
			out, _ := json.Marshal(payload)
			resp, cancel, err := p.sendAnthropic(r.Context(), route, out, r.Header, snap.Settings.FirstByteTimeoutSeconds)
			attempt.MS = p.now().Sub(tryStart).Milliseconds()
			if err != nil {
				cancel()
				if r.Context().Err() != nil {
					p.callerGone(decision, attempt)
					return
				}
				attempt.Reason = "network: " + shortError(err)
				lastErr = attempt.Reason
				p.trip(route.Name, cooldown)
				decision.Attempts = append(decision.Attempts, attempt)
				continue
			}
			attempt.Status = resp.StatusCode
			if retryable(resp.StatusCode) {
				attempt.Reason = "upstream " + strconv.Itoa(resp.StatusCode) + ", trying the next route"
				wait := cooldown
				if ra := retryAfter(resp.Header.Get("Retry-After")); ra > wait && cooldown > 0 {
					wait = ra
				}
				if coolsDown(resp.StatusCode) {
					p.trip(route.Name, wait)
				}
				lastBody, _ = io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				resp.Body.Close()
				cancel()
				last = resp
				decision.Attempts = append(decision.Attempts, attempt)
				continue
			}
			attempt.Reason = "answered"
			decision.Attempts = append(decision.Attempts, attempt)
			decision.Route, decision.Status = route.Name, resp.StatusCode
			decision.InputTokens, decision.OutputTokens = relay(w, resp)
			resp.Body.Close()
			cancel()
			decision.MS = p.now().Sub(start).Milliseconds()
			p.record(decision)
			return
		}

		req, err := toInternal(in, route.Model)
		if err != nil {
			decision.Status = http.StatusBadRequest
			p.record(decision)
			writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		var timer *time.Timer
		if s := snap.Settings.FirstByteTimeoutSeconds; s > 0 {
			timer = time.AfterFunc(time.Duration(s)*time.Second, cancel)
		}
		stream := &messageStream{w: w, model: in.Model}
		stream.flusher, _ = w.(http.Flusher)
		cb := stream.callbacks()
		if timer != nil {
			// The first answer stops the no-response timer.
			onText, onThinking := cb.OnText, cb.OnThinking
			cb.OnText = func(t string) error { timer.Stop(); return onText(t) }
			cb.OnThinking = func(t string) error { timer.Stop(); return onThinking(t) }
		}
		var result *anthropic.StreamResult
		if in.Stream {
			result, err = clientFor(route).StreamMessages(ctx, req, cb)
		} else {
			result, err = clientFor(route).StreamMessages(ctx, req, anthropic.StreamCallbacks{})
		}
		timedOut := timer != nil && !timer.Stop() && !stream.started
		cancel()
		attempt.MS = p.now().Sub(tryStart).Milliseconds()
		if err != nil && !stream.started {
			if r.Context().Err() != nil {
				p.callerGone(decision, attempt)
				return
			}
			attempt.Reason = "upstream: " + shortError(err)
			if timedOut {
				attempt.Reason = fmt.Sprintf("no answer within %ds", snap.Settings.FirstByteTimeoutSeconds)
			}
			lastErr = attempt.Reason
			p.trip(route.Name, cooldown)
			decision.Attempts = append(decision.Attempts, attempt)
			continue
		}
		decision.Route = route.Name
		decision.Status = http.StatusOK
		if err != nil {
			// Output already reached the caller: report the failure in the stream.
			attempt.Reason = "failed after answering: " + shortError(err)
			decision.Attempts = append(decision.Attempts, attempt)
			stream.fail("api_error", "upstream failed mid-answer: "+shortError(err))
			decision.MS = p.now().Sub(start).Milliseconds()
			p.record(decision)
			return
		}
		attempt.Reason = "answered"
		decision.Attempts = append(decision.Attempts, attempt)
		if result != nil {
			decision.InputTokens, decision.OutputTokens = result.Usage.InputTokens, result.Usage.OutputTokens
		}
		if in.Stream {
			_ = stream.finish(result)
		} else {
			writeMessage(w, in.Model, result)
		}
		decision.MS = p.now().Sub(start).Milliseconds()
		p.record(decision)
		return
	}

	decision.MS = p.now().Sub(start).Milliseconds()
	if last != nil {
		decision.Status = last.StatusCode
		p.record(decision)
		copyHeader(w.Header(), last.Header, "Content-Type", "Retry-After")
		w.WriteHeader(last.StatusCode)
		_, _ = w.Write(lastBody)
		return
	}
	decision.Status = http.StatusBadGateway
	p.record(decision)
	msg := "no route in this group could take the request: " + summarize(decision.Attempts)
	if lastErr != "" && len(decision.Attempts) == 1 {
		msg = lastErr
	}
	writeAnthropicError(w, http.StatusBadGateway, "api_error", msg)
}

func (p *Proxy) callerGone(decision Decision, attempt Attempt) {
	attempt.Reason = "caller went away"
	decision.Attempts = append(decision.Attempts, attempt)
	decision.Status = 499
	decision.MS = p.now().Sub(decision.At).Milliseconds()
	p.record(decision)
}

// sendAnthropic posts to a native Anthropic route with the caller's version
// and beta headers, which must travel with the body they describe.
func (p *Proxy) sendAnthropic(ctx context.Context, route Route, body []byte, in http.Header, firstByteSeconds int) (*http.Response, context.CancelFunc, error) {
	headers := http.Header{}
	headers.Set("anthropic-version", firstNonEmpty(in.Get("anthropic-version"), defaultAnthropicVersion))
	copyHeader(headers, in, "anthropic-beta", "Accept")
	if route.provider.APIKey != "" {
		headers.Set("x-api-key", route.provider.APIKey)
	} else {
		headers.Set("Authorization", "Bearer "+route.provider.AuthToken)
	}
	return p.post(ctx, route.BaseURL+"/v1/messages", body, headers, firstByteSeconds)
}

// dropUnsignedThinking removes thinking blocks without a signature from the
// history: an OpenAI route may have produced them earlier in the
// conversation, and Anthropic rejects them.
func dropUnsignedThinking(payload map[string]any) {
	messages, _ := payload["messages"].([]any)
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		blocks, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		kept := blocks[:0]
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if block["type"] == "thinking" {
				if sig, _ := block["signature"].(string); strings.TrimSpace(sig) == "" {
					continue
				}
			}
			kept = append(kept, b)
		}
		msg["content"] = kept
	}
}

func writeMessage(w http.ResponseWriter, model string, result *anthropic.StreamResult) {
	content := []anthropic.ContentBlock{}
	stop := "end_turn"
	usage := anthropic.Usage{}
	if result != nil {
		usage = result.Usage
		if result.StopReason != "" {
			stop = result.StopReason
		}
		for _, b := range result.Message.Content {
			if b.Type == "tool_use" {
				stop = "tool_use"
				if len(b.Input) == 0 {
					b.Input = json.RawMessage(`{}`)
				}
			}
			if b.Type == "text" || b.Type == "tool_use" {
				content = append(content, b)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": newMessageID(), "type": "message", "role": "assistant", "model": model, "content": content,
		"stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens},
	})
}

// countTokens estimates without calling any provider: about four characters
// a token over the text, ignoring base64 image data.
func countTokens(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(body) > maxRequestBody {
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body is too large or unreadable")
		return
	}
	var v any
	if json.Unmarshal(body, &v) != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "request body must be JSON")
		return
	}
	chars := countChars(v, "")
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": max(1, chars/4)})
}

func countChars(v any, key string) int {
	switch x := v.(type) {
	case string:
		if key == "data" || key == "model" || key == "type" || key == "media_type" {
			return 0
		}
		return len([]rune(x))
	case []any:
		n := 0
		for _, item := range x {
			n += countChars(item, key)
		}
		return n
	case map[string]any:
		n := 0
		for k, item := range x {
			n += countChars(item, k)
		}
		return n
	}
	return 0
}

func writeAnthropicError(w http.ResponseWriter, status int, kind, msg string) {
	writeJSON(w, status, map[string]any{"type": "error", "error": map[string]any{"type": kind, "message": msg}})
}
