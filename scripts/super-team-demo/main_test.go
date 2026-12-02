package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/konglong87/super-niuma/internal/super"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/platform"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
)

// shape is what a filled directory holds, without the clock-dependent parts.
type shape struct {
	Bots       []string
	Tasks      map[string]string // id -> state
	Candidates []string
	Active     []string
	Prompts    []string
	Artifacts  int
	Handoffs   []string
}

func readBack(t *testing.T, dir string) shape {
	t.Helper()
	ctx := context.Background()
	store, err := sqlitestore.Open(ctx, filepath.Join(dir, super.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	d, err := newDemo(store, dir, filepath.Join(dir, workspaceName))
	if err != nil {
		t.Fatal(err)
	}
	s := shape{Tasks: map[string]string{}}
	bots, err := d.bots.List(ctx, d.p, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bots {
		s.Bots = append(s.Bots, b.Handle+":"+string(b.Role))
	}
	tasks, err := d.tasks.ListByState(ctx, d.p, task.MaxListTasks, task.States()...)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		s.Tasks[tk.ID] = string(tk.State)
	}
	for state, into := range map[botmemory.State]*[]string{botmemory.StateCandidate: &s.Candidates, botmemory.StateActive: &s.Active} {
		list, err := d.memory.List(ctx, d.p, state)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			*into = append(*into, m.Text)
		}
	}
	prompts, err := d.prompts.List(ctx, d.p, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range prompts {
		s.Prompts = append(s.Prompts, p.Name+":"+string(p.Kind))
	}
	for id := range s.Tasks {
		list, err := d.artifacts.List(ctx, d.p.Scope, id)
		if err != nil {
			t.Fatal(err)
		}
		s.Artifacts += len(list)
		hs, err := d.handoffs.ByParent(ctx, d.p, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hs {
			s.Handoffs = append(s.Handoffs, h.From+">"+h.To+":"+string(h.State))
		}
	}
	return s
}

func TestGenerateFillsTheTeamAndRepeats(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := generate(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	first := readBack(t, dir)

	wantStates := map[string]int{"done": 3, "blocked": 1, "waiting": 1, "in_review": 1, "running": 2, "recorded": 1}
	got := map[string]int{}
	for _, state := range first.Tasks {
		got[state]++
	}
	if !reflect.DeepEqual(got, wantStates) {
		t.Fatalf("task states %v, want %v", got, wantStates)
	}
	if len(first.Bots) != 4 || len(first.Candidates) != 2 || len(first.Active) != 1 || len(first.Prompts) != 2 || first.Artifacts != 4 || len(first.Handoffs) != 1 {
		t.Fatalf("unexpected content: %+v", first)
	}
	if first.Handoffs[0] != "researcher>writer:"+string(handoff.StateAccepted) {
		t.Fatalf("handoff %v", first.Handoffs)
	}

	// The configuration loads as the platform reads it: strict, with a team section.
	raw, err := os.ReadFile(filepath.Join(dir, platform.ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	var cfg platform.Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Team == nil || cfg.Team.Timezone == "" || len(cfg.Team.Rules) == 0 || len(cfg.Profiles) != 2 {
		t.Fatalf("config %+v", cfg)
	}
	if info, err := os.Stat(filepath.Join(dir, platform.ConfigFileName)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v %v", info, err)
	}

	// Running it again on the same directory gives the same content.
	if err := generate(context.Background(), dir); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second := readBack(t, dir); !reflect.DeepEqual(first, second) {
		t.Fatalf("second run differs:\n%+v\n%+v", first, second)
	}
}

func TestGenerateRefusesForeignAndRealState(t *testing.T) {
	foreign := t.TempDir()
	if err := os.WriteFile(filepath.Join(foreign, "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := generate(context.Background(), foreign); err == nil {
		t.Fatal("a directory with other files must be refused")
	}
	if data, err := os.ReadFile(filepath.Join(foreign, "keep.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("foreign file touched: %q %v", data, err)
	}
	if err := generate(context.Background(), "relative/dir"); err == nil {
		t.Fatal("a relative path must be refused")
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	real := filepath.Join(home, super.StateDirectoryName)
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := generate(context.Background(), real); err == nil {
		t.Fatal("the real state directory must be refused")
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Fatalf("real state directory was written: %v", entries)
	}
}
