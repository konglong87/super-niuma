package sqlitestore

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
)

var (
	memAlice = control.Principal{Scope: "team", Owner: "alice"}
	memBob   = control.Principal{Scope: "team", Owner: "bob"}
	memOther = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

func memoryService(s *Store) *botmemory.Service {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return botmemory.NewService(s, func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) })
}

// fixedMemoryService stamps every entry with the same time, so recall order
// falls back to the id.
func fixedMemoryService(s *Store) *botmemory.Service {
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return botmemory.NewService(s, func() time.Time { return at })
}

func addMemory(t *testing.T, svc *botmemory.Service, p control.Principal, l botmemory.Layer, key, text string, active bool) botmemory.Entry {
	t.Helper()
	e, created, err := svc.Add(context.Background(), p, botmemory.AddInput{Layer: l, Key: key, Text: text, Active: active})
	if err != nil || !created {
		t.Fatalf("add %q: %v created=%v", text, err, created)
	}
	return e
}

func proposeMemory(t *testing.T, svc *botmemory.Service, p control.Principal, l botmemory.Layer, key, text string) botmemory.Entry {
	t.Helper()
	e, created, err := svc.Propose(context.Background(), p, botmemory.ProposeInput{Layer: l, Key: key, Text: text, TaskID: "task-1"})
	if err != nil || !created {
		t.Fatalf("propose %q: %v created=%v", text, err, created)
	}
	return e
}

func recallTexts(t *testing.T, svc *botmemory.Service, scope string, key botmemory.RecallKey) []string {
	t.Helper()
	entries, err := svc.Recall(context.Background(), scope, key)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Text)
	}
	return out
}

func TestMemoryProposeAndAddCreateExpectedEntries(t *testing.T) {
	s, path := openTestStore(t)
	svc := memoryService(s)
	c := proposeMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "  Prefers\n small   diffs ")
	if c.State != botmemory.StateCandidate || c.Source != "task-1" || c.Version != 1 || c.Text != "Prefers small diffs" || c.Owner != "alice" || c.Scope != "team" {
		t.Fatalf("candidate: %+v", c)
	}
	a := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Answer in Chinese", true)
	m := addMemory(t, svc, memAlice, botmemory.LayerUser, "ou_1", "Likes tables", false)
	if a.State != botmemory.StateActive || a.Source != "" || m.State != botmemory.StateCandidate {
		t.Fatalf("manual entries: %+v %+v", a, m)
	}
	got, err := svc.Get(context.Background(), memAlice, c.ID)
	if err != nil || got != c {
		t.Fatalf("get: %+v %v", got, err)
	}
	list, err := svc.List(context.Background(), memAlice, botmemory.StateCandidate)
	if err != nil || len(list) != 2 || list[0].ID != c.ID || list[1].ID != m.ID {
		t.Fatalf("list candidates: %+v %v", list, err)
	}
	if list, err = svc.List(context.Background(), memBob, botmemory.StateCandidate); err != nil || len(list) != 0 {
		t.Fatalf("another owner's list: %+v %v", list, err)
	}
	// Entries survive a reopen unchanged.
	s.Close()
	s, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if again, err := memoryService(s).Get(context.Background(), memAlice, a.ID); err != nil || again != a {
		t.Fatalf("after reopen: %+v %v", again, err)
	}
}

