package gateway

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/config"
)

func TestRoutesFromConfigKeepsTheAgentOrder(t *testing.T) {
	cfg := config.Config{
		Provider: "openai-compatible", BaseURL: "https://main.example/v1/", APIKey: "k0",
		Settings: config.Settings{Model: "main-model"},
		FallbackProviders: []config.ProviderConfig{
			{Name: "or", Type: "openai-compatible", BaseURL: "https://openrouter.ai/api/v1", APIKey: "k1", Model: "free:free"},
			{Type: "custom", Protocol: config.ProviderProtocolOpenAIResponses, BaseURL: "https://resp.example/v1", APIKey: "k2", Model: "r"},
			{Name: "nobase", Type: "openai-compatible", Model: "x"},
		},
	}
	routes := RoutesFromConfig(cfg)
	if len(routes) != 3 {
		t.Fatalf("routes = %+v", routes)
	}
	if r := routes[0]; r.Name != "primary" || !r.Primary || r.Model != "main-model" || r.BaseURL != "https://main.example/v1" || r.Protocol != ProtocolChat || r.apiKey != "k0" {
		t.Fatalf("primary = %+v", r)
	}
	if routes[1].Name != "or" || routes[2].Name != "fallback-2" || routes[2].Protocol != ProtocolResponses {
		t.Fatalf("fallbacks = %+v", routes[1:])
	}
}

func TestGroupsAndFreeFirst(t *testing.T) {
	routes := []Route{{Name: "paid", BaseURL: "https://paid.example/v1"}, {Name: "or", BaseURL: "https://openrouter.ai/api/v1"}}
	s := Settings{Groups: []Group{{ID: "mine", Name: "Mine", Members: []string{"or", "gone"}}, {ID: DefaultGroupID, Name: "shadow"}}}
	groups := Groups(s, routes)
	if len(groups) != 2 || groups[0].ID != DefaultGroupID || !groups[0].Builtin || strings.Join(groups[0].Members, ",") != "paid,or" {
		t.Fatalf("groups = %+v", groups)
	}
	if strings.Join(groups[1].Members, ",") != "or" {
		t.Fatalf("unknown members must be dropped: %+v", groups[1])
	}
	free := FreeFirst(routes, map[string]struct{}{"openrouter.ai": {}})
	if strings.Join(free.Members, ",") != "or,paid" {
		t.Fatalf("free first = %+v", free)
	}
}

