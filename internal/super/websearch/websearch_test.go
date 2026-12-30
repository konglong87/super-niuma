package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/tools"
)

type request struct {
	path   string
	header http.Header
	body   map[string]any
	query  string
}

// serve points a service at a test server that records requests.
func serve(t *testing.T, slug string, status int, reply string, header ...string) *[]request {
	t.Helper()
	var seen []request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(data, &body)
		seen = append(seen, request{r.URL.Path, r.Header, body, r.URL.Query().Get("q")})
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	previous := endpoints[slug]
	endpoints[slug] = server.URL
	restMu.Lock()
	rests = map[string]time.Time{}
	restMu.Unlock()
	t.Cleanup(func() { server.Close(); endpoints[slug] = previous })
	return &seen
}

func withKey(slug, key string) *config.WebSearchSettings {
	return &config.WebSearchSettings{Order: []string{slug}, Providers: map[string]config.WebSearchProviderSettings{slug: {APIKey: key}}}
}

func rpc(text string) string {
	data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}})
	return string(data)
}

func TestCatalogIsConsistent(t *testing.T) {
	if len(Catalog()) != 10 {
		t.Fatalf("catalog has %d services", len(Catalog()))
	}
	for _, p := range Catalog() {
		a, ok := adapters[p.Slug]
		if !ok || a.search == nil || (a.read != nil) != p.CanRead {
			t.Errorf("%s: adapter does not match its card", p.Slug)
		}
		if p.Key != KeyNone && !strings.HasPrefix(p.SignupURL, "https://") {
			t.Errorf("%s takes a key but has no sign-up page", p.Slug)
		}
		if p.Description == "" || p.DescriptionEN == "" || p.NameEN == "" {
			t.Errorf("%s: missing copy", p.Slug)
		}
	}
}

