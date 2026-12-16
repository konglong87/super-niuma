package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRequestBody = 32 << 20
	recentLimit    = 200
)

// Attempt is one try of one route for a request.
type Attempt struct {
	Route  string `json:"route"`
	Status int    `json:"status,omitempty"`
	Reason string `json:"reason"`
	MS     int64  `json:"ms"`
}

// Decision records how one request was routed, for the traffic view.
type Decision struct {
	At        time.Time `json:"at"`
	Path      string    `json:"path"`
	Model     string    `json:"model"`
	Agent     string    `json:"agent,omitempty"`
	Route     string    `json:"route,omitempty"`
	Status    int       `json:"status"`
	MS        int64     `json:"ms"`
	Attempts  []Attempt `json:"attempts"`
	Streaming bool      `json:"streaming,omitempty"`
	// Tokens as the answering provider reported them; 0 when it did not.
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
	// Rerouted is set when a route failed or was cooling down before the
	// one that answered (routes skipped for speaking another protocol do not
	// count).
	Rerouted bool `json:"rerouted,omitempty"`
}

// Snapshot is what a request needs from the current configuration.
type Snapshot struct {
	Settings Settings
	Routes   []Route
}

// Proxy serves the OpenAI-compatible gateway endpoints.
type Proxy struct {
	// Current is read on every request so edits in settings apply at once.
	Current func() (Snapshot, error)
	Client  *http.Client
	Now     func() time.Time
	// OnRecord, when set, receives every finished decision (for storage).
	OnRecord func(Decision)

	mu       sync.Mutex
	cooling  map[string]time.Time
	recent   []Decision
	requests int
	failures int
}

func (p *Proxy) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Proxy) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
}

// Recent returns the newest decisions first plus request and failure counts.
func (p *Proxy) Recent() ([]Decision, int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Decision, len(p.recent))
	for i, d := range p.recent {
		out[len(p.recent)-1-i] = d
	}
	return out, p.requests, p.failures
}

func (p *Proxy) record(d Decision) {
	for _, a := range d.Attempts {
		if a.Route != d.Route && !strings.HasPrefix(a.Reason, "skipped: speaks") {
			d.Rerouted = true
		}
	}
	if p.OnRecord != nil {
		defer p.OnRecord(d)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests++
	if d.Status >= 400 || d.Status == 0 {
		p.failures++
	}
	p.recent = append(p.recent, d)
	if len(p.recent) > recentLimit {
		p.recent = p.recent[len(p.recent)-recentLimit:]
	}
}

func (p *Proxy) coolingFor(route string) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until, ok := p.cooling[route]; ok {
		if left := until.Sub(p.now()); left > 0 {
			return left
		}
		delete(p.cooling, route)
	}
	return 0
}

func (p *Proxy) trip(route string, d time.Duration) {
	if d <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cooling == nil {
		p.cooling = map[string]time.Time{}
	}
	if until := p.now().Add(d); until.After(p.cooling[route]) {
		p.cooling[route] = until
	}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !loopbackHost(r.Host) {
		writeError(w, http.StatusForbidden, "permission_error", "the gateway only answers requests addressed to this computer")
		return
	}
	snap, err := p.Current()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "server_error", "gateway settings could not be read")
		return
	}
	if !authorized(r, snap.Settings.Key) {
		writeError(w, http.StatusUnauthorized, "authentication_error", "send the gateway key as a Bearer token or x-api-key")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		p.models(w, snap)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		p.forward(w, r, snap, "/chat/completions", ProtocolChat)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
		p.forward(w, r, snap, "/responses", ProtocolResponses)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
		p.messages(w, r, snap)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/messages/count_tokens":
		countTokens(w, r)
	default:
		writeError(w, http.StatusNotFound, "invalid_request_error", "supported: GET /v1/models, POST /v1/chat/completions, /v1/responses, /v1/messages, /v1/messages/count_tokens")
	}
}

