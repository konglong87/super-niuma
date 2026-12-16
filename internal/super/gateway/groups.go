// Package gateway turns the provider routes a user already configured (the
// primary model plus the fallback chain) into route groups, and serves them to
// other agents on this computer through a loopback, OpenAI-compatible proxy.
//
// Requests are forwarded as they are: the caller's messages, tools and
// parameters reach the provider untouched; only "model" is rewritten to the
// chosen route's model. A group tries its members in order and moves on only
// before any response byte reached the caller, mirroring the agent's own
// fallback rules. Only keys the user configured are used; nothing here signs
// in to subscriptions or imitates another vendor's client.
package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/konglong87/super-niuma/internal/config"
)

const (
	// DefaultPort is the fixed loopback port other agents point at.
	DefaultPort = 15721
	// DefaultGroupID is the built-in group: every configured route, in the
	// order the agent itself uses them.
	DefaultGroupID = "never-stuck"
	// FreeFirstGroupID is the template that puts free catalog providers first.
	FreeFirstGroupID = "free-first"
	defaultCooldown  = 60
)

// Protocol a route speaks upstream, as resolved from its provider settings.
const (
	ProtocolChat      = string(config.ProviderProtocolOpenAIChatCompletions)
	ProtocolResponses = string(config.ProviderProtocolOpenAIResponses)
	ProtocolAnthropic = string(config.ProviderProtocolAnthropicMessages)
)

// Route is one configured provider entry: the primary model or a fallback.
type Route struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	Primary  bool   `json:"primary,omitempty"`
	apiKey   string
	// provider is the configured entry, used to build a converting client
	// for Anthropic Messages callers on OpenAI-compatible routes.
	provider config.ProviderConfig
}

// Group is an ordered list of route names.
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
	// Disabled members keep their place in the order but are skipped.
	Disabled []string `json:"disabled,omitempty"`
	// Builtin groups are derived from the settings on every read and are
	// never stored.
	Builtin bool `json:"builtin,omitempty"`
}

// Settings is the stored gateway configuration (~/.niuma/gateway.json).
type Settings struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port,omitempty"`
	Key     string `json:"key,omitempty"`
	// CooldownSeconds skips a failed route for this long (0 turns it off).
	// A provider's Retry-After wins when it asks for longer.
	CooldownSeconds *int `json:"cooldown_seconds,omitempty"`
	// FirstByteTimeoutSeconds gives up on a route that has not answered
	// within this time and tries the next one (0 waits).
	FirstByteTimeoutSeconds int     `json:"first_byte_timeout_seconds,omitempty"`
	Groups                  []Group `json:"groups,omitempty"`
}

func (s Settings) port() int {
	if s.Port > 0 && s.Port < 65536 {
		return s.Port
	}
	return DefaultPort
}

func (s Settings) cooldown() int {
	if s.CooldownSeconds == nil {
		return defaultCooldown
	}
	return max(*s.CooldownSeconds, 0)
}

// RoutesFromConfig lists the configured routes in the agent's own order.
func RoutesFromConfig(cfg config.Config) []Route {
	var routes []Route
	if base := strings.TrimSpace(cfg.BaseURL); base != "" {
		name := strings.TrimSpace(cfg.SelectedProvider)
		if name == "" {
			name = "primary"
		}
		routes = append(routes, newRoute(name, config.ProviderConfig{
			Name: name, Type: cfg.Provider, Protocol: cfg.ProviderProtocol, BaseURL: base, APIKey: cfg.APIKey,
			AuthToken: cfg.AuthToken, Model: firstNonEmpty(cfg.SelectedProviderModel, cfg.Settings.Model), Responses: cfg.Responses,
		}, true))
	}
	seen := map[string]bool{}
	for _, r := range routes {
		seen[r.Name] = true
	}
	for i, p := range cfg.FallbackProviders {
		name := p.FallbackRouteName(i)
		if seen[name] || strings.TrimSpace(p.BaseURL) == "" {
			continue
		}
		seen[name] = true
		routes = append(routes, newRoute(name, p, false))
	}
	return routes
}