func TestSearchAdapters(t *testing.T) {
	want := Result{Title: "Go 1.26", URL: "https://go.dev/doc/go1.26", Snippet: "Green Tea is on.", Published: "2026-02-10"}
	cases := []struct {
		slug, reply, path, keyHeader, keyValue string
		noDate                                 bool
	}{
		{slug: "exa", path: "/mcp", keyHeader: "x-api-key", keyValue: "k1",
			reply: "event: message\ndata: " + rpc("Title: Go 1.26\nURL: https://go.dev/doc/go1.26\nPublished: 2026-02-10T00:00:00.000Z\nAuthor: N/A\nHighlights:\nGreen Tea\nis on.\n\n---\n\nTitle: Other\nURL: https://other.example/\nPublished: N/A\nAuthor: N/A\nHighlights:\nx") + "\n\n"},
		{slug: "anysearch", path: "/mcp", keyHeader: "authorization", keyValue: "Bearer k1",
			reply: rpc("## Search Results (2 results, 694ms)\n\n### 1. Go 1.26\n- **URL**: https://go.dev/doc/go1.26\n- **Published**: 2026-02-10T00:00:00Z\n- Green Tea is on.\n\n### 2. Other\n- **URL**: https://other.example/\n- x\n\n```yaml\nrequest_id: abc\n```\n")},
		{slug: "parallel", path: "/mcp", keyHeader: "authorization", keyValue: "Bearer k1",
			reply: rpc(`{"results":[{"url":"https://go.dev/doc/go1.26","title":"Go 1.26","publish_date":"2026-02-10","excerpts":["Green Tea","is on."]},{"url":"https://other.example/","title":"Other","publish_date":null,"excerpts":[]}]}`)},
		{slug: "keenable", path: "/v1/search", keyHeader: "x-api-key", keyValue: "k1",
			reply: `{"results":[{"title":"Go 1.26","url":"https://go.dev/doc/go1.26","snippet":"Green Tea is on.","published_at":"2026-02-10T00:00:00Z"},{"title":"Other","url":"https://other.example/"}]}`},
		{slug: "firecrawl", path: "/v2/search", keyHeader: "authorization", keyValue: "Bearer k1", noDate: true,
			reply: `{"success":true,"data":{"web":[{"url":"https://go.dev/doc/go1.26","title":"Go 1.26","description":"Green Tea is on."},{"url":"https://other.example/","title":"Other"}]}}`},
		{slug: "tavily", path: "/search", keyHeader: "authorization", keyValue: "Bearer k1", noDate: true,
			reply: `{"results":[{"title":"Go 1.26","url":"https://go.dev/doc/go1.26","content":"Green Tea is on.","score":0.9},{"title":"Other","url":"https://other.example/"}]}`},
		{slug: "bocha", path: "/v1/web-search", keyHeader: "authorization", keyValue: "Bearer k1",
			reply: `{"code":200,"data":{"webPages":{"value":[{"name":"Go 1.26","url":"https://go.dev/doc/go1.26","snippet":"short","summary":"Green Tea is on.","datePublished":"2026-02-10T08:00:00+08:00"},{"name":"Other","url":"https://other.example/","snippet":"x"}]}}}`},
		{slug: "zhipu", path: "/api/paas/v4/web_search", keyHeader: "authorization", keyValue: "Bearer k1",
			reply: `{"search_result":[{"title":"Go 1.26","link":"https://go.dev/doc/go1.26","content":"Green Tea is on.","publish_date":"2026-02-10"},{"title":"Other","link":"https://other.example/"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			seen := serve(t, tc.slug, 200, tc.reply)
			got, err := New(withKey(tc.slug, "k1")).SearchWith(context.Background(), tc.slug, "golang", tools.SandboxConfig{})
			if err != nil {
				t.Fatal(err)
			}
			expected := want
			if tc.noDate {
				expected.Published = ""
			}
			if len(got) != 2 || !reflect.DeepEqual(got[0], expected) {
				t.Fatalf("results = %+v", got)
			}
			req := (*seen)[0]
			if req.path != tc.path || req.header.Get(tc.keyHeader) != tc.keyValue {
				t.Fatalf("request = %s %v", req.path, req.header)
			}
			if !strings.Contains(jsonText(req.body), "golang") {
				t.Fatalf("query missing from %v", req.body)
			}
		})
	}
}

func jsonText(v any) string { data, _ := json.Marshal(v); return string(data) }

func TestKeylessRequestsFollowEachServicesRules(t *testing.T) {
	keen := serve(t, "keenable", 200, `{"results":[]}`)
	tav := serve(t, "tavily", 200, `{"results":[]}`)
	fire := serve(t, "firecrawl", 200, `{"data":{"web":[]}}`)
	client := New(nil)
	for _, slug := range []string{"keenable", "tavily", "firecrawl"} {
		if _, err := client.SearchWith(context.Background(), slug, "q", tools.SandboxConfig{}); err != nil {
			t.Fatal(slug, err)
		}
	}
	if r := (*keen)[0]; r.path != "/v1/search/public" || r.header.Get("X-Keenable-Title") == "" || r.header.Get("X-Api-Key") != "" {
		t.Errorf("keenable: %+v", r)
	}
	if r := (*tav)[0]; r.header.Get("X-Tavily-Access-Mode") != "keyless" || r.header.Get("Authorization") != "" {
		t.Errorf("tavily: %+v", r)
	}
	if r := (*fire)[0]; r.header.Get("Authorization") != "" {
		t.Errorf("firecrawl: %+v", r)
	}
}

func TestReadAdapters(t *testing.T) {
	cases := map[string]string{
		"exa":       rpc("# Go\nbody text"),
		"anysearch": rpc(`{"url":"https://go.dev","title":"Go","content":"body text"}`),
		"parallel":  rpc(`{"results":[{"url":"https://go.dev","title":"Go","full_content":"body text"}]}`),
		"keenable":  `{"status":"ok","results":[{"url":"https://go.dev","title":"Go","content":"body text"}]}`,
		"firecrawl": `{"success":true,"data":{"markdown":"body text","metadata":{"title":["Go","Go"]}}}`,
		"tavily":    `{"results":[{"url":"https://go.dev","raw_content":"body text"}]}`,
	}
	for slug, reply := range cases {
		seen := serve(t, slug, 200, reply)
		page, err := New(nil).ReadWith(context.Background(), slug, "https://go.dev/x", tools.SandboxConfig{})
		if err != nil || !strings.Contains(page.Content, "body text") || !strings.Contains(jsonText((*seen)[0].body), "https://go.dev/x") {
			t.Errorf("%s: page=%+v err=%v", slug, page, err)
		}
	}
}

// Bing links every hit twice, first from the site name line. That used to fill
// half of the results with repeats titled by their own address.
func TestBingReturnsEachHitOnceWithItsRealTitle(t *testing.T) {
	seen := serve(t, "bing-cn", 200, `<ol id="b_results">
	<li class="b_algo" data-id><div class="b_tpcn"><a class="tilk" href="https://www.golangdev.cn/start.html">golangdev.cn https://www.golangdev.cn › start</a></div>
	 <h2><a target="_blank" href="https://www.golangdev.cn/start.html" h="ID=SERP,5130.2">Go快速开始 - <strong>GoLang</strong>文档</a></h2><div class="b_caption"><p class="b_lineclamp2">2026年10月14日&ensp;&#0183;&ensp;提示</p></div></li>
	<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&amp;&amp;p=1&amp;u=a1aHR0cHM6Ly9nby5kZXYvZG9jLw&amp;ntb=1">Documentation</a></h2></li>
	<li class="b_pag"><a href="https://cn.bing.com/search?q=x&amp;first=11">2</a></li></ol>`)
	got, err := New(nil).SearchWith(context.Background(), "bing-cn", "golang 文档", tools.SandboxConfig{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Result{
		{Title: "Go快速开始 - GoLang文档", URL: "https://www.golangdev.cn/start.html", Snippet: "2026年10月14日 · 提示"},
		{Title: "Documentation", URL: "https://go.dev/doc/"},
	}
	if !reflect.DeepEqual(got, want) || (*seen)[0].query != "golang 文档" {
		t.Fatalf("results = %+v", got)
	}
}

func TestSearxngUsesTheUsersInstance(t *testing.T) {
	var path, format string
	status := 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, format = r.URL.Path, r.URL.Query().Get("format")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev/","content":"text","publishedDate":null}]}`)
	}))
	defer server.Close()
	for _, base := range []string{server.URL + "/sx/", server.URL + "/sx/search"} {
		settings := &config.WebSearchSettings{Order: []string{"searxng"}, Providers: map[string]config.WebSearchProviderSettings{"searxng": {BaseURL: base}}}
		out, err := New(settings).Search(context.Background(), "go", nil, tools.SandboxConfig{})
		if err != nil || out.Provider != "searxng" || path != "/sx/search" || format != "json" {
			t.Fatalf("out=%+v err=%v path=%s", out, err, path)
		}
		status = 403
		if _, err := New(settings).SearchWith(context.Background(), "searxng", "go", tools.SandboxConfig{}); ReasonOf(err) != ReasonConfig {
			t.Fatalf("JSON format turned off: %v", err)
		}
		status = 200
	}
}