func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func authorized(r *http.Request, key string) bool {
	if key == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("x-api-key"))
	if auth := r.Header.Get("Authorization"); got == "" && strings.HasPrefix(auth, "Bearer ") {
		got = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

// modelEntry reads as an OpenAI model and as an Anthropic model.
type modelEntry struct {
	ID          string `json:"id"`
	Object      string `json:"object"`
	OwnedBy     string `json:"owned_by"`
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

func (p *Proxy) models(w http.ResponseWriter, snap Snapshot) {
	const created = "2026-01-01T00:00:00Z"
	var data []modelEntry
	for _, g := range Groups(snap.Settings, snap.Routes) {
		data = append(data, modelEntry{ID: g.ID, Object: "model", OwnedBy: "niuma-group", Type: "model", DisplayName: g.Name, CreatedAt: created})
	}
	for _, r := range snap.Routes {
		data = append(data, modelEntry{ID: r.Name, Object: "model", OwnedBy: "niuma-route", Type: "model", DisplayName: r.Name + " · " + r.Model, CreatedAt: created})
	}
	out := map[string]any{"object": "list", "data": data, "has_more": false}
	if len(data) > 0 {
		out["first_id"], out["last_id"] = data[0].ID, data[len(data)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

// candidates resolves a requested model to the routes to try: a group id, a
// route name, or, as a convenience, a group's display name.
func candidates(snap Snapshot, model string) ([]Route, bool) {
	byName := map[string]Route{}
	for _, r := range snap.Routes {
		byName[r.Name] = r
	}
	for _, g := range Groups(snap.Settings, snap.Routes) {
		if g.ID == model || g.Name == model {
			off := map[string]bool{}
			for _, m := range g.Disabled {
				off[m] = true
			}
			out := make([]Route, 0, len(g.Members))
			for _, m := range g.Members {
				if !off[m] {
					out = append(out, byName[m])
				}
			}
			return out, true
		}
	}
	if r, ok := byName[model]; ok {
		return []Route{r}, true
	}
	return nil, false
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, snap Snapshot, suffix, protocol string) {
	start := p.now()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil || len(body) > maxRequestBody {
		writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body is too large or unreadable")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "request body must be a JSON object")
		return
	}
	model, _ := payload["model"].(string)
	streaming, _ := payload["stream"].(bool)
	decision := Decision{At: start, Path: r.URL.Path, Model: model, Agent: agentName(r), Streaming: streaming}
	routes, ok := candidates(snap, model)
	if !ok {
		decision.Status = http.StatusNotFound
		p.record(decision)
		writeError(w, http.StatusNotFound, "model_not_found", fmt.Sprintf("model %q is neither a route group nor a route; GET /v1/models lists them", model))
		return
	}

	var last *http.Response
	var lastBody []byte
	for _, route := range routes {
		attempt := Attempt{Route: route.Name}
		switch {
		case route.Protocol != protocol:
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
		payload["model"] = route.Model
		out, _ := json.Marshal(payload)
		tryStart := p.now()
		resp, cancel, err := p.send(r.Context(), route, suffix, out, r.Header, snap.Settings.FirstByteTimeoutSeconds)
		attempt.MS = p.now().Sub(tryStart).Milliseconds()
		if err != nil {
			cancel()
			if r.Context().Err() != nil {
				attempt.Reason = "caller went away"
				decision.Attempts = append(decision.Attempts, attempt)
				decision.Status = 499
				decision.MS = p.now().Sub(start).Milliseconds()
				p.record(decision)
				return
			}
			attempt.Reason = "network: " + shortError(err)
			p.trip(route.Name, time.Duration(snap.Settings.cooldown())*time.Second)
			decision.Attempts = append(decision.Attempts, attempt)
			continue
		}
		attempt.Status = resp.StatusCode
		if retryable(resp.StatusCode) {
			attempt.Reason = "upstream " + strconv.Itoa(resp.StatusCode) + ", trying the next route"
			wait := time.Duration(snap.Settings.cooldown()) * time.Second
			if ra := retryAfter(resp.Header.Get("Retry-After")); ra > wait && snap.Settings.cooldown() > 0 {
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
	writeError(w, http.StatusBadGateway, "server_error", "no route in this group could take the request: "+summarize(decision.Attempts))
}

// send posts an OpenAI-style request to one route. The returned cancel must
// be called once the response is no longer needed.
func (p *Proxy) send(ctx context.Context, route Route, suffix string, body []byte, in http.Header, firstByteSeconds int) (*http.Response, context.CancelFunc, error) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+route.apiKey)
	copyHeader(headers, in, "Accept", "OpenAI-Beta")
	return p.post(ctx, route.BaseURL+suffix, body, headers, firstByteSeconds)
}

func (p *Proxy) post(ctx context.Context, url string, body []byte, headers http.Header, firstByteSeconds int) (*http.Response, context.CancelFunc, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, cancel, err
	}
	req.Header = headers
	req.Header.Set("Content-Type", "application/json")
	// The timeout covers the wait for response headers; once a route has
	// answered, the stream is relayed for as long as it runs.
	var fired atomic.Bool
	var timer *time.Timer
	if firstByteSeconds > 0 {
		timer = time.AfterFunc(time.Duration(firstByteSeconds)*time.Second, func() { fired.Store(true); cancel() })
	}
	resp, err := p.client().Do(req)
	if timer != nil {
		timer.Stop()
	}
	if fired.Load() {
		if err == nil {
			resp.Body.Close()
		}
		return nil, cancel, fmt.Errorf("no answer within %ds", firstByteSeconds)
	}
	return resp, cancel, err
}

// retryable statuses are those another route may well answer. A 400 or 422
// can be the route's own problem (a model the key is not bound to, a
// parameter that provider rejects), so it moves on too; if every route
// rejects the request, the caller gets the last answer.
func retryable(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusRequestTimeout,
		http.StatusConflict, http.StatusTooEarly, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	}
	return status >= 500
}

// coolsDown tells whether a failed status should rest the route. A 400 or
// 422 may only mean this request was malformed, so the route stays in turn.
func coolsDown(status int) bool {
	return status != http.StatusBadRequest && status != http.StatusUnprocessableEntity
}

func retryAfter(v string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs > 0 {
		return time.Duration(min(secs, 3600)) * time.Second
	}
	return 0
}

// relay copies the answer to the caller as it arrives and returns the token
// usage it saw on the way.
func relay(w http.ResponseWriter, resp *http.Response) (in, out int) {
	copyHeader(w.Header(), resp.Header, "Content-Type", "Cache-Control", "X-Request-Id")
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	tap := &usageTap{sse: strings.Contains(resp.Header.Get("Content-Type"), "event-stream")}
	defer func() { in, out = tap.finish() }()
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			tap.feed(buf[:n])
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func copyHeader(dst, src http.Header, names ...string) {
	for _, n := range names {
		if v := src.Get(n); v != "" {
			dst.Set(n, v)
		}
	}
}

func agentName(r *http.Request) string {
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	if i := strings.IndexAny(ua, " ("); i > 0 {
		ua = ua[:i]
	}
	if len(ua) > 60 {
		ua = ua[:60]
	}
	return ua
}

func shortError(err error) string {
	msg := err.Error()
	if len(msg) > 160 {
		msg = msg[:160]
	}
	return msg
}

func summarize(attempts []Attempt) string {
	if len(attempts) == 0 {
		return "the group has no routes"
	}
	parts := make([]string, 0, len(attempts))
	for _, a := range attempts {
		parts = append(parts, a.Route+" ("+a.Reason+")")
	}
	return strings.Join(parts, "; ")
}

func emptyAs(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, kind, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg, "type": kind}})
}
