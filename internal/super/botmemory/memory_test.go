package botmemory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

func TestNormalizeAndID(t *testing.T) {
	if got := NormalizeText("  Hello \t\n  World  x  "); got != "Hello World x" {
		t.Fatalf("normalize: %q", got)
	}
	same := EntryID("s", LayerBot, "coder-a", "Use  TABS\n")
	if same != EntryID("s", LayerBot, "coder-a", " use tabs") {
		t.Fatal("whitespace and ASCII case must not change the id")
	}
	for name, other := range map[string]string{
		"scope": EntryID("t", LayerBot, "coder-a", "use tabs"),
		"layer": EntryID("s", LayerChat, "coder-a", "use tabs"),
		"key":   EntryID("s", LayerBot, "coder-b", "use tabs"),
		"text":  EntryID("s", LayerBot, "coder-a", "use spaces"),
		// Only ASCII letters fold: other scripts keep their case.
		"unicode": EntryID("s", LayerBot, "coder-a", "use tabs É"),
	} {
		if other == same {
			t.Errorf("%s must change the id", name)
		}
	}
	if EntryID("s", LayerBot, "k", "É") == EntryID("s", LayerBot, "k", "é") {
		t.Error("non-ASCII letters are not folded")
	}
}

func TestValidKeyAndText(t *testing.T) {
	for _, tc := range []struct {
		l  Layer
		k  string
		ok bool
	}{
		{LayerGlobal, "", true}, {LayerGlobal, "x", false},
		{LayerBot, "coder-a", true}, {LayerBot, "", false}, {LayerBot, "Coder", false}, {LayerBot, "a", false},
		{LayerChat, "oc_123", true}, {LayerChat, "", false}, {LayerChat, "a\nb", false}, {LayerChat, "a\x00b", false},
		{LayerChat, strings.Repeat("a", 256), true}, {LayerChat, strings.Repeat("a", 257), false},
		{LayerUser, "ou 张三", true}, {LayerUser, "bad\xff", false}, {LayerUser, "a b", false},
		{Layer("team"), "x", false},
	} {
		if got := ValidKey(tc.l, tc.k); got != tc.ok {
			t.Errorf("ValidKey(%s,%q)=%v", tc.l, tc.k, got)
		}
	}
	if ValidText("") || ValidText(" a") || ValidText("a  b") || ValidText("a\x00") || !ValidText("ok") {
		t.Error("ValidText accepts or rejects the wrong input")
	}
	if !ValidText(strings.Repeat("a", MaxTextBytes)) || ValidText(strings.Repeat("a", MaxTextBytes+1)) {
		t.Error("text limit is not enforced in bytes")
	}
	if !ValidText(strings.Repeat("é", MaxTextBytes/2)) || ValidText(strings.Repeat("é", MaxTextBytes/2+1)) {
		t.Error("multi-byte text must be counted in bytes")
	}
}

func TestCanMove(t *testing.T) {
	states := []State{StateCandidate, StateActive, StateRejected, StateArchived}
	legal := map[[2]State]bool{
		{StateCandidate, StateActive}: true, {StateCandidate, StateRejected}: true,
		{StateActive, StateArchived}: true, {StateArchived, StateActive}: true,
	}
	for _, from := range states {
		for _, to := range states {
			if CanMove(from, to) != legal[[2]State{from, to}] {
				t.Errorf("CanMove(%s,%s)=%v", from, to, CanMove(from, to))
			}
		}
	}
}

// fakeRepo is an in-memory Repository, enough to exercise Recall's budget.
type fakeRepo struct{ entries []Entry }

func (f *fakeRepo) InsertMemory(context.Context, Entry) (Entry, bool, error) {
	return Entry{}, false, control.ErrUnavailable
}
func (f *fakeRepo) GetMemory(context.Context, string, string) (Entry, error) {
	return Entry{}, control.ErrNotFound
}
func (f *fakeRepo) ListMemory(context.Context, string, string, State) ([]Entry, error) {
	return nil, nil
}
func (f *fakeRepo) SaveMemory(context.Context, uint64, Entry) (Entry, error) {
	return Entry{}, control.ErrUnavailable
}
func (f *fakeRepo) ListActiveMemory(_ context.Context, scope string, l Layer, key string, limit int) ([]Entry, error) {
	out := []Entry{}
	for _, e := range f.entries {
		if e.Scope == scope && e.Layer == l && e.Key == key && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func fakeEntry(l Layer, key, text string) Entry {
	return Entry{Scope: "team", Layer: l, Key: key, Text: text, State: StateActive}
}

func TestRecallBudgetDropsWholeEntries(t *testing.T) {
	ctx := context.Background()
	big := strings.Repeat("a", 1000)
	repo := &fakeRepo{entries: []Entry{
		fakeEntry(LayerGlobal, "", big+"1"), fakeEntry(LayerGlobal, "", big+"2"), fakeEntry(LayerGlobal, "", big+"3"),
		fakeEntry(LayerBot, "coder-a", "tiny"),
	}}
	got, err := NewService(repo, nil).Recall(ctx, "team", RecallKey{Bot: "coder-a"})
	if err != nil || len(got) != 2 {
		t.Fatalf("want the first two global entries, got %d %v", len(got), err)
	}
	total := 0
	for _, e := range got {
		total += len(e.Text)
		if len(e.Text) != 1001 {
			t.Fatalf("an entry was cut: %d bytes", len(e.Text))
		}
	}
	if total > MaxRecallBytes {
		t.Fatalf("over budget: %d", total)
	}
}

func TestRecallCountLimitAndSkippedLayers(t *testing.T) {
	ctx := context.Background()
	repo := &fakeRepo{}
	for i := 0; i < 30; i++ {
		repo.entries = append(repo.entries, fakeEntry(LayerGlobal, "", fmt.Sprintf("g%02d", i)))
	}
	repo.entries = append(repo.entries, fakeEntry(LayerBot, "coder-a", "b"), fakeEntry(LayerChat, "c1", "c"))
	svc := NewService(repo, time.Now)
	got, err := svc.Recall(ctx, "team", RecallKey{Bot: "coder-a", Chat: "c1"})
	if err != nil || len(got) != MaxRecallEntries || got[len(got)-1].Layer != LayerGlobal {
		t.Fatalf("count limit: %d %v", len(got), err)
	}
	// No bot or chat given: only the global layer is read.
	got, err = svc.Recall(ctx, "team", RecallKey{})
	if err != nil || len(got) != MaxRecallEntries {
		t.Fatalf("empty key: %d %v", len(got), err)
	}
	for _, bad := range []RecallKey{{Bot: "Bad"}, {Chat: "a\nb"}, {User: strings.Repeat("u", 300)}} {
		if _, err = svc.Recall(ctx, "team", bad); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err = svc.Recall(ctx, "bad scope", RecallKey{}); !errors.Is(err, control.ErrInvalid) {
		t.Errorf("scope: %v", err)
	}
}