func TestFailuresAreClassifiedWithoutEchoingTheKey(t *testing.T) {
	const key = "sk-very-secret"
	cases := []struct {
		slug   string
		status int
		reply  string
		want   Reason
	}{
		{"tavily", 401, `{"detail":"bad key ` + key + `"}`, ReasonKeyInvalid},
		{"tavily", 429, `{}`, ReasonLimited},
		{"firecrawl", 402, `{}`, ReasonLimited},
		{"firecrawl", 500, key, ReasonFailed},
		{"zhipu", 200, `not json ` + key, ReasonFailed},
		{"parallel", 200, `{"error":{"code":-32000,"message":"You've hit the free-tier rate limit. Sign in with an API key ` + key + `"}}`, ReasonLimited},
		{"exa", 200, `{"result":{"isError":true,"content":[{"type":"text","text":"Invalid API key ` + key + `"}]}}`, ReasonKeyInvalid},
	}
	for _, tc := range cases {
		serve(t, tc.slug, tc.status, tc.reply)
		_, err := New(withKey(tc.slug, key)).SearchWith(context.Background(), tc.slug, "q", tools.SandboxConfig{})
		if ReasonOf(err) != tc.want || err == nil || strings.Contains(err.Error(), key) {
			t.Errorf("%s %d: %v", tc.slug, tc.status, err)
		}
	}
}

func TestRedirectNeverCarriesTheKeyAway(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { leaked = r.Header.Get("X-Api-Key") != "" }))
	defer other.Close()
	serve(t, "exa", http.StatusTemporaryRedirect, "", "Location", other.URL)
	if _, err := New(withKey("exa", "k")).SearchWith(context.Background(), "exa", "q", tools.SandboxConfig{}); err == nil || leaked {
		t.Fatalf("err=%v leaked=%v", err, leaked)
	}
}

func TestSearchMovesOnAndRestsTheLimitedService(t *testing.T) {
	limited := serve(t, "tavily", 429, `{}`, "Retry-After", "120")
	good := serve(t, "firecrawl", 200, `{"data":{"web":[{"url":"https://go.dev/","title":"Go"}]}}`)
	base := time.Now()
	now = func() time.Time { return base }
	defer func() { now = time.Now }()
	settings := &config.WebSearchSettings{Order: []string{"tavily", "firecrawl"}}
	for i := 0; i < 2; i++ {
		out, err := New(settings).Search(context.Background(), "q", nil, tools.SandboxConfig{})
		if err != nil || out.Provider != "firecrawl" {
			t.Fatalf("out=%+v err=%v", out, err)
		}
		if skipped := len(out.Skipped); skipped != 1-i {
			t.Fatalf("search %d skipped %d services", i, skipped)
		}
	}
	base = base.Add(121 * time.Second)
	_, _ = New(settings).Search(context.Background(), "q", nil, tools.SandboxConfig{})
	if len(*limited) != 2 || len(*good) != 3 {
		t.Fatalf("limited asked %d times, good %d", len(*limited), len(*good))
	}
}

