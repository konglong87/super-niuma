package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/prompt"
)

// errNoRoute marks a route kind the M3 handlers do not serve.
var errNoRoute = errors.New("httpapi: no such team route")

// m3Ready reports whether the service behind a skill, memory or handoff route
// is wired. Routes of other kinds are always ready here.
func (h *handler) m3Ready(k routeKind) bool {
	switch k {
	case routePrompts, routePrompt, routePromptEnable, routePromptDisable:
		return h.teamSvc.Prompts != nil
	case routeMemories, routeMemory, routeMemoryApprove, routeMemoryReject, routeMemoryArchive:
		return h.teamSvc.Memories != nil
	case routeTaskHandoffs, routeTaskHandoff:
		return h.teamSvc.Handoffs != nil
	}
	return true
}

// memoryState reads the only query the memory list accepts: ?state=candidate
// (the default), active, rejected or archived.
func memoryState(r *http.Request) (botmemory.State, bool) {
	if r.URL.RawQuery == "" && !r.URL.ForceQuery {
		return botmemory.StateCandidate, true
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 1 || len(q["state"]) != 1 {
		return "", false
	}
	st := botmemory.State(q["state"][0])
	return st, botmemory.ValidState(st)
}

func (h *handler) teamReadM3(ctx context.Context, p control.Principal, rt route, q teamQuery) (any, error) {
	switch rt.kind {
	case routePrompts:
		return items(h.teamSvc.Prompts.List(ctx, p, true))
	case routePrompt:
		return h.teamSvc.Prompts.Get(ctx, p, rt.id)
	case routeMemories:
		return items(h.teamSvc.Memories.List(ctx, p, q.memory))
	case routeMemory:
		return h.teamSvc.Memories.Get(ctx, p, rt.id)
	case routeTaskHandoffs:
		// An unknown task is a 404 rather than an empty list.
		if _, err := h.teamSvc.Tasks.Get(ctx, p, rt.id); err != nil {
			return nil, err
		}
		return items(h.teamSvc.Handoffs.ByParent(ctx, p, rt.id))
	case routeTaskHandoff:
		return h.teamSvc.Handoffs.ByChild(ctx, p, rt.id)
	}
	return nil, errNoRoute
}

// teamWriteM3 serves the write routes of skills, routines and memories. ok is
// false when the body's fields are not the route's.
func (h *handler) teamWriteM3(ctx context.Context, p control.Principal, rt route, fields map[string]json.RawMessage) (out any, status int, ok bool, err error) {
	status, ok = http.StatusOK, true
	switch rt.kind {
	case routePrompts:
		var in prompt.CreateInput
		var kind string
		if !decodeFields(fields, map[string]any{"name": &in.Name, "kind": &kind, "bot_handle": &in.BotHandle, "body": &in.Body, "schedule": &in.Schedule}) {
			return nil, 0, false, nil
		}
		in.Kind = prompt.Kind(kind)
		out, err = h.teamSvc.Prompts.Create(ctx, p, in)
		status = http.StatusCreated
	case routePrompt:
		var in prompt.UpdateInput
		var version uint64
		if !decodeFields(fields, map[string]any{"version": &version, "bot_handle": &in.BotHandle, "body": &in.Body, "schedule": &in.Schedule}) {
			return nil, 0, false, nil
		}
		out, err = h.teamSvc.Prompts.Update(ctx, p, rt.id, version, in)
	case routePromptEnable, routePromptDisable:
		var version uint64
		if !decodeFields(fields, map[string]any{"version": &version}) {
			return nil, 0, false, nil
		}
		out, err = h.teamSvc.Prompts.SetEnabled(ctx, p, rt.id, version, rt.kind == routePromptEnable)
	case routeMemories:
		var in botmemory.AddInput
		var layer string
		if !decodeFields(fields, map[string]any{"layer": &layer, "key": &in.Key, "text": &in.Text, "active": &in.Active}) {
			return nil, 0, false, nil
		}
		in.Layer = botmemory.Layer(layer)
		var created bool
		out, created, err = h.teamSvc.Memories.Add(ctx, p, in)
		if created {
			status = http.StatusCreated
		}
	case routeMemoryApprove, routeMemoryReject, routeMemoryArchive:
		var version uint64
		if !decodeFields(fields, map[string]any{"version": &version}) {
			return nil, 0, false, nil
		}
		switch rt.kind {
		case routeMemoryApprove:
			out, err = h.teamSvc.Memories.Approve(ctx, p, rt.id, version)
		case routeMemoryReject:
			out, err = h.teamSvc.Memories.Reject(ctx, p, rt.id, version)
		default:
			out, err = h.teamSvc.Memories.Archive(ctx, p, rt.id, version)
		}
	default:
		return nil, 0, false, nil
	}
	return out, status, ok, err
}
