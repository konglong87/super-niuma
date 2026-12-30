package websearch

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// adapter turns one service's API into Results and Pages. read is nil when the
// service cannot read pages.
type adapter struct {
	search func(ctx context.Context, c *call, query string) ([]Result, error)
	read   func(ctx context.Context, c *call, pageURL string) (Page, error)
}

// Service addresses. Tests replace them.
var endpoints = map[string]string{
	"bing-cn":   "https://cn.bing.com",
	"exa":       "https://mcp.exa.ai",
	"anysearch": "https://api.anysearch.com",
	"parallel":  "https://search.parallel.ai",
	"keenable":  "https://api.keenable.ai",
	"firecrawl": "https://api.firecrawl.dev",
	"tavily":    "https://api.tavily.com",
	"bocha":     "https://api.bocha.cn",
	"zhipu":     "https://open.bigmodel.cn",
}

var adapters = map[string]adapter{
	"bing-cn":   {search: bingSearch},
	"exa":       {search: exaSearch, read: exaRead},
	"anysearch": {search: anySearch, read: anyRead},
	"parallel":  {search: parallelSearch, read: parallelRead},
	"keenable":  {search: keenableSearch, read: keenableRead},
	"firecrawl": {search: firecrawlSearch, read: firecrawlRead},
	"tavily":    {search: tavilySearch, read: tavilyRead},
	"bocha":     {search: bochaSearch},
	"zhipu":     {search: zhipuSearch},
	"searxng":   {search: searxngSearch},
}

func bearer(key string) string {
	if key == "" {
		return ""
	}
	return "Bearer " + key
}

func (c *call) postJSON(ctx context.Context, target string, headers map[string]string, body, out any) error {
	data, err := c.do(ctx, http.MethodPost, target, headers, body)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil {
		return &Error{Reason: ReasonFailed}
	}
	return nil
}

// mcpTool calls one tool of a hosted MCP server with a single stateless
// request and returns the text it answers with. Exa, Parallel and AnySearch
// publish their key-free access only this way.
func (c *call) mcpTool(ctx context.Context, target string, headers map[string]string, tool string, arguments map[string]any) (string, error) {
	h := map[string]string{"accept": "application/json, text/event-stream"}
	for name, value := range headers {
		h[name] = value
	}
	data, err := c.do(ctx, http.MethodPost, target, h, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": arguments},
	})
	if err != nil {
		return "", err
	}
	var reply struct {
		Result *struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(ssePayload(data), &reply) != nil {
		return "", &Error{Reason: ReasonFailed}
	}
	if reply.Error != nil {
		return "", messageError(reply.Error.Message)
	}
	if reply.Result == nil {
		return "", &Error{Reason: ReasonFailed}
	}
	var parts []string
	for _, item := range reply.Result.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if reply.Result.IsError {
		return "", messageError(text)
	}
	return text, nil
}

// ssePayload returns the last data event of a text/event-stream reply, or the
// body itself when it is plain JSON.
func ssePayload(body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if bytes.HasPrefix(trimmed, []byte("{")) {
		return trimmed
	}
	var payload []byte
	for _, line := range bytes.Split(trimmed, []byte("\n")) {
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			payload = bytes.TrimSpace(data)
		}
	}
	return payload
}

// messageError classifies a failure that a service reports as text with HTTP
// 200. The text itself is dropped.
func messageError(message string) *Error {
	lower := strings.ToLower(message)
	for _, hint := range []string{"rate limit", "rate-limit", "quota", "too many requests", "insufficient", "exhausted"} {
		if strings.Contains(lower, hint) {
			return &Error{Reason: ReasonLimited}
		}
	}
	for _, hint := range []string{"api key", "api_key", "unauthorized", "authentication"} {
		if strings.Contains(lower, hint) {
			return &Error{Reason: ReasonKeyInvalid}
		}
	}
	return &Error{Reason: ReasonFailed}
}

// Bing China: the results page.

var (
	bingItemRE    = regexp.MustCompile(`(?is)<li class="b_algo"`)
	bingTitleRE   = regexp.MustCompile(`(?is)<h2[^>]*>.*?<a\s[^>]*?\bhref="([^"]+)"[^>]*>(.*?)</a>`)
	bingSnippetRE = regexp.MustCompile(`(?is)<p[^>]*>(.*?)</p>`)
	tagRE         = regexp.MustCompile(`(?s)<[^>]+>`)
)

func bingSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	body, err := c.do(ctx, http.MethodGet, endpoints["bing-cn"]+"/search?"+url.Values{"q": {query}}.Encode(), nil, nil)
	if err != nil {
		return nil, err
	}
	return parseBing(string(body)), nil
}

// parseBing reads each result block once. A block links to its page twice, from
// the site name line and from the heading; only the heading has the title.
func parseBing(page string) []Result {
	var results []Result
	blocks := bingItemRE.Split(page, -1)
	for _, block := range blocks[1:] {
		title := bingTitleRE.FindStringSubmatchIndex(block)
		if title == nil {
			continue
		}
		r := Result{URL: bingTarget(html.UnescapeString(block[title[2]:title[3]])), Title: plainText(block[title[4]:title[5]])}
		if snippet := bingSnippetRE.FindStringSubmatch(block[title[1]:]); snippet != nil {
			r.Snippet = plainText(snippet[1])
		}
		results = append(results, r)
	}
	return results
}

// bingTarget unwraps the /ck/a click-tracking link Bing sometimes uses, whose u
// parameter is "a1" plus the base64url of the real address.
func bingTarget(href string) string {
	u, err := url.Parse(href)
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), "bing.com") {
		return href
	}
	encoded, ok := strings.CutPrefix(u.Query().Get("u"), "a1")
	if !ok {
		return href
	}
	target, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil || !utf8.Valid(target) {
		return href
	}
	return string(target)
}

func plainText(fragment string) string {
	// Highlight tags sit inside words, so they vanish instead of adding spaces.
	return oneLine(html.UnescapeString(tagRE.ReplaceAllString(fragment, "")))
}

// Exa: hosted MCP server; a key goes in x-api-key.

func exaSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	text, err := c.mcpTool(ctx, endpoints["exa"]+"/mcp", map[string]string{"x-api-key": c.key}, "web_search_exa",
		map[string]any{"query": query, "objective": query, "numResults": maxResults})
	if err != nil {
		return nil, err
	}
	results := parseExa(text)
	if len(results) == 0 && strings.Contains(strings.ToLower(text), "rate limit") {
		return nil, &Error{Reason: ReasonLimited}
	}
	return results, nil
}

var exaItemRE = regexp.MustCompile(`(?m)^Title: (.*)\nURL: (\S+)\n`)

func parseExa(text string) []Result {
	items := exaItemRE.FindAllStringSubmatchIndex(text, -1)
	var results []Result
	for i, m := range items {
		end := len(text)
		if i+1 < len(items) {
			end = items[i+1][0]
		}
		r := Result{Title: text[m[2]:m[3]], URL: text[m[4]:m[5]]}
		head, highlights, _ := strings.Cut(text[m[1]:end], "Highlights:\n")
		for _, line := range strings.Split(head, "\n") {
			if date, ok := strings.CutPrefix(line, "Published: "); ok && date != "N/A" {
				r.Published = date
			}
		}
		r.Snippet = strings.TrimSuffix(strings.TrimSpace(highlights), "---")
		results = append(results, r)
	}
	return results
}

func exaRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	text, err := c.mcpTool(ctx, endpoints["exa"]+"/mcp", map[string]string{"x-api-key": c.key}, "web_fetch_exa",
		map[string]any{"urls": []string{pageURL}, "maxCharacters": 40000})
	return Page{Content: text}, err
}

// AnySearch: JSON-RPC endpoint; search answers in Markdown, extract in JSON.

var anyItemRE = regexp.MustCompile(`(?m)^### \d+\. (.*)$`)

func anySearch(ctx context.Context, c *call, query string) ([]Result, error) {
	text, err := c.mcpTool(ctx, endpoints["anysearch"]+"/mcp", map[string]string{"authorization": bearer(c.key)}, "search",
		map[string]any{"query": query, "max_results": maxResults})
	if err != nil {
		return nil, err
	}
	return parseAnySearch(text), nil
}

func parseAnySearch(text string) []Result {
	text, _, _ = strings.Cut(text, "\n```yaml") // trailing request metadata
	items := anyItemRE.FindAllStringSubmatchIndex(text, -1)
	var results []Result
	for i, m := range items {
		end := len(text)
		if i+1 < len(items) {
			end = items[i+1][0]
		}
		r := Result{Title: text[m[2]:m[3]]}
		var snippet []string
		for _, line := range strings.Split(text[m[1]:end], "\n") {
			line = strings.TrimPrefix(strings.TrimSpace(line), "- ")
			if value, ok := strings.CutPrefix(line, "**URL**: "); ok {
				r.URL = value
			} else if value, ok := strings.CutPrefix(line, "**Published**: "); ok {
				r.Published = value
			} else if line != "" {
				snippet = append(snippet, line)
			}
		}
		r.Snippet = strings.Join(snippet, " ")
		results = append(results, r)
	}
	return results
}

func anyRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	text, err := c.mcpTool(ctx, endpoints["anysearch"]+"/mcp", map[string]string{"authorization": bearer(c.key)}, "extract",
		map[string]any{"url": pageURL})
	if err != nil {
		return Page{}, err
	}
	var page struct{ Title, Content string }
	if json.Unmarshal([]byte(text), &page) != nil {
		return Page{Content: text}, nil
	}
	return Page{Title: page.Title, Content: page.Content}, nil
}

// Parallel: hosted MCP server that answers with JSON text.

type parallelReply struct {
	Results []struct {
		URL         string   `json:"url"`
		Title       string   `json:"title"`
		PublishDate string   `json:"publish_date"`
		Excerpts    []string `json:"excerpts"`
		FullContent string   `json:"full_content"`
	} `json:"results"`
}

func (c *call) parallel(ctx context.Context, tool string, arguments map[string]any) (parallelReply, error) {
	var reply parallelReply
	text, err := c.mcpTool(ctx, endpoints["parallel"]+"/mcp", map[string]string{"authorization": bearer(c.key)}, tool, arguments)
	if err != nil {
		return reply, err
	}
	if json.Unmarshal([]byte(text), &reply) != nil {
		return reply, &Error{Reason: ReasonFailed}
	}
	return reply, nil
}

func parallelSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	reply, err := c.parallel(ctx, "web_search", map[string]any{"objective": query, "search_queries": []string{query}})
	var results []Result
	for _, r := range reply.Results {
		results = append(results, Result{Title: r.Title, URL: r.URL, Published: r.PublishDate, Snippet: strings.Join(r.Excerpts, " ")})
	}
	return results, err
}

func parallelRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	reply, err := c.parallel(ctx, "web_fetch", map[string]any{"urls": []string{pageURL}, "full_content": true})
	if err != nil || len(reply.Results) == 0 {
		return Page{}, err
	}
	r := reply.Results[0]
	if r.FullContent == "" {
		r.FullContent = strings.Join(r.Excerpts, "\n\n")
	}
	return Page{Title: r.Title, Content: r.FullContent}, nil
}

// Keenable: REST; the /public paths are the key-free tier.

func (c *call) keenable(ctx context.Context, path string, body, out any) error {
	headers := map[string]string{"x-api-key": c.key}
	if c.key == "" {
		path += "/public"
		headers["x-keenable-title"] = appName
	}
	return c.postJSON(ctx, endpoints["keenable"]+path, headers, body, out)
}

func keenableSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	var reply struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Snippet     string `json:"snippet"`
			PublishedAt string `json:"published_at"`
		} `json:"results"`
	}
	err := c.keenable(ctx, "/v1/search", map[string]any{"query": query}, &reply)
	var results []Result
	for _, r := range reply.Results {
		results = append(results, Result{Title: r.Title, URL: r.URL, Snippet: r.Snippet, Published: r.PublishedAt})
	}
	return results, err
}

func keenableRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	var reply struct {
		Results []Page `json:"results"`
	}
	err := c.keenable(ctx, "/v1/fetch", map[string]any{"urls": []string{pageURL}}, &reply)
	if err != nil || len(reply.Results) == 0 {
		return Page{}, err
	}
	return reply.Results[0], nil
}

// Firecrawl: REST; without a key the authorization header is simply absent.

func firecrawlSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	var reply struct {
		Data struct {
			Web []struct{ URL, Title, Description string } `json:"web"`
		} `json:"data"`
	}
	err := c.postJSON(ctx, endpoints["firecrawl"]+"/v2/search", map[string]string{"authorization": bearer(c.key)},
		map[string]any{"query": query, "limit": maxResults}, &reply)
	var results []Result
	for _, r := range reply.Data.Web {
		results = append(results, Result{Title: r.Title, URL: r.URL, Snippet: r.Description})
	}
	return results, err
}

func firecrawlRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	var reply struct {
		Data struct {
			Markdown string
			Metadata struct {
				Title any `json:"title"` // a string, or a list when the page has several
			}
		}
	}
	err := c.postJSON(ctx, endpoints["firecrawl"]+"/v2/scrape", map[string]string{"authorization": bearer(c.key)},
		map[string]any{"url": pageURL, "formats": []string{"markdown"}}, &reply)
	title, _ := reply.Data.Metadata.Title.(string)
	return Page{Title: title, Content: reply.Data.Markdown}, err
}

