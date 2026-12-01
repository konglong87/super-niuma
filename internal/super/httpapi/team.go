package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// Bot-team routes live under /api/super/v1/scopes/{scope}/. The API is the
// trusted loopback operator, so it acts as the scope's own principal
// (owner == scope, as platform.json requires).
const scopesPath = APIPrefix + "/scopes"

// Team is the bot-team surface the API serves. The platform supplies it; the
// API itself never runs anything.
type Team struct {
	Bots   *bot.Service
	Tasks  *task.Service
	Submit func(ctx context.Context, p control.Principal, id, text, handle string) (Submission, error)
	// Artifacts lists a task's artifacts; without it that route answers 503.
	Artifacts ArtifactLister
	// SubmitSkill submits a task written as a skill name and the user's text;
	// without it a task submitted with a skill answers 503. handle, when not
	// empty, overrides the skill's own bot.
	SubmitSkill func(ctx context.Context, p control.Principal, id, skill, text, handle string) (Submission, error)
	// Prompts, Memories and Handoffs serve the skill and routine, memory review
	// and handoff routes; without one its routes answer 503.
	Prompts  *prompt.Service
	Memories *botmemory.Service
	Handoffs *handoff.Service
}

// ArtifactLister is the part of the artifact service the API reads.
type ArtifactLister interface {
	List(ctx context.Context, scope, taskID string) ([]artifact.Artifact, error)
}

// ArtifactView is the newest version of one artifact of a task.
type ArtifactView struct {
	ID          string `json:"id"`
	Version     uint64 `json:"version"`
	Ref         string `json:"ref"`
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	Attempt     int    `json:"attempt"`
	Producer    string `json:"producer"`
	Bytes       int64  `json:"bytes"`
	CreatedAtMS int64  `json:"created_at_ms"`
}

func artifactViews(list []artifact.Artifact) []ArtifactView {
	out := make([]ArtifactView, len(list))
	for i, a := range list {
		out[i] = ArtifactView{ID: a.Ref.ID, Version: a.Ref.Version, Ref: a.Ref.String(), Path: a.Path, SHA256: a.Ref.SHA256, Attempt: a.Attempt, Producer: a.Producer, Bytes: a.Bytes, CreatedAtMS: a.CreatedAtMS}
	}
	return out
}

// Submission is a submitted task after the platform drove it as far as it
// could. Clarify means no bot could be chosen; name one with handle.
type Submission struct {
	Task    task.Task `json:"task"`
	Clarify bool      `json:"clarify"`
	UsedLLM bool      `json:"used_llm"`
}

const (
	codeTeamInvalid  = "invalid_team_input"
	codeTeamConflict = "version_conflict"
	codeTeamCapacity = "capacity_exceeded"
)