func TestSaveCreatesKeyWithOwnerOnlyPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "gateway.json")
	saved, err := Save(path, Settings{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(saved.Key, "nm-gw-") {
		t.Fatalf("key = %q", saved.Key)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info, err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.Key != saved.Key || !loaded.Enabled {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
	for name, bad := range map[string]Settings{
		"low port":     {Port: 80},
		"dup group":    {Groups: []Group{{ID: "a", Name: "A"}, {ID: "a", Name: "B"}}},
		"builtin id":   {Groups: []Group{{ID: DefaultGroupID, Name: "x"}}},
		"slash in id":  {Groups: []Group{{ID: "a/b", Name: "x"}}},
		"missing name": {Groups: []Group{{ID: "a"}}},
	} {
		if _, err := Save(path, bad); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if missing, err := Load(filepath.Join(t.TempDir(), "none.json")); err != nil || missing.Enabled {
		t.Fatalf("missing file = %+v, %v", missing, err)
	}
}

// upstream is a fake provider that records what it was sent.
type upstream struct {
	*httptest.Server
	gotModel, gotAuth string
	calls             int
}

func newUpstream(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *upstream {
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.gotModel, _ = body["model"].(string)
		u.gotAuth = r.Header.Get("Authorization")
		handler(w, r)
	}))
	t.Cleanup(u.Close)
	return u
}

func route(name string, u *upstream, protocol string) Route {
	return Route{Name: name, Model: name + "-model", BaseURL: u.URL, Protocol: protocol, apiKey: name + "-key"}
}

const testKey = "nm-gw-test"

func newProxy(routes []Route, s Settings) *Proxy {
	s.Key = testKey
	return &Proxy{Current: func() (Snapshot, error) { return Snapshot{Settings: s, Routes: routes}, nil }}
}

func call(p *Proxy, method, path, body string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:15721"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKey)
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

func TestProxyRejectsForeignHostsAndMissingKeys(t *testing.T) {
	p := newProxy(nil, Settings{})
	if rec := call(p, http.MethodGet, "/v1/models", "", func(r *http.Request) { r.Host = "evil.example" }); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign host: %d", rec.Code)
	}
	if rec := call(p, http.MethodGet, "/v1/models", "", func(r *http.Request) { r.Header.Del("Authorization") }); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d", rec.Code)
	}
	if rec := call(p, http.MethodGet, "/v1/models", "", func(r *http.Request) {
		r.Header.Del("Authorization")
		r.Header.Set("x-api-key", testKey)
	}); rec.Code != http.StatusOK {
		t.Fatalf("x-api-key: %d", rec.Code)
	}
}

func TestProxyListsGroupsAndRoutes(t *testing.T) {
	u := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {})
	p := newProxy([]Route{route("a", u, ProtocolChat)}, Settings{})
	rec := call(p, http.MethodGet, "/v1/models", "")
	if !strings.Contains(rec.Body.String(), `"id":"never-stuck"`) || !strings.Contains(rec.Body.String(), `"id":"a"`) {
		t.Fatalf("models = %s", rec.Body)
	}
	if rec := call(p, http.MethodPost, "/v1/chat/completions", `{"model":"nope"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown model: %d", rec.Code)
	}
}

func TestProxyFallsBackAndCoolsDown(t *testing.T) {
	limited := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		http.Error(w, `{"error":"slow down"}`, http.StatusTooManyRequests)
	})
	good := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	})
	p := newProxy([]Route{route("limited", limited, ProtocolChat), route("good", good, ProtocolChat)}, Settings{})
	body := `{"model":"never-stuck","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"read"}}]}`
	rec := call(p, http.MethodPost, "/v1/chat/completions", body, func(r *http.Request) { r.Header.Set("User-Agent", "codex/1.2 (mac)") })
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hi"`) {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body)
	}
	if good.gotModel != "good-model" || good.gotAuth != "Bearer good-key" {
		t.Fatalf("good got model=%q auth=%q", good.gotModel, good.gotAuth)
	}
	decisions, requests, failures := p.Recent()
	if requests != 1 || failures != 0 || decisions[0].Route != "good" || decisions[0].Agent != "codex/1.2" || len(decisions[0].Attempts) != 2 || decisions[0].Attempts[0].Status != 429 {
		t.Fatalf("decision = %+v", decisions)
	}
	// The limited route now cools down for its Retry-After and is skipped.
	call(p, http.MethodPost, "/v1/chat/completions", body)
	if limited.calls != 1 {
		t.Fatalf("limited called %d times, want 1", limited.calls)
	}
	decisions, _, _ = p.Recent()
	if !strings.HasPrefix(decisions[0].Attempts[0].Reason, "skipped: cooling down for 2m") {
		t.Fatalf("second decision = %+v", decisions[0].Attempts)
	}
}

func TestProxyMovesOnFromBadRequestsWithoutCoolingDown(t *testing.T) {
	// A provider-specific rejection, as seen live from a key with no
	// resource pool bound to the model.
	bad := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"ResourcePoolNoMatchingBinding"}}`, http.StatusBadRequest)
	})
	other := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) })
	p := newProxy([]Route{route("bad", bad, ProtocolChat), route("other", other, ProtocolChat)}, Settings{})
	for i := 0; i < 2; i++ {
		if rec := call(p, http.MethodPost, "/v1/chat/completions", `{"model":"never-stuck"}`); rec.Code != http.StatusOK {
			t.Fatalf("request %d: code=%d body=%s", i, rec.Code, rec.Body)
		}
	}
	// A 400 does not rest the route: it is tried again on the next request.
	if bad.calls != 2 || other.calls != 2 {
		t.Fatalf("bad calls=%d other calls=%d", bad.calls, other.calls)
	}
	// When every route rejects the request, the caller sees the last answer.
	only := newProxy([]Route{route("bad", bad, ProtocolChat)}, Settings{})
	if rec := call(only, http.MethodPost, "/v1/chat/completions", `{"model":"bad"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ResourcePoolNoMatchingBinding") {
		t.Fatalf("all rejected: %d %s", rec.Code, rec.Body)
	}
}