func newRoute(name string, p config.ProviderConfig, primary bool) Route {
	kind := p.Type
	if strings.TrimSpace(kind) == "" {
		kind = "anthropic"
	}
	p.Type = kind
	resolved, err := config.ResolveProviderProtocol(kind, p.Protocol, p.Responses)
	proto := ""
	if err == nil {
		proto = string(resolved.Protocol)
	}
	return Route{
		Name: name, Model: strings.TrimSpace(p.Model), BaseURL: strings.TrimRight(strings.TrimSpace(p.BaseURL), "/"),
		Protocol: proto, Primary: primary, apiKey: firstNonEmpty(p.APIKey, p.AuthToken), provider: p,
	}
}

// Groups returns the built-in group first, then the stored groups with
// members that no longer exist dropped.
func Groups(s Settings, routes []Route) []Group {
	known := map[string]bool{}
	all := make([]string, 0, len(routes))
	for _, r := range routes {
		known[r.Name] = true
		all = append(all, r.Name)
	}
	out := []Group{{ID: DefaultGroupID, Name: "永不卡住", Members: all, Builtin: true}}
	for _, g := range s.Groups {
		if g.ID == DefaultGroupID {
			continue
		}
		members := make([]string, 0, len(g.Members))
		for _, m := range g.Members {
			if known[m] {
				members = append(members, m)
			}
		}
		var disabled []string
		for _, m := range g.Disabled {
			if known[m] {
				disabled = append(disabled, m)
			}
		}
		out = append(out, Group{ID: g.ID, Name: g.Name, Members: members, Disabled: disabled})
	}
	return out
}

// FreeFirst orders routes whose host is a free catalog provider first.
func FreeFirst(routes []Route, freeHosts map[string]struct{}) Group {
	var free, rest []string
	for _, r := range routes {
		if _, ok := freeHosts[hostOf(r.BaseURL)]; ok {
			free = append(free, r.Name)
		} else {
			rest = append(rest, r.Name)
		}
	}
	return Group{ID: FreeFirstGroupID, Name: "免费优先", Members: append(free, rest...)}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Validate checks group ids and names before saving.
func (s Settings) Validate() error {
	if s.Port != 0 && (s.Port < 1024 || s.Port > 65535) {
		return fmt.Errorf("port %d must be between 1024 and 65535", s.Port)
	}
	if s.FirstByteTimeoutSeconds < 0 {
		return errors.New("first byte timeout cannot be negative")
	}
	seen := map[string]bool{DefaultGroupID: true}
	for _, g := range s.Groups {
		id := strings.TrimSpace(g.ID)
		if id == "" || strings.ContainsAny(id, " /\t\n") {
			return fmt.Errorf("group id %q must be non-empty without spaces or slashes", g.ID)
		}
		if seen[id] {
			return fmt.Errorf("group id %q is used twice", id)
		}
		seen[id] = true
		if strings.TrimSpace(g.Name) == "" {
			return fmt.Errorf("group %q needs a name", id)
		}
	}
	return nil
}

// DefaultPath is ~/.niuma/gateway.json.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".niuma", "gateway.json"), nil
}

// Load reads the settings; a missing file is an empty, disabled gateway.
func Load(path string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("gateway: decode %s: %w", path, err)
	}
	return s, nil
}

// Save writes the settings with owner-only permissions, creating a key when
// there is none yet.
func Save(path string, s Settings) (Settings, error) {
	if err := s.Validate(); err != nil {
		return s, err
	}
	if s.Key == "" {
		key, err := NewKey()
		if err != nil {
			return s, err
		}
		s.Key = key
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return s, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return s, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return s, err
	}
	return s, os.Rename(tmp, path)
}

// NewKey returns a random gateway key.
func NewKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "nm-gw-" + hex.EncodeToString(b), nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
