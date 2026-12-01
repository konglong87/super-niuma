package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

const teamBase = "/api/super/v1/scopes/team-a"

type submitCall struct {
	p                control.Principal
	id, text, handle string
}

func teamHandler(t *testing.T) (http.Handler, *Team, *[]submitCall) {
	t.Helper()
	store, err := sqlitestore.Open(context.Background(), filepath.Join(t.TempDir(), "private", "work-orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	calls := &[]submitCall{}
	tasks := task.NewService(store, nil)
	team := &Team{Bots: bot.NewService(store, nil), Tasks: tasks}
	team.Submit = func(ctx context.Context, p control.Principal, id, text, handle string) (Submission, error) {
		*calls = append(*calls, submitCall{p, id, text, handle})
		if strings.TrimSpace(text) == "" {
			return Submission{}, control.ErrInvalid
		}
		tk, err := tasks.Create(ctx, p, task.CreateInput{ID: id, Title: text})
		if err != nil {
			tk, err = tasks.Get(ctx, p, id)
		}
		return Submission{Task: tk, Clarify: handle == "nobody"}, err
	}
	h := NewHandler(Config{Service: workorder.NewService(store, logger), AllowedHost: testHost, Logger: logger, Team: team})
	return h, team, calls
}

func decodeJSON[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v
}

func TestTeamBotRoutes(t *testing.T) {
	h, _, _ := teamHandler(t)
	create := `{"handle":"coder","display_name":"Coder","responsibility":"Fixes defects.","profile_id":"worker-profile","role":"worker"}`
	w := serve(h, request(http.MethodPost, teamBase+"/bots", create))
	if w.Code != http.StatusCreated {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
	b := decodeJSON[bot.Bot](t, w.Body.Bytes())
	if b.Scope != "team-a" || b.Owner != "team-a" || !b.Enabled || b.Version != 1 {
		t.Fatalf("created %+v", b)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/bots", create)), http.StatusConflict, codeTeamConflict)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/bots", `{"handle":"Bad"}`)), http.StatusBadRequest, codeTeamInvalid)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/bots", `{"handle":"x","api_key":"no"}`)), http.StatusBadRequest, codeInvalidRequest)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/bots", `{"handle":null}`)), http.StatusBadRequest, codeInvalidRequest)

	w = serve(h, request(http.MethodGet, teamBase+"/bots/coder", ""))
	if w.Code != http.StatusOK || decodeJSON[bot.Bot](t, w.Body.Bytes()).Handle != "coder" {
		t.Fatalf("get %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/bots/ghost", "")), http.StatusNotFound, codeNotFound)
	// Another scope sees nothing.
	requireError(t, serve(h, request(http.MethodGet, "/api/super/v1/scopes/team-b/bots/coder", "")), http.StatusNotFound, codeNotFound)

	update := `{"version":1,"display_name":"Coder 2","responsibility":"Fixes defects fast.","profile_id":"worker-profile","role":"worker"}`
	w = serve(h, request(http.MethodPost, teamBase+"/bots/coder", update))
	if w.Code != http.StatusOK || decodeJSON[bot.Bot](t, w.Body.Bytes()).Version != 2 {
		t.Fatalf("update %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/bots/coder", update)), http.StatusConflict, codeTeamConflict)

	w = serve(h, request(http.MethodPost, teamBase+"/bots/coder/disable", `{"version":2}`))
	if w.Code != http.StatusOK || decodeJSON[bot.Bot](t, w.Body.Bytes()).Enabled {
		t.Fatalf("disable %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/bots", ""))
	list := decodeJSON[struct{ Items []bot.Bot }](t, w.Body.Bytes())
	if w.Code != http.StatusOK || len(list.Items) != 1 || list.Items[0].Enabled {
		t.Fatalf("list keeps disabled bots %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodPost, teamBase+"/bots/coder/enable", `{"version":3}`))
	if w.Code != http.StatusOK || !decodeJSON[bot.Bot](t, w.Body.Bytes()).Enabled {
		t.Fatalf("enable %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/bots/coder/enable", "")), http.StatusMethodNotAllowed, codeMethod)
	requireError(t, serve(h, request(http.MethodPut, teamBase+"/bots/coder", update)), http.StatusMethodNotAllowed, codeMethod)
}