func TestMemoryValidation(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	long := strings.Repeat("a", botmemory.MaxTextBytes+1)
	for name, in := range map[string]botmemory.AddInput{
		"bad layer":       {Layer: "team", Text: "x"},
		"global with key": {Layer: botmemory.LayerGlobal, Key: "k", Text: "x"},
		"bot not handle":  {Layer: botmemory.LayerBot, Key: "Coder A", Text: "x"},
		"bot empty key":   {Layer: botmemory.LayerBot, Text: "x"},
		"chat empty key":  {Layer: botmemory.LayerChat, Text: "x"},
		"chat control":    {Layer: botmemory.LayerChat, Key: "a\tb", Text: "x"},
		"chat too long":   {Layer: botmemory.LayerChat, Key: strings.Repeat("c", 257), Text: "x"},
		"user control":    {Layer: botmemory.LayerUser, Key: "u\x00", Text: "x"},
		"empty text":      {Layer: botmemory.LayerGlobal, Text: " \n\t "},
		"text too long":   {Layer: botmemory.LayerGlobal, Text: long},
		"text control":    {Layer: botmemory.LayerGlobal, Text: "a\x07b"},
		"text bad utf8":   {Layer: botmemory.LayerGlobal, Text: "a\xffb"},
	} {
		if _, _, err := svc.Add(ctx, memAlice, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := svc.Add(ctx, control.Principal{Scope: "bad scope", Owner: "a"}, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "x"}); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("principal: %v", err)
	}
	if _, _, err := svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "x", TaskID: ""}); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("proposal without task: %v", err)
	}
	// Limits are inclusive, counted in bytes after normalization.
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", strings.Repeat("b", botmemory.MaxTextBytes), false)
	addMemory(t, svc, memAlice, botmemory.LayerChat, strings.Repeat("c", 256), "x", false)
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "  "+strings.Repeat("d ", 400)+"  ", false)
}

func TestMemoryDedupNormalizesAndKeepsState(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	first := proposeMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "Use Tabs\nfor Go")
	again, created, err := svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "  use   TABS for go ", TaskID: "task-2"})
	if err != nil || created || again != first {
		t.Fatalf("duplicate candidate: %+v created=%v %v", again, created, err)
	}
	// A person adding it as active does not change the existing candidate.
	viaAdd, created, err := svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "use tabs for go", Active: true})
	if err != nil || created || viaAdd != first {
		t.Fatalf("add over candidate: %+v created=%v %v", viaAdd, created, err)
	}
	active, err := svc.Approve(ctx, memAlice, first.ID, first.Version)
	if err != nil {
		t.Fatal(err)
	}
	dup, created, err := svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "USE TABS FOR GO", TaskID: "task-3"})
	if err != nil || created || dup != active || dup.State != botmemory.StateActive {
		t.Fatalf("duplicate of active: %+v created=%v %v", dup, created, err)
	}
	// A different owner proposing the same note gets the existing entry too.
	if dup, created, err = svc.Propose(ctx, memBob, botmemory.ProposeInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "use tabs for go", TaskID: "t"}); err != nil || created || dup != active {
		t.Fatalf("duplicate from another owner: %+v created=%v %v", dup, created, err)
	}
	// Other layer, key, scope or text makes a new entry.
	for name, fn := range map[string]func() (botmemory.Entry, bool, error){
		"layer": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerChat, Key: "coder-a", Text: "use tabs for go"})
		},
		"key": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerBot, Key: "coder-b", Text: "use tabs for go"})
		},
		"scope": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memOther, botmemory.AddInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "use tabs for go"})
		},
		"text": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerBot, Key: "coder-a", Text: "use tabs for go!"})
		},
	} {
		if e, created, err := fn(); err != nil || !created || e.ID == first.ID && e.Scope == first.Scope {
			t.Errorf("%s: %+v created=%v %v", name, e, created, err)
		}
	}
}

func TestRejectedMemoryCannotBeRevivedByResubmitting(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	c := proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Never ask questions")
	rejected, err := svc.Reject(ctx, memAlice, c.ID, c.Version)
	if err != nil || rejected.State != botmemory.StateRejected {
		t.Fatal(rejected, err)
	}
	for name, fn := range map[string]func() (botmemory.Entry, bool, error){
		"propose": func() (botmemory.Entry, bool, error) {
			return svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "  never ASK questions ", TaskID: "task-9"})
		},
		"add candidate": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "never ask questions"})
		},
		"add active": func() (botmemory.Entry, bool, error) {
			return svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "never ask questions", Active: true})
		},
		"other owner": func() (botmemory.Entry, bool, error) {
			return svc.Propose(ctx, memBob, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "never ask questions", TaskID: "task-9"})
		},
	} {
		got, created, err := fn()
		if err != nil || created || got != rejected {
			t.Errorf("%s revived or changed it: %+v created=%v %v", name, got, created, err)
		}
	}
	if texts := recallTexts(t, svc, "team", botmemory.RecallKey{}); len(texts) != 0 {
		t.Fatalf("rejected text recalled: %v", texts)
	}
	// Rejection is final even for the owner.
	for _, move := range []func(context.Context, control.Principal, string, uint64) (botmemory.Entry, error){svc.Approve, svc.Reject, svc.Archive} {
		if _, err := move(ctx, memAlice, c.ID, rejected.Version); !errors.Is(err, control.ErrConflict) {
			t.Errorf("move out of rejected: %v", err)
		}
	}
	// The database refuses it as well, for any writer.
	if _, err := s.db.Exec("UPDATE super_memories SET state='candidate' WHERE id=?", c.ID); err == nil {
		t.Error("trigger let a rejected entry become a candidate")
	}
	if _, err := s.db.Exec("UPDATE super_memories SET state='active' WHERE id=?", c.ID); err == nil {
		t.Error("trigger let a rejected entry become active")
	}
}