func TestSearchMovesOnWhenFilteredResultsAreEmpty(t *testing.T) {
	serve(t, "tavily", 200, `{"results":[{"url":"https://blocked.example/","title":"x"}]}`)
	serve(t, "firecrawl", 200, `{"data":{"web":[{"url":"https://go.dev/","title":"Go"}]}}`)
	filter := func(in []Result) []Result {
		if strings.Contains(in[0].URL, "blocked") {
			return nil
		}
		return in
	}
	out, err := New(&config.WebSearchSettings{Order: []string{"tavily", "firecrawl"}}).Search(context.Background(), "q", filter, tools.SandboxConfig{})
	if err != nil || out.Provider != "firecrawl" || ReasonOf(out.Skipped[0].Err) != ReasonNoResults {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestSearchReportsEveryFailure(t *testing.T) {
	serve(t, "tavily", 429, `{}`)
	serve(t, "firecrawl", 503, `{}`)
	_, err := New(&config.WebSearchSettings{Order: []string{"tavily", "firecrawl"}}).Search(context.Background(), "q", nil, tools.SandboxConfig{})
	if err == nil || !strings.Contains(err.Error(), "Tavily: rate limited") || !strings.Contains(err.Error(), "Firecrawl: service error (HTTP 503)") {
		t.Fatalf("err = %v", err)
	}
}

func TestSearchStopsWhenTheRunIsCancelled(t *testing.T) {
	seen := serve(t, "tavily", 200, `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(&config.WebSearchSettings{Order: []string{"exa", "tavily"}}).Search(ctx, "q", nil, tools.SandboxConfig{})
	if !errors.Is(err, context.Canceled) || len(*seen) != 0 {
		t.Fatalf("err=%v asked=%d", err, len(*seen))
	}
}

func TestSandboxAppliesToTheServiceItself(t *testing.T) {
	seen := serve(t, "tavily", 200, `{}`)
	for _, sandbox := range []tools.SandboxConfig{{NetworkDisabled: true}, {NetworkAllowDomains: []string{"example.com"}}} {
		_, err := New(nil).SearchWith(context.Background(), "tavily", "q", sandbox)
		if ReasonOf(err) != ReasonBlocked {
			t.Errorf("err = %v", err)
		}
	}
	if len(*seen) != 0 {
		t.Fatal("a blocked service was contacted")
	}
}

func TestOrderKeepsOnlyUsableServices(t *testing.T) {
	settings := &config.WebSearchSettings{Order: []string{"bocha", "exa", "unknown", "searxng", "exa", "zhipu"},
		Providers: map[string]config.WebSearchProviderSettings{"zhipu": {APIKey: "k"}}}
	if got := Order(settings); !reflect.DeepEqual(got, []string{"exa", "zhipu"}) {
		t.Fatalf("order = %v", got)
	}
	for _, s := range []*config.WebSearchSettings{nil, {}, {Order: []string{"bocha"}}} {
		if got := Order(s); !reflect.DeepEqual(got, []string{DefaultProvider}) {
			t.Fatalf("default order = %v", got)
		}
	}
}

func TestCustomEndpointAppliesOnlyWhileNothingIsEnabled(t *testing.T) {
	custom := "https://www.so.com/s"
	if got := CustomEndpoint(&config.WebSearchSettings{Endpoint: custom}); got != custom {
		t.Fatalf("got %q", got)
	}
	for _, s := range []*config.WebSearchSettings{nil, {Endpoint: "https://cn.bing.com/search"}, {Endpoint: custom, Order: []string{"exa"}}} {
		if got := CustomEndpoint(s); got != "" {
			t.Fatalf("got %q", got)
		}
	}
}

func TestLongSnippetsAreTrimmed(t *testing.T) {
	got := clean([]Result{{URL: "https://a.example/", Snippet: strings.Repeat("字", 900)}, {URL: "https://a.example/"}, {URL: "javascript:alert(1)"}})
	if len(got) != 1 || len([]rune(got[0].Snippet)) != maxSnippet+1 || got[0].Title != "a.example" {
		t.Fatalf("got %d results", len(got))
	}
}

func TestPrivateAddressesStayLocal(t *testing.T) {
	previous := lookupIP
	defer func() { lookupIP = previous }()
	lookupIP = func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "wiki.company.com":
			return []net.IP{net.ParseIP("10.1.2.3")}, nil
		case "unresolved.example.com":
			return nil, errors.New("no such host")
		}
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	for raw, want := range map[string]bool{
		"https://go.dev/doc":             true,
		"https://unresolved.example.com": true,
		"https://wiki.company.com/page":  false,
		"http://localhost:8080/":         false,
		"http://127.0.0.1/":              false,
		"http://[::1]/":                  false,
		"http://192.168.1.1/":            false,
		"http://100.64.0.1/":             false,
		"http://169.254.169.254/latest":  false,
		"http://intranet/":               false,
		"http://nas.local/":              false,
		"https://user:pass@go.dev/":      false,
	} {
		if got := PublicURL(context.Background(), raw); got != want {
			t.Errorf("PublicURL(%s) = %v", raw, got)
		}
	}
}