func TestTeamTaskRoutes(t *testing.T) {
	h, team, calls := teamHandler(t)
	r := request(http.MethodPost, teamBase+"/tasks", `{"text":"fix the login page","handle":"coder"}`)
	r.Header.Set(IdempotencyHeader, "submit-1")
	w := serve(h, r)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body)
	}
	sub := decodeJSON[Submission](t, w.Body.Bytes())
	if len(*calls) != 1 || (*calls)[0].p != (control.Principal{Scope: "team-a", Owner: "team-a"}) || (*calls)[0].handle != "coder" || sub.Task.ID != (*calls)[0].id || !strings.HasPrefix(sub.Task.ID, "http-") {
		t.Fatalf("submit %+v calls %+v", sub, *calls)
	}
	// The same idempotency key is the same task.
	r = request(http.MethodPost, teamBase+"/tasks", `{"text":"fix the login page","handle":"coder"}`)
	r.Header.Set(IdempotencyHeader, "submit-1")
	if w = serve(h, r); decodeJSON[Submission](t, w.Body.Bytes()).Task.ID != sub.Task.ID {
		t.Fatalf("replay %s", w.Body)
	}
	r = request(http.MethodPost, teamBase+"/tasks", `{"text":"x"}`)
	r.Header.Del(IdempotencyHeader)
	requireError(t, serve(h, r), http.StatusBadRequest, codeTeamInvalid)
	requireError(t, serve(h, request(http.MethodPost, teamBase+"/tasks", `{"text":" "}`)), http.StatusBadRequest, codeTeamInvalid)

	w = serve(h, request(http.MethodGet, teamBase+"/tasks/"+sub.Task.ID, ""))
	if w.Code != http.StatusOK || decodeJSON[task.Task](t, w.Body.Bytes()).State != task.Recorded {
		t.Fatalf("get %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/tasks/"+sub.Task.ID+"/events", ""))
	if ev := decodeJSON[struct{ Items []task.Event }](t, w.Body.Bytes()); w.Code != http.StatusOK || len(ev.Items) != 1 || ev.Items[0].To != task.Recorded {
		t.Fatalf("events %d %s", w.Code, w.Body)
	}
	w = serve(h, request(http.MethodGet, teamBase+"/tasks/"+sub.Task.ID+"/assignments", ""))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("assignments %d %s", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/tasks/missing", "")), http.StatusNotFound, codeNotFound)

	// Move the task on so the state filter has something to tell apart.
	p := control.Principal{Scope: "team-a", Owner: "team-a"}
	if _, err := team.Tasks.Cancel(context.Background(), p, sub.Task.ID, 1, "test"); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"": 1, "?state=cancelled": 1, "?state=recorded,running": 0} {
		w = serve(h, request(http.MethodGet, teamBase+"/tasks"+query, ""))
		if got := decodeJSON[struct{ Items []task.Task }](t, w.Body.Bytes()); w.Code != http.StatusOK || len(got.Items) != want {
			t.Fatalf("%q: %d %s", query, w.Code, w.Body)
		}
	}
	for _, query := range []string{"?state=nope", "?state=done,done", "?status=done", "?state=done&state=done", "?"} {
		requireError(t, serve(h, request(http.MethodGet, teamBase+"/tasks"+query, "")), http.StatusBadRequest, codeInvalidRequest)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/bots?state=done", "")), http.StatusBadRequest, codeInvalidRequest)
}

func TestTeamRoutesShapeAndAuth(t *testing.T) {
	h, _, _ := teamHandler(t)
	for _, path := range []string{"/api/super/v1/scopes/team-a", "/api/super/v1/scopes/team-a/", "/api/super/v1/scopes/bad!scope/bots", "/api/super/v1/scopes/team-a/bots/", "/api/super/v1/scopes/team-a/robots", "/api/super/v1/scopes/team-a/tasks/x/runs", "/api/super/v1/scopes/../bots"} {
		requireError(t, serve(h, request(http.MethodGet, path, "")), http.StatusNotFound, codeNotFound)
	}
	r := request(http.MethodGet, teamBase+"/bots", "")
	r.Header.Del(RequestHeader)
	requireError(t, serve(h, r), http.StatusForbidden, codeForbidden)
	r = request(http.MethodPost, teamBase+"/bots", `{}`)
	r.Header.Set("Content-Type", "text/plain")
	requireError(t, serve(h, r), http.StatusUnsupportedMediaType, codeMedia)
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/bots", "{}")), http.StatusBadRequest, codeInvalidRequest)

	// Without a team the routes exist but are unavailable; intake still works.
	plain, _ := testHandler(t, slog.New(slog.NewTextHandler(io.Discard, nil)))
	requireError(t, serve(plain, request(http.MethodGet, teamBase+"/bots", "")), http.StatusServiceUnavailable, codeUnavailable)
	if w := serve(plain, request(http.MethodGet, testCollection, "")); w.Code != http.StatusOK {
		t.Fatalf("intake broken %d", w.Code)
	}
}