func TestMemoryStateTransitions(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	type step func(context.Context, control.Principal, string, uint64) (botmemory.Entry, error)
	moves := map[botmemory.State]step{botmemory.StateActive: svc.Approve, botmemory.StateRejected: svc.Reject, botmemory.StateArchived: svc.Archive}
	// reach builds an entry in each state.
	reach := func(n int, state botmemory.State) botmemory.Entry {
		e := proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", fmt.Sprintf("note %d %s", n, state))
		var err error
		switch state {
		case botmemory.StateActive:
			e, err = svc.Approve(ctx, memAlice, e.ID, e.Version)
		case botmemory.StateRejected:
			e, err = svc.Reject(ctx, memAlice, e.ID, e.Version)
		case botmemory.StateArchived:
			if e, err = svc.Approve(ctx, memAlice, e.ID, e.Version); err == nil {
				e, err = svc.Archive(ctx, memAlice, e.ID, e.Version)
			}
		}
		if err != nil || e.State != state {
			t.Fatalf("reach %s: %+v %v", state, e, err)
		}
		return e
	}
	n := 0
	for _, from := range []botmemory.State{botmemory.StateCandidate, botmemory.StateActive, botmemory.StateRejected, botmemory.StateArchived} {
		for to, move := range moves {
			n++
			e := reach(n, from)
			got, err := move(ctx, memAlice, e.ID, e.Version)
			if botmemory.CanMove(from, to) {
				if err != nil || got.State != to || got.Version != e.Version+1 || got.Text != e.Text || !got.UpdatedAt.After(e.UpdatedAt) {
					t.Errorf("%s -> %s: %+v %v", from, to, got, err)
				}
				if stored, err := svc.Get(ctx, memAlice, e.ID); err != nil || stored != got {
					t.Errorf("%s -> %s not stored: %+v %v", from, to, stored, err)
				}
			} else {
				if !errors.Is(err, control.ErrConflict) {
					t.Errorf("%s -> %s: want conflict, got %+v %v", from, to, got, err)
				}
				if stored, err := svc.Get(ctx, memAlice, e.ID); err != nil || stored != e {
					t.Errorf("%s -> %s changed the entry: %+v %v", from, to, stored, err)
				}
			}
		}
	}
}