// Tavily: REST; key-free access is requested with a header.

func (c *call) tavily(ctx context.Context, path string, body, out any) error {
	headers := map[string]string{"authorization": bearer(c.key)}
	if c.key == "" {
		headers["x-tavily-access-mode"] = "keyless"
	}
	return c.postJSON(ctx, endpoints["tavily"]+path, headers, body, out)
}

func tavilySearch(ctx context.Context, c *call, query string) ([]Result, error) {
	var reply struct {
		Results []struct {
			Title         string `json:"title"`
			URL           string `json:"url"`
			Content       string `json:"content"`
			PublishedDate string `json:"published_date"`
		} `json:"results"`
	}
	err := c.tavily(ctx, "/search", map[string]any{"query": query, "max_results": maxResults}, &reply)
	var results []Result
	for _, r := range reply.Results {
		results = append(results, Result{Title: r.Title, URL: r.URL, Snippet: r.Content, Published: r.PublishedDate})
	}
	return results, err
}

func tavilyRead(ctx context.Context, c *call, pageURL string) (Page, error) {
	var reply struct {
		Results []struct {
			RawContent string `json:"raw_content"`
		} `json:"results"`
	}
	err := c.tavily(ctx, "/extract", map[string]any{"urls": []string{pageURL}}, &reply)
	if err != nil || len(reply.Results) == 0 {
		return Page{}, err
	}
	return Page{Content: reply.Results[0].RawContent}, nil
}

// Bocha: REST. The hits sit in data.webPages.value; code repeats the status.

func bochaSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	var reply struct {
		Data struct {
			WebPages struct {
				Value []struct{ Name, URL, Snippet, Summary, DatePublished string }
			}
		}
	}
	err := c.postJSON(ctx, endpoints["bocha"]+"/v1/web-search", map[string]string{"authorization": bearer(c.key)},
		map[string]any{"query": query, "summary": true, "count": maxResults}, &reply)
	var results []Result
	for _, r := range reply.Data.WebPages.Value {
		if r.Summary == "" {
			r.Summary = r.Snippet
		}
		results = append(results, Result{Title: r.Name, URL: r.URL, Snippet: r.Summary, Published: r.DatePublished})
	}
	return results, err
}

// Zhipu: REST. The API caps a query at 70 characters.

func zhipuSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	if runes := []rune(query); len(runes) > 70 {
		query = string(runes[:70])
	}
	var reply struct {
		SearchResult []struct {
			Title       string `json:"title"`
			Link        string `json:"link"`
			Content     string `json:"content"`
			PublishDate string `json:"publish_date"`
		} `json:"search_result"`
	}
	err := c.postJSON(ctx, endpoints["zhipu"]+"/api/paas/v4/web_search", map[string]string{"authorization": bearer(c.key)},
		map[string]any{"search_query": query, "search_engine": "search_std", "search_intent": false, "count": maxResults}, &reply)
	var results []Result
	for _, r := range reply.SearchResult {
		results = append(results, Result{Title: r.Title, URL: r.Link, Snippet: r.Content, Published: r.PublishDate})
	}
	return results, err
}

// SearXNG: the user's own instance.

func searxngSearch(ctx context.Context, c *call, query string) ([]Result, error) {
	base, err := url.Parse(c.baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, &Error{Reason: ReasonConfig}
	}
	base.Path = strings.TrimSuffix(strings.TrimSuffix(base.Path, "/"), "/search") + "/search"
	base.RawQuery = url.Values{"q": {query}, "format": {"json"}}.Encode()
	data, err := c.do(ctx, http.MethodGet, base.String(), nil, nil)
	if err != nil {
		if e, ok := err.(*Error); ok && e.Status == http.StatusForbidden {
			e.Reason = ReasonConfig // the instance has its JSON format turned off
		}
		return nil, err
	}
	var reply struct {
		Results []struct{ Title, URL, Content, PublishedDate string }
	}
	if json.Unmarshal(data, &reply) != nil {
		return nil, &Error{Reason: ReasonConfig}
	}
	var results []Result
	for _, r := range reply.Results {
		results = append(results, Result{Title: r.Title, URL: r.URL, Snippet: r.Content, Published: r.PublishedDate})
	}
	return results, nil
}