func TestProxySkipsRoutesOfAnotherProtocolAndStreams(t *testing.T) {
	chatOnly := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {})
	resp := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{"data: one\n\n", "data: two\n\n"} {
			_, _ = io.WriteString(w, chunk)
			w.(http.Flusher).Flush()
		}
	})
	p := newProxy([]Route{route("chat", chatOnly, ProtocolChat), route("resp", resp, ProtocolResponses)}, Settings{})
	rec := call(p, http.MethodPost, "/v1/responses", `{"model":"never-stuck","stream":true}`)
	if rec.Code != http.StatusOK || rec.Body.String() != "data: one\n\ndata: two\n\n" || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d %q", rec.Code, rec.Body)
	}
	if chatOnly.calls != 0 {
		t.Fatal("a chat-only route must not get a Responses request")
	}
	decisions, _, _ := p.Recent()
	if !decisions[0].Streaming || !strings.HasPrefix(decisions[0].Attempts[0].Reason, "skipped: speaks openai-chat-completions") {
		t.Fatalf("decision = %+v", decisions[0])
	}
}

func TestProxyReturnsTheLastErrorWhenEveryRouteFails(t *testing.T) {
	down := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"down"}`, http.StatusServiceUnavailable)
	})
	p := newProxy([]Route{route("down", down, ProtocolChat)}, Settings{})
	rec := call(p, http.MethodPost, "/v1/chat/completions", `{"model":"down"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "down") {
		t.Fatalf("all failed = %d %s", rec.Code, rec.Body)
	}
	if _, _, failures := p.Recent(); failures != 1 {
		t.Fatalf("failures = %d", failures)
	}
}

func TestProxyMovesOnWhenARouteDoesNotAnswerInTime(t *testing.T) {
	release := make(chan struct{})
	slow := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	fast := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) })
	p := newProxy([]Route{route("slow", slow, ProtocolChat), route("fast", fast, ProtocolChat)}, Settings{FirstByteTimeoutSeconds: 1})
	start := time.Now()
	rec := call(p, http.MethodPost, "/v1/chat/completions", `{"model":"never-stuck"}`)
	if rec.Code != http.StatusOK || time.Since(start) > 5*time.Second {
		t.Fatalf("code=%d after %s", rec.Code, time.Since(start))
	}
	decisions, _, _ := p.Recent()
	if decisions[0].Route != "fast" || !strings.Contains(decisions[0].Attempts[0].Reason, "no answer within 1s") {
		t.Fatalf("decision = %+v", decisions[0])
	}
}

func TestServerAppliesSettings(t *testing.T) {
	srv := &Server{Proxy: newProxy(nil, Settings{})}
	defer srv.Stop()
	ln := httptest.NewServer(http.NotFoundHandler())
	port := ln.Listener.Addr().(*net.TCPAddr).Port
	ln.Close()
	if st := srv.Apply(Settings{Enabled: true, Port: port}); !st.Running {
		t.Fatalf("start = %+v", st)
	}
	resp, err := http.Get("http://" + srv.Status().Address + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated models = %d", resp.StatusCode)
	}
	if st := srv.Apply(Settings{Enabled: false, Port: port}); st.Running {
		t.Fatalf("stop = %+v", st)
	}
}

func TestDisabledMembersAreSkippedButKept(t *testing.T) {
	off := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"from":"off"}`) })
	on := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"from":"on"}`) })
	routes := []Route{route("off", off, ProtocolChat), route("on", on, ProtocolChat)}
	s := Settings{Groups: []Group{{ID: "mine", Name: "Mine", Members: []string{"off", "on"}, Disabled: []string{"off", "gone"}}}}
	if g := Groups(s, routes)[1]; strings.Join(g.Members, ",") != "off,on" || strings.Join(g.Disabled, ",") != "off" {
		t.Fatalf("group = %+v", g)
	}
	rec := call(newProxy(routes, s), http.MethodPost, "/v1/chat/completions", `{"model":"mine"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"on"`) || off.calls != 0 {
		t.Fatalf("code=%d body=%s off calls=%d", rec.Code, rec.Body, off.calls)
	}
}