func TestMemoryReviewChecksVersionOwnerScopeAndInput(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	e := proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Be brief")
	if _, err := svc.Approve(ctx, memAlice, e.ID, e.Version+1); !errors.Is(err, control.ErrConflict) {
		t.Errorf("stale version: %v", err)
	}
	if _, err := svc.Approve(ctx, memAlice, e.ID, 0); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("zero version: %v", err)
	}
	if _, err := svc.Approve(ctx, memBob, e.ID, e.Version); !errors.Is(err, control.ErrDenied) {
		t.Errorf("another owner: %v", err)
	}
	if _, err := svc.Get(ctx, memBob, e.ID); !errors.Is(err, control.ErrDenied) {
		t.Errorf("another owner get: %v", err)
	}
	if _, err := svc.Approve(ctx, memOther, e.ID, e.Version); !errors.Is(err, control.ErrNotFound) {
		t.Errorf("another scope: %v", err)
	}
	if _, err := svc.Approve(ctx, memAlice, "mem-missing", 1); !errors.Is(err, control.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := svc.Approve(ctx, memAlice, "bad id!", 1); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("bad id: %v", err)
	}
	if _, err := svc.Approve(ctx, control.Principal{}, e.ID, 1); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("empty principal: %v", err)
	}
	if _, err := svc.List(ctx, memAlice, "weird"); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("bad state: %v", err)
	}
	// Nothing above changed the entry; the right version still works once.
	if got, _ := svc.Get(ctx, memAlice, e.ID); got != e {
		t.Fatalf("entry changed: %+v", got)
	}
	if _, err := svc.Approve(ctx, memAlice, e.ID, e.Version); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryConcurrentReviewHasOneWinner(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	e := proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Race me")
	var wg sync.WaitGroup
	var wins, conflicts atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			move := svc.Approve
			if i%2 == 1 {
				move = svc.Reject
			}
			switch _, err := move(ctx, memAlice, e.ID, e.Version); {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, control.ErrConflict):
				conflicts.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != 7 {
		t.Fatalf("wins=%d conflicts=%d", wins.Load(), conflicts.Load())
	}
}

func TestRecallOrdersByLayerThenCreationThenID(t *testing.T) {
	s, _ := openTestStore(t)
	svc := memoryService(s)
	// Insert out of layer order; creation time decides within a layer.
	addMemory(t, svc, memAlice, botmemory.LayerUser, "ou_1", "user first", true)
	addMemory(t, svc, memAlice, botmemory.LayerChat, "oc_1", "chat first", true)
	addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "bot first", true)
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "global first", true)
	addMemory(t, svc, memAlice, botmemory.LayerUser, "ou_1", "user second", true)
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "global second", true)
	addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "bot second", true)
	// Not recalled: other key, other scope, candidate.
	addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-b", "other bot", true)
	addMemory(t, svc, memOther, botmemory.LayerGlobal, "", "other scope", true)
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "still candidate", false)
	got := recallTexts(t, svc, "team", botmemory.RecallKey{Bot: "coder-a", Chat: "oc_1", User: "ou_1"})
	want := []string{"global first", "global second", "bot first", "bot second", "chat first", "user first", "user second"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order:\n got %v\nwant %v", got, want)
	}
	// An empty key skips its layer; recall is read-only and repeatable.
	got = recallTexts(t, svc, "team", botmemory.RecallKey{Chat: "oc_1"})
	if fmt.Sprint(got) != fmt.Sprint([]string{"global first", "global second", "chat first"}) {
		t.Fatalf("partial key: %v", got)
	}
	if again := recallTexts(t, svc, "team", botmemory.RecallKey{Chat: "oc_1"}); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Fatal("recall is not repeatable")
	}
	if got = recallTexts(t, svc, "empty-scope", botmemory.RecallKey{Bot: "coder-a"}); len(got) != 0 {
		t.Fatalf("empty scope: %v", got)
	}
}

func TestRecallBreaksCreationTiesByID(t *testing.T) {
	s, _ := openTestStore(t)
	svc := fixedMemoryService(s)
	var ids []string
	byID := map[string]string{}
	for i := 0; i < 6; i++ {
		text := fmt.Sprintf("tie %d", i)
		e := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", text, true)
		ids = append(ids, e.ID)
		byID[e.ID] = text
	}
	sort.Strings(ids)
	entries, err := svc.Recall(context.Background(), "team", botmemory.RecallKey{})
	if err != nil || len(entries) != 6 {
		t.Fatal(len(entries), err)
	}
	for i, e := range entries {
		if e.ID != ids[i] {
			t.Fatalf("position %d: %s want %s", i, e.ID, ids[i])
		}
	}
}

