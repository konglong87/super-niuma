package httpapi

import (
	"net/http"
	"strings"

	"github.com/konglong87/super-niuma/internal/super/workorder"
)

type routeKind uint8

const (
	routeUnknown routeKind = iota
	routeStatus
	routeCollection
	routeOrder
	routeCancel
	// Bot-team routes; keep them last (see isTeamRoute).
	routeBots
	routeBot
	routeBotEnable
	routeBotDisable
	routeTasks
	routeTask
	routeTaskEvents
	routeTaskAssignments
	routeTaskArtifacts
	routeTaskHandoffs
	routeTaskHandoff
	routePrompts
	routePrompt
	routePromptEnable
	routePromptDisable
	routeMemories
	routeMemory
	routeMemoryApprove
	routeMemoryReject
	routeMemoryArchive
)

type route struct {
	kind  routeKind
	scope string
	id    string
	allow string
}

func matchRoute(r *http.Request) route {
	path := r.URL.Path
	// No redirects, cleaning, encoded aliases, extra segments, or trailing slashes.
	if r.URL.RawPath != "" || r.URL.EscapedPath() != path {
		return route{}
	}
	switch path {
	case statusPath:
		return route{kind: routeStatus, allow: http.MethodGet}
	case collectionPath:
		return route{kind: routeCollection, allow: "GET, POST"}
	}
	if rest, ok := strings.CutPrefix(path, scopesPath+"/"); ok {
		return matchTeamRoute(rest)
	}
	rest, ok := strings.CutPrefix(path, collectionPath+"/")
	if !ok {
		return route{}
	}
	parts := strings.Split(rest, "/")
	if parts[0] == "" || parts[0] == "." || parts[0] == ".." {
		return route{}
	}
	if len(parts) == 1 {
		return route{kind: routeOrder, id: parts[0], allow: http.MethodGet}
	}
	if len(parts) == 2 && parts[1] == "cancel" {
		return route{kind: routeCancel, id: parts[0], allow: http.MethodPost}
	}
	return route{}
}

func (h *handler) dispatch(w http.ResponseWriter, r *http.Request) response {
	route := matchRoute(r)
	if route.kind == routeUnknown {
		return failure(codeNotFound)
	}
	if !methodAllowed(route, r.Method) {
		result := failure(codeMethod)
		result.allow = route.allow
		return result
	}
	if isTeamRoute(route.kind) {
		return h.team(w, r, route)
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		return failure(codeInvalidRequest)
	}
	if r.Method == http.MethodPost {
		return h.mutate(w, r, route)
	}
	body, code := readBody(w, r)
	if code != "" {
		return failure(code)
	}
	if len(body) != 0 {
		return failure(codeInvalidRequest)
	}
	return h.read(r, route)
}

func methodAllowed(route route, method string) bool {
	for _, allowed := range strings.Split(route.allow, ", ") {
		if method == allowed {
			return true
		}
	}
	return false
}

func (h *handler) read(r *http.Request, route route) response {
	switch route.kind {
	case routeStatus:
		return response{status: http.StatusOK, body: struct {
			Name              string `json:"name"`
			Mode              string `json:"mode"`
			ExecutionEnabled  bool   `json:"execution_enabled"`
			LLMRoutingEnabled bool   `json:"llm_routing_enabled"`
		}{Name: applicationName, Mode: intakeMode}}
	case routeCollection:
		orders, err := h.service.List(r.Context())
		if err != nil {
			return serviceFailure(err)
		}
		return response{status: http.StatusOK, body: struct {
			Items []workorder.WorkOrder `json:"items"`
		}{Items: orders}}
	default:
		order, err := h.service.Get(r.Context(), route.id)
		if err != nil {
			return serviceFailure(err)
		}
		return response{status: http.StatusOK, body: order}
	}
}

func (h *handler) mutate(w http.ResponseWriter, r *http.Request, route route) response {
	if !jsonContentType(r) {
		return failure(codeMedia)
	}
	body, code := readBody(w, r)
	if code != "" {
		return failure(code)
	}
	fields, ok := decodeObject(body)
	if !ok {
		return failure(codeInvalidRequest)
	}
	if route.kind == routeCancel {
		if len(fields) != 0 {
			return failure(codeInvalidRequest)
		}
		order, err := h.service.Cancel(r.Context(), route.id)
		if err != nil {
			return serviceFailure(err)
		}
		return response{status: http.StatusOK, body: order}
	}
	input, ok := decodeInput(fields)
	if !ok {
		return failure(codeInvalidRequest)
	}
	key, ok := singleHeader(r, IdempotencyHeader)
	if !ok {
		return failure(codeInvalidInput)
	}
	order, created, err := h.service.Create(r.Context(), key, input)
	if err != nil {
		return serviceFailure(err)
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	return response{status: status, body: order}
}
