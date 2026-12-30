package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/tools"
)

const (
	searchTimeout = 12 * time.Second
	readTimeout   = 30 * time.Second
	maxBodyBytes  = 4 << 20
	maxResults    = 10
	maxSnippet    = 400 // runes; some services return whole pages as "highlights"
	defaultRest   = time.Minute
	maxRest       = time.Hour
	appName       = "Niuma" // Keenable requires keyless callers to name their app
)

// Result is one hit. Snippet and Published are empty when a service has none.
type Result struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet,omitempty"`
	Published string `json:"published,omitempty"`
}

// Page is the readable text of one URL.
type Page struct {
	Title   string
	Content string
}

// Reason classifies a failure so the settings page and the model can say why a
// service was skipped.
type Reason string

const (
	ReasonKeyInvalid Reason = "key_invalid"
	ReasonLimited    Reason = "quota_or_rate_limit"
	ReasonNetwork    Reason = "network"
	ReasonBlocked    Reason = "blocked_by_sandbox"
	ReasonConfig     Reason = "not_configured"
	ReasonNoResults  Reason = "no_results"
	ReasonFailed     Reason = "service_error"
)

// Error never carries response text or request headers: either could echo a key.
type Error struct {
	Reason     Reason
	Status     int
	RetryAfter time.Duration
	Err        error // local causes only (sandbox, bad address)
}