func TestRecallLimitsEntriesAndBytes(t *testing.T) {
	s, _ := openTestStore(t)
	svc := memoryService(s)
	for i := 0; i < 25; i++ {
		addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", fmt.Sprintf("global %02d", i), true)
	}
	addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "bot", true)
	got := recallTexts(t, svc, "team", botmemory.RecallKey{Bot: "coder-a"})
	if len(got) != botmemory.MaxRecallEntries || got[0] != "global 00" || got[19] != "global 19" {
		t.Fatalf("count limit: %d %v", len(got), got)
	}

	s2, _ := openTestStore(t)
	svc = memoryService(s2)
	big := strings.Repeat("x", 900)
	for i := 0; i < 3; i++ {
		addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", fmt.Sprintf("%s %d", big, i), true)
	}
	addMemory(t, svc, memAlice, botmemory.LayerBot, "coder-a", "small", true)
	entries, err := svc.Recall(context.Background(), "team", botmemory.RecallKey{Bot: "coder-a"})
	if err != nil || len(entries) != 2 {
		t.Fatalf("byte limit: %d %v", len(entries), err)
	}
	total := 0
	for _, e := range entries {
		total += len(e.Text)
		if len(e.Text) != 902 {
			t.Fatalf("entry cut short: %d bytes", len(e.Text))
		}
	}
	if total > botmemory.MaxRecallBytes {
		t.Fatalf("total %d", total)
	}
}

func TestRecallSkipsArchivedAndRejectedAndRestoresOnApprove(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	keep := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "keep", true)
	gone := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "gone", true)
	proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "waiting")
	archived, err := svc.Archive(ctx, memAlice, gone.ID, gone.Version)
	if err != nil {
		t.Fatal(err)
	}
	if got := recallTexts(t, svc, "team", botmemory.RecallKey{}); fmt.Sprint(got) != "[keep]" {
		t.Fatalf("recall: %v", got)
	}
	if _, err = svc.Approve(ctx, memAlice, archived.ID, archived.Version); err != nil {
		t.Fatal(err)
	}
	if got := recallTexts(t, svc, "team", botmemory.RecallKey{}); fmt.Sprint(got) != "[keep gone]" {
		t.Fatalf("restored recall: %v", got)
	}
	_ = keep
}

func TestMemoriesAreIsolatedBetweenScopes(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	mine := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Team rule", true)
	theirs := addMemory(t, svc, memOther, botmemory.LayerGlobal, "", "Team rule", true)
	if mine.ID != theirs.ID && mine.Scope == theirs.Scope {
		t.Fatal("setup")
	}
	if got := recallTexts(t, svc, "elsewhere", botmemory.RecallKey{}); fmt.Sprint(got) != "[Team rule]" {
		t.Fatalf("elsewhere: %v", got)
	}
	// Archiving in one scope leaves the other's identical entry active.
	if _, err := svc.Archive(ctx, memAlice, mine.ID, mine.Version); err != nil {
		t.Fatal(err)
	}
	if got := recallTexts(t, svc, "team", botmemory.RecallKey{}); len(got) != 0 {
		t.Fatalf("team: %v", got)
	}
	if got := recallTexts(t, svc, "elsewhere", botmemory.RecallKey{}); len(got) != 1 {
		t.Fatalf("elsewhere after archive: %v", got)
	}
	if _, err := svc.Get(ctx, memOther, "mem-unknown"); !errors.Is(err, control.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestMemoryCapacityLimits(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := memoryService(s)
	var firstCandidate botmemory.Entry
	for i := 0; i < botmemory.MaxCandidatesPerScope; i++ {
		e := proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", fmt.Sprintf("candidate %d", i))
		if i == 0 {
			firstCandidate = e
		}
	}
	if _, _, err := svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "one too many", TaskID: "t"}); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("candidate cap: %v", err)
	}
	// A duplicate needs no room, other scopes and active entries have their own budget.
	if got, created, err := svc.Propose(ctx, memAlice, botmemory.ProposeInput{Layer: botmemory.LayerGlobal, Text: "CANDIDATE 0", TaskID: "t"}); err != nil || created || got != firstCandidate {
		t.Fatalf("duplicate at cap: %+v %v %v", got, created, err)
	}
	proposeMemory(t, svc, memOther, botmemory.LayerGlobal, "", "elsewhere is separate")
	addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "active is separate", true)
	// Rejecting frees candidate room.
	if _, err := svc.Reject(ctx, memAlice, firstCandidate.ID, firstCandidate.Version); err != nil {
		t.Fatal(err)
	}
	proposeMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "now it fits")

	// Fill the active budget in one transaction-sized loop: 1 active exists already.
	for i := 1; i < botmemory.MaxActivePerScope; i++ {
		addMemory(t, svc, memAlice, botmemory.LayerChat, "oc_1", fmt.Sprintf("active %d", i), true)
	}
	if _, _, err := svc.Add(ctx, memAlice, botmemory.AddInput{Layer: botmemory.LayerChat, Key: "oc_1", Text: "active overflow", Active: true}); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("active cap on add: %v", err)
	}
	// A candidate may still be added, but approving it is refused at the cap.
	cands, err := svc.List(ctx, memAlice, botmemory.StateCandidate)
	if err != nil || len(cands) == 0 {
		t.Fatal(len(cands), err)
	}
	if _, err = svc.Reject(ctx, memAlice, cands[0].ID, cands[0].Version); err != nil {
		t.Fatal(err)
	}
	over := proposeMemory(t, svc, memAlice, botmemory.LayerChat, "oc_1", "approve overflow")
	if _, err := svc.Approve(ctx, memAlice, over.ID, over.Version); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("active cap on approve: %v", err)
	}
	if got, _ := svc.Get(ctx, memAlice, over.ID); got != over {
		t.Fatalf("failed approve changed the entry: %+v", got)
	}
	// Archiving one makes room, and an archived entry can come back only if there is room.
	active, err := svc.List(ctx, memAlice, botmemory.StateActive)
	if err != nil || len(active) != botmemory.MaxActivePerScope {
		t.Fatalf("active count %d %v", len(active), err)
	}
	archived, err := svc.Archive(ctx, memAlice, active[0].ID, active[0].Version)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Approve(ctx, memAlice, over.ID, over.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Approve(ctx, memAlice, archived.ID, archived.Version); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("restore at cap: %v", err)
	}
}

