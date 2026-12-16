package gateway

import (
	"sort"
	"strings"
)

// Traffic sums up a set of routing decisions for the traffic view.
type Traffic struct {
	Requests     int          `json:"requests"`
	Rerouted     int          `json:"rerouted"`
	Failed       int          `json:"failed"`
	InputTokens  int          `json:"input_tokens"`
	OutputTokens int          `json:"output_tokens"`
	AverageMS    int64        `json:"average_ms"`
	Agents       []AgentCount `json:"agents"`
	Routes       []RouteCount `json:"routes"`
}

type AgentCount struct {
	Agent    string `json:"agent"`
	Requests int    `json:"requests"`
	Failed   int    `json:"failed"`
}

// RouteCount tells how often a route answered and how often it failed or
// was skipped while cooling down on the way to another one.
type RouteCount struct {
	Route        string `json:"route"`
	Answered     int    `json:"answered"`
	Failed       int    `json:"failed"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

func failed(d Decision) bool { return d.Status == 0 || d.Status >= 400 }

// Summarize counts decisions, busiest agents and routes first.
func Summarize(decisions []Decision) Traffic {
	t := Traffic{Agents: []AgentCount{}, Routes: []RouteCount{}}
	agents := map[string]*AgentCount{}
	routes := map[string]*RouteCount{}
	route := func(name string) *RouteCount {
		if routes[name] == nil {
			routes[name] = &RouteCount{Route: name}
		}
		return routes[name]
	}
	var totalMS int64
	for _, d := range decisions {
		t.Requests++
		totalMS += d.MS
		t.InputTokens += d.InputTokens
		t.OutputTokens += d.OutputTokens
		if d.Rerouted {
			t.Rerouted++
		}
		if failed(d) {
			t.Failed++
		}
		name := d.Agent
		if name == "" {
			name = "unknown"
		}
		if agents[name] == nil {
			agents[name] = &AgentCount{Agent: name}
		}
		agents[name].Requests++
		if failed(d) {
			agents[name].Failed++
		}
		for _, a := range d.Attempts {
			switch {
			case a.Route == d.Route && !failed(d):
				r := route(a.Route)
				r.Answered++
				r.InputTokens += d.InputTokens
				r.OutputTokens += d.OutputTokens
			case a.Reason != "" && !strings.HasPrefix(a.Reason, "skipped: speaks") && !strings.HasPrefix(a.Reason, "skipped: route is missing"):
				route(a.Route).Failed++
			}
		}
	}
	if t.Requests > 0 {
		t.AverageMS = totalMS / int64(t.Requests)
	}
	for _, a := range agents {
		t.Agents = append(t.Agents, *a)
	}
	for _, r := range routes {
		t.Routes = append(t.Routes, *r)
	}
	sort.Slice(t.Agents, func(i, j int) bool {
		return t.Agents[i].Requests > t.Agents[j].Requests || t.Agents[i].Requests == t.Agents[j].Requests && t.Agents[i].Agent < t.Agents[j].Agent
	})
	sort.Slice(t.Routes, func(i, j int) bool {
		a, b := t.Routes[i], t.Routes[j]
		return a.Answered+a.Failed > b.Answered+b.Failed || a.Answered+a.Failed == b.Answered+b.Failed && a.Route < b.Route
	})
	return t
}
