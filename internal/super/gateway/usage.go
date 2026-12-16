package gateway

import (
	"bytes"
	"encoding/json"
)

const maxTappedBody = 2 << 20

// usageTap watches an answer on its way to the caller and keeps the token
// usage it reports: in a JSON body, or in any event of a stream. Chat
// Completions (prompt/completion_tokens), Responses (response.usage) and
// Anthropic Messages (message.usage, then cumulative usage on message_delta)
// all report it differently; the largest value seen wins.
type usageTap struct {
	sse     bool
	pending []byte
	body    []byte
	in, out int
}

func (u *usageTap) feed(p []byte) {
	if !u.sse {
		if len(u.body)+len(p) <= maxTappedBody {
			u.body = append(u.body, p...)
		}
		return
	}
	u.pending = append(u.pending, p...)
	for {
		i := bytes.IndexByte(u.pending, '\n')
		if i < 0 {
			if len(u.pending) > maxTappedBody {
				u.pending = u.pending[:0]
			}
			return
		}
		line := bytes.TrimSpace(u.pending[:i])
		u.pending = u.pending[i+1:]
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			u.scan(bytes.TrimSpace(data))
		}
	}
}

func (u *usageTap) finish() (int, int) {
	if !u.sse {
		u.scan(u.body)
	}
	return u.in, u.out
}

func (u *usageTap) scan(data []byte) {
	if len(data) == 0 || data[0] != '{' {
		return
	}
	var obj map[string]any
	if json.Unmarshal(data, &obj) != nil {
		return
	}
	for _, holder := range []map[string]any{obj, child(obj, "message"), child(obj, "response")} {
		usage := child(holder, "usage")
		u.in = max(u.in, number(usage, "prompt_tokens"), number(usage, "input_tokens"))
		u.out = max(u.out, number(usage, "completion_tokens"), number(usage, "output_tokens"))
	}
}

func child(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	c, _ := m[key].(map[string]any)
	return c
}

func number(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	f, _ := m[key].(float64)
	return int(f)
}
