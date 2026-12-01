package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/workorder"
)

func TestTaskArtifactsRoute(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlitestore.Open(ctx, filepath.Join(root, "private", "work-orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	arts, err := artifact.NewService(store, filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tasks := task.NewService(store, nil)
	team := &Team{Bots: bot.NewService(store, nil), Tasks: tasks, Artifacts: arts,
		Submit: func(context.Context, control.Principal, string, string, string) (Submission, error) {
			return Submission{}, control.ErrInvalid
		}}
	h := NewHandler(Config{Service: workorder.NewService(store, logger), AllowedHost: testHost, Logger: logger, Team: team})
	p := control.Principal{Scope: "team-a", Owner: "team-a"}
	if _, err := tasks.Create(ctx, p, task.CreateInput{ID: "t1", Title: "write notes"}); err != nil {
		t.Fatal(err)
	}
	base := teamBase + "/tasks/t1/artifacts"

	// A task with no files lists nothing; an unknown task is not found.
	if w := serve(h, request(http.MethodGet, base, "")); w.Code != http.StatusOK || w.Body.String() != "{\"items\":[]}\n" {
		t.Fatalf("empty %d %q", w.Code, w.Body)
	}
	requireError(t, serve(h, request(http.MethodGet, teamBase+"/tasks/nope/artifacts", "")), http.StatusNotFound, codeNotFound)

	// Two versions of one file and a second file: only the newest of each shows.
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string, attempt int) artifact.Artifact {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		a, err := arts.Register(ctx, artifact.RegisterInput{Scope: "team-a", TaskID: "t1", Attempt: attempt, Producer: "writer", WorkRoot: work,
			Receipt: execution.WriteReceipt{Path: name, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content))}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	write("notes.md", "draft", 1)
	latest := write("notes.md", "final", 2)
	write("data.csv", "a,b", 2)
	got := decodeJSON[struct{ Items []ArtifactView }](t, serve(h, request(http.MethodGet, base, "")).Body.Bytes()).Items
	if len(got) != 2 || got[0].Path != "data.csv" || got[1].Path != "notes.md" {
		t.Fatalf("items %+v", got)
	}
	n := got[1]
	want := ArtifactView{ID: latest.Ref.ID, Version: 2, Ref: latest.Ref.String(), Path: "notes.md", SHA256: latest.Ref.SHA256, Attempt: 2, Producer: "writer", Bytes: 5, CreatedAtMS: latest.CreatedAtMS}
	if n != want {
		t.Fatalf("notes %+v, want %+v", n, want)
	}

	// Another scope sees nothing of it; other methods are refused.
	other := "/api/super/v1/scopes/team-b/tasks/t1/artifacts"
	requireError(t, serve(h, request(http.MethodGet, other, "")), http.StatusNotFound, codeNotFound)
	requireError(t, serve(h, request(http.MethodPost, base, `{}`)), http.StatusMethodNotAllowed, codeMethod)
	r := request(http.MethodGet, base, "")
	r.Header.Del(RequestHeader)
	requireError(t, serve(h, r), http.StatusForbidden, codeForbidden)
	requireError(t, serve(h, request(http.MethodGet, base+"?state=done", "")), http.StatusBadRequest, codeInvalidRequest)

	// Without an artifact service the route is unavailable.
	team.Artifacts = nil
	requireError(t, serve(h, request(http.MethodGet, base, "")), http.StatusServiceUnavailable, codeUnavailable)
}