func TestMemoryTableRejectsBadRowsAndIdentityChanges(t *testing.T) {
	s, _ := openTestStore(t)
	svc := memoryService(s)
	e := addMemory(t, svc, memAlice, botmemory.LayerGlobal, "", "Immutable", false)
	for name, q := range map[string]string{
		"text":    "UPDATE super_memories SET body='changed' WHERE id=?",
		"owner":   "UPDATE super_memories SET owner='bob' WHERE id=?",
		"layer":   "UPDATE super_memories SET layer='user', layer_key='u' WHERE id=?",
		"created": "UPDATE super_memories SET created_at_ms=1 WHERE id=?",
		"source":  "UPDATE super_memories SET source='x' WHERE id=?",
	} {
		if _, err := s.db.Exec(q, e.ID); err == nil {
			t.Errorf("%s changed after insert", name)
		}
	}
	for name, q := range map[string]string{
		"global with key": "INSERT INTO super_memories VALUES('s','a','o','global','k','b','active','',1,1,1)",
		"bot without key": "INSERT INTO super_memories VALUES('s','b','o','bot','','b','active','',1,1,1)",
		"bad state":       "INSERT INTO super_memories VALUES('s','c','o','global','','b','weird','',1,1,1)",
		"empty text":      "INSERT INTO super_memories VALUES('s','d','o','global','','','active','',1,1,1)",
		"zero version":    "INSERT INTO super_memories VALUES('s','e','o','global','','b','active','',0,1,1)",
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s inserted", name)
		}
	}
}

func TestInsertMemoryRejectsMalformedEntries(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	good := addMemory(t, memoryService(s), memAlice, botmemory.LayerGlobal, "", "Fine", false)
	good.ID = "mem-0000"
	if _, _, err := s.InsertMemory(ctx, good); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("id not derived from content: %v", err)
	}
	next := addMemory(t, memoryService(s), memAlice, botmemory.LayerGlobal, "", "Other", false)
	next.State, next.Version = botmemory.StateRejected, 1
	if _, _, err := s.InsertMemory(ctx, next); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("born rejected: %v", err)
	}
	// SaveMemory cannot rewrite content.
	e := addMemory(t, memoryService(s), memAlice, botmemory.LayerGlobal, "", "Third", false)
	e.State, e.Version = botmemory.StateActive, 2
	e.Source = "sneaky"
	if _, err := s.SaveMemory(ctx, 1, e); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("save with edited source: %v", err)
	}
}