func (e *Error) Error() string {
	text := map[Reason]string{
		ReasonKeyInvalid: "API key rejected",
		ReasonLimited:    "rate limited or out of quota",
		ReasonNetwork:    "unreachable or timed out",
		ReasonBlocked:    "blocked by sandbox settings",
		ReasonConfig:     "not configured",
		ReasonNoResults:  "no results",
		ReasonFailed:     "service error",
	}[e.Reason]
	if e.Err != nil {
		return text + ": " + e.Err.Error()
	}
	if e.Status != 0 && e.Status != http.StatusOK {
		return fmt.Sprintf("%s (HTTP %d)", text, e.Status)
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// ReasonOf classifies any error returned by this package.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ReasonFailed
}

// Attempt records a service that was tried and did not answer.
type Attempt struct {
	Provider string
	Err      error
}

// Outcome is a finished search. Results is empty when every service that
// responded had nothing.
type Outcome struct {
	Provider string
	Results  []Result
	Skipped  []Attempt
}

// Client runs searches with one settings snapshot.
type Client struct {
	settings *config.WebSearchSettings
	http     *http.Client
}

func New(settings *config.WebSearchSettings) *Client {
	if settings == nil {
		settings = &config.WebSearchSettings{}
	}
	return &Client{settings: settings, http: &http.Client{}}
}

// Search asks the enabled services in order and returns the first answer that
// still has results after filter.
func (c *Client) Search(ctx context.Context, query string, filter func([]Result) []Result, sandbox tools.SandboxConfig) (Outcome, error) {
	var out Outcome
	answered := false
	for _, slug := range c.rested(Order(c.settings)) {
		results, err := c.SearchWith(ctx, slug, query, sandbox)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err == nil {
			answered = true
			if filter != nil {
				results = filter(results)
			}
			if len(results) > 0 {
				out.Provider, out.Results = slug, results
				return out, nil
			}
			err = &Error{Reason: ReasonNoResults}
		}
		out.Skipped = append(out.Skipped, Attempt{slug, err})
	}
	if answered {
		return out, nil
	}
	parts := make([]string, 0, len(out.Skipped))
	for _, a := range out.Skipped {
		parts = append(parts, DisplayName(a.Provider)+": "+a.Err.Error())
	}
	return out, errors.New("web search failed: " + strings.Join(parts, "; "))
}

// SearchWith asks exactly one service.
func (c *Client) SearchWith(ctx context.Context, slug, query string, sandbox tools.SandboxConfig) ([]Result, error) {
	call, a, err := c.prepare(slug, sandbox)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	results, err := a.search(ctx, call, query)
	c.note(slug, err)
	if err != nil {
		return nil, err
	}
	return clean(results), nil
}

// ReadWith asks one service for the text of a page.
func (c *Client) ReadWith(ctx context.Context, slug, pageURL string, sandbox tools.SandboxConfig) (Page, error) {
	call, a, err := c.prepare(slug, sandbox)
	if err != nil {
		return Page{}, err
	}
	if a.read == nil {
		return Page{}, &Error{Reason: ReasonConfig}
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	page, err := a.read(ctx, call, pageURL)
	c.note(slug, err)
	if err == nil && strings.TrimSpace(page.Content) == "" {
		err = &Error{Reason: ReasonNoResults}
	}
	return page, err
}

// Reader returns the service chosen for page reading, or "" for reading locally.
func (c *Client) Reader() string {
	p, ok := Lookup(c.settings.Reader)
	if !ok || !p.CanRead || !configured(p, c.settings.Providers[p.Slug]) {
		return ""
	}
	return p.Slug
}

func (c *Client) prepare(slug string, sandbox tools.SandboxConfig) (*call, adapter, error) {
	p, ok := Lookup(slug)
	a, known := adapters[slug]
	account := c.settings.Providers[slug]
	if !ok || !known || !configured(p, account) {
		return nil, adapter{}, &Error{Reason: ReasonConfig}
	}
	client, err := tools.NetworkHTTPClient(c.http, sandbox)
	if err != nil {
		return nil, adapter{}, &Error{Reason: ReasonBlocked, Err: err}
	}
	key := strings.TrimSpace(account.APIKey)
	if key != "" {
		// Go only strips Authorization on a cross-host redirect, not x-api-key.
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return &call{client: client, sandbox: sandbox, key: key, baseURL: strings.TrimSpace(account.BaseURL)}, a, nil
}

// DisplayName is the English name used in tool output.
func DisplayName(slug string) string {
	if p, ok := Lookup(slug); ok {
		return p.NameEN
	}
	return slug
}

// Services that were just rate limited or unreachable rest for a while, so a
// run of searches does not wait for the same failure each time. Shared by every
// Client in the process because tools are rebuilt for each run.
var (
	restMu sync.Mutex
	rests  = map[string]time.Time{}
	now    = time.Now
)

func (c *Client) restKey(slug string) string {
	return slug + "\x00" + c.settings.Providers[slug].APIKey
}

func (c *Client) note(slug string, err error) {
	restMu.Lock()
	defer restMu.Unlock()
	if err == nil {
		delete(rests, c.restKey(slug))
		return
	}
	var e *Error
	if !errors.As(err, &e) || (e.Reason != ReasonLimited && e.Reason != ReasonNetwork) {
		return
	}
	rest := e.RetryAfter
	if rest <= 0 {
		rest = defaultRest
	}
	rests[c.restKey(slug)] = now().Add(min(rest, maxRest))
}

// rested moves resting services to the back. They stay as a last resort.
func (c *Client) rested(order []string) []string {
	restMu.Lock()
	defer restMu.Unlock()
	var ready, resting []string
	for _, slug := range order {
		if now().Before(rests[c.restKey(slug)]) {
			resting = append(resting, slug)
		} else {
			ready = append(ready, slug)
		}
	}
	return append(ready, resting...)
}

// call is one request's worth of context for an adapter.
type call struct {
	client  *http.Client
	sandbox tools.SandboxConfig
	key     string
	baseURL string
}

// do sends a request and returns the body of a 2xx response.
func (c *call) do(ctx context.Context, method, target string, headers map[string]string, body any) ([]byte, error) {
	if err := tools.CheckNetworkURL(target, c.sandbox); err != nil {
		return nil, &Error{Reason: ReasonBlocked, Err: err}
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, &Error{Reason: ReasonFailed}
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, &Error{Reason: ReasonConfig}
	}
	req.Header.Set("user-agent", "niuma/0.1")
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	for name, value := range headers {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &Error{Reason: ReasonNetwork}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, &Error{Reason: ReasonNetwork}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError(resp)
	}
	if len(data) > maxBodyBytes {
		return nil, &Error{Reason: ReasonFailed, Status: resp.StatusCode}
	}
	return data, nil
}

func statusError(resp *http.Response) *Error {
	e := &Error{Reason: ReasonFailed, Status: resp.StatusCode}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		e.Reason = ReasonKeyInvalid
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		e.Reason = ReasonLimited
		if seconds, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && seconds > 0 {
			e.RetryAfter = time.Duration(min(seconds, int(maxRest/time.Second))) * time.Second
		}
	}
	return e
}

// clean drops unusable and repeated hits and trims long snippets.
func clean(results []Result) []Result {
	seen := map[string]bool{}
	out := make([]Result, 0, len(results))
	for _, r := range results {
		r.URL = strings.TrimSpace(r.URL)
		u, err := url.Parse(r.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || seen[r.URL] {
			continue
		}
		seen[r.URL] = true
		if r.Title = oneLine(r.Title); r.Title == "" {
			r.Title = u.Host
		}
		r.Snippet = oneLine(r.Snippet)
		if runes := []rune(r.Snippet); len(runes) > maxSnippet {
			r.Snippet = string(runes[:maxSnippet]) + "…"
		}
		if r.Published = strings.TrimSpace(r.Published); len(r.Published) > 10 && r.Published[4] == '-' {
			r.Published = r.Published[:10]
		}
		out = append(out, r)
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// lookupIP is replaced in tests.
var lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// PublicURL reports whether a page address may be handed to a third-party
// reader. Addresses on this computer or a private network, and addresses with
// a user name or password in them, must be read locally.
func PublicURL(ctx context.Context, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		return publicIP(ip)
	}
	if !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".intranet", ".lan", ".home", ".corp", ".test", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := lookupIP(ctx, host)
	if err != nil {
		return true // proxy-only networks cannot resolve names; the reader can
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return false
		}
	}
	return true
}

func publicIP(ip net.IP) bool {
	shared := ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&0xc0 == 64 // 100.64.0.0/10
	return !(ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() || shared)
}