// matchTeamRoute parses rest, the path after "/scopes/".
func matchTeamRoute(rest string) route {
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return route{}
		}
	}
	if len(parts) < 2 || !control.ValidID(parts[0]) {
		return route{}
	}
	scope, parts := parts[0], parts[1:]
	switch {
	case parts[0] == "bots" && len(parts) == 1:
		return route{kind: routeBots, scope: scope, allow: "GET, POST"}
	case parts[0] == "bots" && len(parts) == 2:
		return route{kind: routeBot, scope: scope, id: parts[1], allow: "GET, POST"}
	case parts[0] == "bots" && len(parts) == 3 && parts[2] == "enable":
		return route{kind: routeBotEnable, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "bots" && len(parts) == 3 && parts[2] == "disable":
		return route{kind: routeBotDisable, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "tasks" && len(parts) == 1:
		return route{kind: routeTasks, scope: scope, allow: "GET, POST"}
	case parts[0] == "tasks" && len(parts) == 2:
		return route{kind: routeTask, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "tasks" && len(parts) == 3 && parts[2] == "events":
		return route{kind: routeTaskEvents, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "tasks" && len(parts) == 3 && parts[2] == "assignments":
		return route{kind: routeTaskAssignments, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "tasks" && len(parts) == 3 && parts[2] == "artifacts":
		return route{kind: routeTaskArtifacts, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "tasks" && len(parts) == 3 && parts[2] == "handoffs":
		return route{kind: routeTaskHandoffs, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "tasks" && len(parts) == 3 && parts[2] == "handoff":
		return route{kind: routeTaskHandoff, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "prompts" && len(parts) == 1:
		return route{kind: routePrompts, scope: scope, allow: "GET, POST"}
	case parts[0] == "prompts" && len(parts) == 2:
		return route{kind: routePrompt, scope: scope, id: parts[1], allow: "GET, POST"}
	case parts[0] == "prompts" && len(parts) == 3 && parts[2] == "enable":
		return route{kind: routePromptEnable, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "prompts" && len(parts) == 3 && parts[2] == "disable":
		return route{kind: routePromptDisable, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "memories" && len(parts) == 1:
		return route{kind: routeMemories, scope: scope, allow: "GET, POST"}
	case parts[0] == "memories" && len(parts) == 2:
		return route{kind: routeMemory, scope: scope, id: parts[1], allow: http.MethodGet}
	case parts[0] == "memories" && len(parts) == 3 && parts[2] == "approve":
		return route{kind: routeMemoryApprove, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "memories" && len(parts) == 3 && parts[2] == "reject":
		return route{kind: routeMemoryReject, scope: scope, id: parts[1], allow: http.MethodPost}
	case parts[0] == "memories" && len(parts) == 3 && parts[2] == "archive":
		return route{kind: routeMemoryArchive, scope: scope, id: parts[1], allow: http.MethodPost}
	}
	return route{}
}

func isTeamRoute(k routeKind) bool { return k >= routeBots }

// team serves a bot-team route whose method is already allowed.
func (h *handler) team(w http.ResponseWriter, r *http.Request, rt route) response {
	if h.teamSvc == nil || h.teamSvc.Bots == nil || h.teamSvc.Tasks == nil || h.teamSvc.Submit == nil {
		return failure(codeUnavailable)
	}
	if !h.m3Ready(rt.kind) {
		return failure(codeUnavailable)
	}
	var q teamQuery
	var ok bool
	if rt.kind == routeMemories && r.Method == http.MethodGet {
		q.memory, ok = memoryState(r)
	} else {
		q.states, ok = taskStates(r, rt)
	}
	if !ok {
		return failure(codeInvalidRequest)
	}
	p := control.Principal{Scope: rt.scope, Owner: rt.scope}
	ctx := r.Context()
	if r.Method == http.MethodGet {
		body, code := readBody(w, r)
		if code != "" {
			return failure(code)
		}
		if len(body) != 0 {
			return failure(codeInvalidRequest)
		}
		return h.teamRead(ctx, p, rt, q)
	}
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
	return h.teamWrite(r, p, rt, fields)
}

// teamQuery is what a read route's query string asked for.
type teamQuery struct {
	states []task.State
	memory botmemory.State
}

func (h *handler) teamRead(ctx context.Context, p control.Principal, rt route, q teamQuery) response {
	var out any
	var err error
	switch rt.kind {
	case routeBots:
		out, err = items(h.teamSvc.Bots.List(ctx, p, true))
	case routeBot:
		out, err = h.teamSvc.Bots.Get(ctx, p, rt.id)
	case routeTasks:
		out, err = items(h.teamSvc.Tasks.ListByState(ctx, p, task.MaxListTasks, q.states...))
	case routeTask:
		out, err = h.teamSvc.Tasks.Get(ctx, p, rt.id)
	case routeTaskEvents:
		out, err = items(h.teamSvc.Tasks.Events(ctx, p, rt.id))
	case routeTaskAssignments:
		out, err = items(h.teamSvc.Tasks.Assignments(ctx, p, rt.id))
	case routeTaskArtifacts:
		out, err = h.taskArtifacts(ctx, p, rt.id)
	default:
		out, err = h.teamReadM3(ctx, p, rt, q)
		if errors.Is(err, errNoRoute) {
			return failure(codeNotFound)
		}
	}
	if err != nil {
		return teamFailure(err)
	}
	return response{status: http.StatusOK, body: out}
}

// taskArtifacts lists the newest version of each artifact of a task. The task
// must exist in the scope, so an unknown task is a 404 rather than an empty list.
func (h *handler) taskArtifacts(ctx context.Context, p control.Principal, id string) (any, error) {
	if h.teamSvc.Artifacts == nil {
		return nil, control.ErrUnavailable
	}
	if _, err := h.teamSvc.Tasks.Get(ctx, p, id); err != nil {
		return nil, err
	}
	list, err := h.teamSvc.Artifacts.List(ctx, p.Scope, id)
	if err != nil {
		return nil, err
	}
	return items(artifactViews(list), nil)
}

func items[T any](list []T, err error) (any, error) {
	if list == nil {
		list = []T{}
	}
	return struct {
		Items []T `json:"items"`
	}{list}, err
}

func (h *handler) teamWrite(r *http.Request, p control.Principal, rt route, fields map[string]json.RawMessage) response {
	ctx := r.Context()
	var out any
	var err error
	status := http.StatusOK
	switch rt.kind {
	case routeBots:
		var in bot.CreateInput
		var role string
		if !decodeFields(fields, map[string]any{"handle": &in.Handle, "display_name": &in.DisplayName, "responsibility": &in.Responsibility, "profile_id": &in.ProfileID, "role": &role}) {
			return failure(codeInvalidRequest)
		}
		in.Role = bot.Role(role)
		out, err = h.teamSvc.Bots.Create(ctx, p, in)
		status = http.StatusCreated
	case routeBot:
		var in bot.UpdateInput
		var role string
		var version uint64
		if !decodeFields(fields, map[string]any{"version": &version, "display_name": &in.DisplayName, "responsibility": &in.Responsibility, "profile_id": &in.ProfileID, "role": &role}) {
			return failure(codeInvalidRequest)
		}
		in.Role = bot.Role(role)
		out, err = h.teamSvc.Bots.Update(ctx, p, rt.id, version, in)
	case routeBotEnable, routeBotDisable:
		var version uint64
		if !decodeFields(fields, map[string]any{"version": &version}) {
			return failure(codeInvalidRequest)
		}
		out, err = h.teamSvc.Bots.SetEnabled(ctx, p, rt.id, version, rt.kind == routeBotEnable)
	case routeTasks:
		var text, handle, skill string
		if !decodeFields(fields, map[string]any{"text": &text, "handle": &handle, "skill": &skill}) {
			return failure(codeInvalidRequest)
		}
		key, ok := singleHeader(r, IdempotencyHeader)
		if !ok || !control.ValidID(key) {
			return failure(codeTeamInvalid)
		}
		if skill == "" {
			out, err = h.teamSvc.Submit(ctx, p, taskID(key), text, handle)
		} else if h.teamSvc.SubmitSkill == nil {
			return failure(codeUnavailable)
		} else {
			out, err = h.teamSvc.SubmitSkill(ctx, p, taskID(key), skill, text, handle)
		}
	default:
		var ok bool
		out, status, ok, err = h.teamWriteM3(ctx, p, rt, fields)
		if !ok {
			return failure(codeInvalidRequest)
		}
	}
	if err != nil {
		return teamFailure(err)
	}
	return response{status: status, body: out}
}

// taskID derives a task ID from the request's idempotency key, so a retried
// submission resumes the same task.
func taskID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "http-" + hex.EncodeToString(sum[:])[:40]
}

// decodeFields assigns each present field to its target. Unknown fields,
// nulls and type mismatches are rejected; absent fields keep zero values.
func decodeFields(fields map[string]json.RawMessage, targets map[string]any) bool {
	for name, value := range fields {
		target, ok := targets[name]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
		if json.Unmarshal(value, target) != nil {
			return false
		}
	}
	return true
}

// taskStates reads the only query this API accepts: ?state=a,b on the task
// list. Without it every state is listed. Any other query is refused.
func taskStates(r *http.Request, rt route) ([]task.State, bool) {
	if r.URL.RawQuery == "" && !r.URL.ForceQuery {
		return task.States(), true
	}
	if rt.kind != routeTasks || r.Method != http.MethodGet {
		return nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 1 || len(q["state"]) != 1 {
		return nil, false
	}
	var out []task.State
	for _, s := range strings.Split(q["state"][0], ",") {
		st := task.State(s)
		if !task.ValidState(st) {
			return nil, false
		}
		for _, seen := range out {
			if seen == st {
				return nil, false
			}
		}
		out = append(out, st)
	}
	return out, true
}

func teamFailure(err error) response {
	switch {
	case errors.Is(err, control.ErrInvalid), errors.Is(err, artifact.ErrInvalid):
		return failure(codeTeamInvalid)
	case errors.Is(err, control.ErrNotFound), errors.Is(err, artifact.ErrNotFound):
		return failure(codeNotFound)
	case errors.Is(err, control.ErrDenied):
		return failure(codeForbidden)
	case errors.Is(err, control.ErrConflict):
		return failure(codeTeamConflict)
	case errors.Is(err, control.ErrCapacity):
		return failure(codeTeamCapacity)
	case errors.Is(err, context.Canceled):
		return failure(codeCancelled)
	case errors.Is(err, context.DeadlineExceeded):
		return failure(codeTimeout)
	case errors.Is(err, control.ErrUnavailable), errors.Is(err, artifact.ErrUnavailable):
		return failure(codeUnavailable)
	default:
		return failure(codeInternal)
	}
}
