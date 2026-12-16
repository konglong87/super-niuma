package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/super/freemodels"
	"github.com/konglong87/super-niuma/internal/super/gateway"
)

// desktopGateway hosts the model gateway inside the desktop process, so it
// runs while the app is open, like the rest of the local tooling.
type desktopGateway struct {
	once      sync.Once
	mu        sync.Mutex
	path      string
	workspace func() string
	server    *gateway.Server
	proxy     *gateway.Proxy
	store     *gateway.Store
}

// GatewayView is what the settings page shows. Key is shown to the local
// user only; it never leaves this computer.
type GatewayView struct {
	Settings  gateway.Settings   `json:"settings"`
	Status    gateway.Status     `json:"status"`
	BaseURL   string             `json:"base_url"`
	Routes    []gateway.Route    `json:"routes"`
	Groups    []gateway.Group    `json:"groups"`
	FreeFirst gateway.Group      `json:"free_first"`
	Recent    []gateway.Decision `json:"recent"`
	Requests  int                `json:"requests"`
	Failures  int                `json:"failures"`
}

func (g *desktopGateway) init(workspace func() string) {
	g.once.Do(func() {
		g.workspace = workspace
		g.path, _ = gateway.DefaultPath()
		if g.path != "" {
			g.store = &gateway.Store{Dir: filepath.Join(filepath.Dir(g.path), "gateway")}
		}
		g.proxy = &gateway.Proxy{
			Current: g.snapshot,
			// No overall timeout: streamed answers run as long as they need.
			Client: &http.Client{},
		}
		if g.store != nil {
			store := g.store
			// Losing a traffic line must never fail a request.
			g.proxy.OnRecord = func(d gateway.Decision) { _ = store.Append(d) }
		}
		g.server = &gateway.Server{Proxy: g.proxy}
	})
}

func (g *desktopGateway) routes() []gateway.Route {
	cwd := ""
	if g.workspace != nil {
		cwd = g.workspace()
	}
	return gateway.RoutesFromConfig(config.LoadForCWD(cwd))
}

func (g *desktopGateway) snapshot() (gateway.Snapshot, error) {
	if g.path == "" {
		return gateway.Snapshot{}, fmt.Errorf("gateway settings path is unknown")
	}
	s, err := gateway.Load(g.path)
	if err != nil {
		return gateway.Snapshot{}, err
	}
	return gateway.Snapshot{Settings: s, Routes: g.routes()}, nil
}

// start applies the stored settings once at launch.
func (g *desktopGateway) start(workspace func() string) {
	g.init(workspace)
	if s, err := gateway.Load(g.path); err == nil && s.Enabled {
		g.server.Apply(s)
	}
}

func (g *desktopGateway) stop() {
	if g.server != nil {
		g.server.Stop()
	}
}

func (g *desktopGateway) view() (GatewayView, error) {
	snap, err := g.snapshot()
	if err != nil {
		return GatewayView{}, err
	}
	recent, requests, failures := g.proxy.Recent()
	if len(recent) > 50 {
		recent = recent[:50]
	}
	port := snap.Settings.Port
	if port == 0 {
		port = gateway.DefaultPort
	}
	return GatewayView{
		Settings:  snap.Settings,
		Status:    g.server.Status(),
		BaseURL:   fmt.Sprintf("http://127.0.0.1:%d/v1", port),
		Routes:    snap.Routes,
		Groups:    gateway.Groups(snap.Settings, snap.Routes),
		FreeFirst: gateway.FreeFirst(snap.Routes, freeModelHosts()),
		Recent:    recent,
		Requests:  requests,
		Failures:  failures,
	}, nil
}

func (g *desktopGateway) save(text string, resetKey bool) (GatewayView, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	current, err := gateway.Load(g.path)
	if err != nil {
		return GatewayView{}, err
	}
	next := current
	if strings.TrimSpace(text) != "" {
		if err := json.Unmarshal([]byte(text), &next); err != nil {
			return GatewayView{}, fmt.Errorf("gateway settings are not valid JSON: %w", err)
		}
	}
	// The key is never set from the page: it is kept, or replaced on request.
	next.Key = current.Key
	if resetKey {
		next.Key = ""
	}
	saved, err := gateway.Save(g.path, next)
	if err != nil {
		return GatewayView{}, err
	}
	g.server.Apply(saved)
	return g.view()
}

// TrafficView is what the traffic page shows for one time range.
type TrafficView struct {
	Range     string             `json:"range"`
	Summary   gateway.Traffic    `json:"summary"`
	Decisions []gateway.Decision `json:"decisions"`
	Truncated bool               `json:"truncated,omitempty"`
}

const trafficListLimit = 300

func (g *desktopGateway) traffic(rangeKey string, now time.Time) (TrafficView, error) {
	var decisions []gateway.Decision
	switch rangeKey {
	case "live":
		decisions, _, _ = g.proxy.Recent()
	case "today", "7d", "30d":
		if g.store == nil {
			return TrafficView{}, fmt.Errorf("gateway traffic store is unavailable")
		}
		local := now.Local()
		since := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
		if rangeKey == "7d" {
			since = since.AddDate(0, 0, -6)
		} else if rangeKey == "30d" {
			since = since.AddDate(0, 0, -29)
		}
		var err error
		if decisions, err = g.store.Since(since, now); err != nil {
			return TrafficView{}, err
		}
	default:
		return TrafficView{}, fmt.Errorf("unknown traffic range %q", rangeKey)
	}
	view := TrafficView{Range: rangeKey, Summary: gateway.Summarize(decisions), Decisions: decisions}
	if len(view.Decisions) > trafficListLimit {
		view.Decisions, view.Truncated = view.Decisions[:trafficListLimit], true
	}
	if view.Decisions == nil {
		view.Decisions = []gateway.Decision{}
	}
	return view, nil
}

// freeModelHosts are the API hosts of the built-in free model catalog.
func freeModelHosts() map[string]struct{} {
	hosts := map[string]struct{}{}
	catalog, err := freemodels.Load()
	if err != nil {
		return hosts
	}
	for _, p := range catalog.Providers {
		if u, err := url.Parse(p.BaseURL); err == nil {
			hosts[strings.ToLower(u.Hostname())] = struct{}{}
		}
	}
	return hosts
}

// GetGateway returns the gateway settings, status, groups and recent traffic.
func (a *app) GetGateway() (GatewayView, error) {
	a.gateway.init(a.currentWorkspace)
	return a.gateway.view()
}

// SaveGateway stores the settings sent by the page (JSON of gateway.Settings
// without the key) and starts, moves or stops the listener to match.
func (a *app) SaveGateway(settingsJSON string) (GatewayView, error) {
	a.gateway.init(a.currentWorkspace)
	return a.gateway.save(settingsJSON, false)
}

// GetGatewayTraffic returns routing decisions and their summary for a range:
// "live" (since the app started), "today", "7d" or "30d".
func (a *app) GetGatewayTraffic(rangeKey string) (TrafficView, error) {
	a.gateway.init(a.currentWorkspace)
	return a.gateway.traffic(rangeKey, time.Now())
}

// ResetGatewayKey replaces the gateway key; agents must use the new one.
func (a *app) ResetGatewayKey() (GatewayView, error) {
	a.gateway.init(a.currentWorkspace)
	return a.gateway.save("", true)
}

func (a *app) currentWorkspace() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Workspace
}
