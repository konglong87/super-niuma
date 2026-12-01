package sqlitestore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/prompt"
)

var (
	promptAlice = control.Principal{Scope: "team", Owner: "alice"}
	promptBob   = control.Principal{Scope: "team", Owner: "bob"}
	promptOther = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

var promptBase = time.Date(2026, 12, 1, 10, 3, 0, 0, time.UTC)

// promptClock is a settable clock safe for concurrent use.
type promptClock struct{ ns atomic.Int64 }

func (c *promptClock) now() time.Time  { return time.Unix(0, c.ns.Load()).UTC() }
func (c *promptClock) set(t time.Time) { c.ns.Store(t.UnixNano()) }

func promptService(s *Store) (*prompt.Service, *promptClock) {
	clk := &promptClock{}
	clk.set(promptBase)
	return prompt.NewService(s, clk.now), clk
}

func newSkill(t *testing.T, svc *prompt.Service, p control.Principal, name string) prompt.Prompt {
	t.Helper()
	pr, err := svc.Create(context.Background(), p, prompt.CreateInput{Name: name, Kind: prompt.KindSkill, Body: "Review the change.\nBe brief."})
	if err != nil {
		t.Fatalf("create skill %s: %v", name, err)
	}
	return pr
}

func newRoutine(t *testing.T, svc *prompt.Service, p control.Principal, name, schedule string) prompt.Prompt {
	t.Helper()
	pr, err := svc.Create(context.Background(), p, prompt.CreateInput{Name: name, Kind: prompt.KindRoutine, BotHandle: "coder-a", Body: "Run the nightly checks.", Schedule: schedule})
	if err != nil {
		t.Fatalf("create routine %s: %v", name, err)
	}
	return pr
}

func TestPromptsPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	svc, clk := promptService(s)
	skill := newSkill(t, svc, promptAlice, "review")
	routine := newRoutine(t, svc, promptAlice, "nightly", "*/10 * * * *")
	clk.set(promptBase.Add(45 * time.Minute))
	slot := time.Date(2026, 12, 1, 10, 40, 0, 0, time.UTC)
	fired, err := svc.MarkFired(ctx, routine.ID, slot, routine.Version)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := svc.Update(ctx, promptAlice, skill.ID, skill.Version, prompt.UpdateInput{BotHandle: "coder-a", Body: "Second body."})
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := svc.SetEnabled(ctx, promptAlice, updated.ID, updated.Version, false)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	svc, _ = promptService(s)
	gotSkill, err := svc.Get(ctx, promptAlice, skill.ID)
	if err != nil || gotSkill != disabled {
		t.Fatalf("skill after reopen: %+v %v", gotSkill, err)
	}
	gotRoutine, err := svc.GetByName(ctx, promptAlice, "nightly")
	if err != nil || gotRoutine != fired || !gotRoutine.LastSlot.Equal(slot) {
		t.Fatalf("routine after reopen: %+v %v", gotRoutine, err)
	}
	list, err := svc.List(ctx, promptAlice, true)
	if err != nil || len(list) != 2 || list[0].Name != "nightly" || list[1].Name != "review" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if list, _ = svc.List(ctx, promptAlice, false); len(list) != 1 || list[0].Name != "nightly" {
		t.Fatalf("enabled list: %+v", list)
	}
}

func TestPromptNamesCASAndScopes(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, _ := promptService(s)
	p := newSkill(t, svc, promptAlice, "review")
	if _, err := svc.Create(ctx, promptBob, prompt.CreateInput{Name: "review", Kind: prompt.KindSkill, Body: "x"}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("name taken in scope: %v", err)
	}
	// The same name is free in another scope, and the two do not see each other.
	o := newSkill(t, svc, promptOther, "review")
	if o.ID == p.ID {
		t.Fatal("ids collide")
	}
	if got, err := svc.GetByName(ctx, promptOther, "review"); err != nil || got.ID != o.ID {
		t.Fatalf("other scope name: %+v %v", got, err)
	}
	if _, err := svc.Get(ctx, promptOther, p.ID); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("cross-scope get: %v", err)
	}
	if _, err := svc.Update(ctx, promptOther, p.ID, p.Version, prompt.UpdateInput{Body: "x"}); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("cross-scope update: %v", err)
	}
	if _, err := svc.SetEnabled(ctx, promptOther, p.ID, p.Version, false); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("cross-scope disable: %v", err)
	}
	if _, err := svc.Expand(ctx, promptOther, "review", "x"); err != nil {
		t.Fatalf("other scope expands its own skill: %v", err)
	}
	if list, _ := svc.List(ctx, promptOther, true); len(list) != 1 || list[0].ID != o.ID {
		t.Fatalf("other scope list: %+v", list)
	}
	// Owner and version checks.
	if _, err := svc.Update(ctx, promptBob, p.ID, p.Version, prompt.UpdateInput{Body: "x"}); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner: %v", err)
	}
	u, err := svc.Update(ctx, promptAlice, p.ID, p.Version, prompt.UpdateInput{Body: "Edited."})
	if err != nil || u.Version != 2 || u.Body != "Edited." {
		t.Fatalf("update: %+v %v", u, err)
	}
	if _, err = svc.Update(ctx, promptAlice, p.ID, p.Version, prompt.UpdateInput{Body: "Stale."}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if got, _ := svc.Get(ctx, promptAlice, p.ID); got.Body != "Edited." {
		t.Fatalf("stale write landed: %+v", got)
	}
	// The repository itself refuses to move identity or the fired slot.
	bad := u
	bad.Version, bad.Name = u.Version+1, "renamed"
	if _, err = s.SavePrompt(ctx, u.Version, bad); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("rename: %v", err)
	}
	if _, err = s.db.Exec("UPDATE super_prompts SET name='renamed' WHERE id=?", p.ID); err == nil {
		t.Fatal("trigger let the name change")
	}
	if _, err = s.db.Exec("UPDATE super_prompts SET owner='bob' WHERE id=?", p.ID); err == nil {
		t.Fatal("trigger let the owner change")
	}
}

func TestPromptCapacityPerScope(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, _ := promptService(s)
	for i := 0; i < prompt.MaxPromptsPerScope; i++ {
		newSkill(t, svc, promptAlice, fmt.Sprintf("skill-%03d", i))
	}
	_, err := svc.Create(ctx, promptAlice, prompt.CreateInput{Name: "one-more", Kind: prompt.KindSkill, Body: "x"})
	if !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("over capacity: %v", err)
	}
	// Another scope has its own budget.
	newSkill(t, svc, promptOther, "one-more")
}

func TestPromptDueAndMarkFiredAgainstDatabase(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, clk := promptService(s)
	utc := time.UTC
	routine := newRoutine(t, svc, promptAlice, "every-ten", "*/10 * * * *")
	// A different owner's routine in the same scope is due too; another scope's is not.
	bobs := newRoutine(t, svc, promptBob, "bobs-nightly", "0 * * * *")
	newRoutine(t, svc, promptOther, "elsewhere", "* * * * *")
	newSkill(t, svc, promptAlice, "a-skill")

	now := time.Date(2026, 12, 1, 12, 47, 0, 0, utc)
	clk.set(now)
	due, err := svc.Due(ctx, "team", now)
	if err != nil || len(due) != 2 {
		t.Fatalf("due: %+v %v", due, err)
	}
	// Hours of missed slots collapse to the latest one each.
	if due[0].Prompt.Name != "bobs-nightly" || !due[0].Slot.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, utc)) ||
		due[1].Prompt.Name != "every-ten" || !due[1].Slot.Equal(time.Date(2026, 12, 1, 12, 40, 0, 0, utc)) {
		t.Fatalf("slots: %+v", due)
	}
	fired, err := svc.MarkFired(ctx, routine.ID, due[1].Slot, due[1].Prompt.Version)
	if err != nil {
		t.Fatal(err)
	}
	if fired.Version != routine.Version+1 || !fired.LastSlot.Equal(due[1].Slot) || !fired.UpdatedAt.Equal(now) {
		t.Fatalf("fired: %+v", fired)
	}
	if due, _ = svc.Due(ctx, "team", now); len(due) != 1 || due[0].Prompt.ID != bobs.ID {
		t.Fatalf("after fire: %+v", due)
	}
	// Firing is stored, and the routine's editable fields survive it.
	got, _ := svc.Get(ctx, promptAlice, routine.ID)
	if got != fired || got.Body != routine.Body || got.Schedule != routine.Schedule {
		t.Fatalf("stored: %+v", got)
	}
	// Disabling takes it out of Due; a stale MarkFired on a disabled routine is a conflict.
	off, err := svc.SetEnabled(ctx, promptBob, bobs.ID, bobs.Version, false)
	if err != nil {
		t.Fatal(err)
	}
	if due, _ = svc.Due(ctx, "team", now); len(due) != 0 {
		t.Fatalf("disabled still due: %+v", due)
	}
	if _, err = svc.MarkFired(ctx, bobs.ID, time.Date(2026, 12, 1, 12, 0, 0, 0, utc), off.Version); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("fire disabled: %v", err)
	}
	// The repository alone also refuses a replayed slot and a stale version.
	if _, err = s.MarkPromptFired(ctx, routine.ID, fired.LastSlot, fired.Version, now); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("replayed slot: %v", err)
	}
	if _, err = s.MarkPromptFired(ctx, routine.ID, fired.LastSlot.Add(10*time.Minute), routine.Version, now); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err = s.MarkPromptFired(ctx, "prm-missing", now, 1, now); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestPromptDueUsesTimeZoneAndDaylightSaving(t *testing.T) {
	ctx := context.Background()
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := openTestStore(t)
	svc, clk := promptService(s)
	clk.set(time.Date(2026, 3, 7, 12, 0, 0, 0, ny))
	r := newRoutine(t, svc, promptAlice, "small-hours", "30 2 * * *")
	if due, err := svc.Due(ctx, "team", time.Date(2026, 3, 8, 12, 0, 0, 0, ny)); err != nil || len(due) != 0 {
		t.Fatalf("nonexistent 02:30 fired: %+v %v", due, err)
	}
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, ny)
	clk.set(now)
	due, err := svc.Due(ctx, "team", now)
	if err != nil || len(due) != 1 {
		t.Fatalf("due: %+v %v", due, err)
	}
	// The slot comes back in the caller's zone and is accepted in that zone.
	if due[0].Slot.Location() != ny || !due[0].Slot.Equal(time.Date(2026, 3, 9, 2, 30, 0, 0, ny)) {
		t.Fatalf("slot: %v", due[0].Slot)
	}
	fired, err := svc.MarkFired(ctx, r.ID, due[0].Slot, r.Version)
	if err != nil || !fired.LastSlot.Equal(time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC)) {
		t.Fatalf("fire: %+v %v", fired, err)
	}
	// Fall back: 01:30 happens twice and fires once.
	clk.set(time.Date(2026, 10, 31, 12, 0, 0, 0, ny))
	r2 := newRoutine(t, svc, promptAlice, "twice", "30 1 * * *")
	now = time.Date(2026, 11, 1, 6, 45, 0, 0, time.UTC).In(ny) // 01:45 EST, after the repeat
	clk.set(now)
	due, err = svc.Due(ctx, "team", now)
	if err != nil || len(due) != 2 || due[1].Prompt.ID != r2.ID {
		t.Fatalf("fall back due: %+v %v", due, err)
	}
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC)
	if !due[1].Slot.Equal(first) {
		t.Fatalf("fall back slot: %v", due[1].Slot)
	}
	if _, err = svc.MarkFired(ctx, r2.ID, due[1].Slot, r2.Version); err != nil {
		t.Fatal(err)
	}
	for _, d := range func() []prompt.DueRoutine { x, _ := svc.Due(ctx, "team", now); return x }() {
		if d.Prompt.ID == r2.ID {
			t.Fatalf("repeated 01:30 fired again: %+v", d)
		}
	}
	// The repeated 01:30 (06:30Z) is not a slot, so it is refused.
	if _, err = svc.MarkFired(ctx, r2.ID, time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC).In(ny), r2.Version+1); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("repeated slot accepted: %v", err)
	}
}

// Many processes see the same due slot and race to fire it: exactly one wins.
func TestPromptMarkFiredConcurrentRace(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, clk := promptService(s)
	r := newRoutine(t, svc, promptAlice, "every-ten", "*/10 * * * *")
	now := time.Date(2026, 12, 1, 10, 47, 0, 0, time.UTC)
	clk.set(now)
	due, err := svc.Due(ctx, "team", now)
	if err != nil || len(due) != 1 {
		t.Fatalf("due: %+v %v", due, err)
	}
	const racers = 16
	var wins, conflicts atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.MarkFired(ctx, r.ID, due[0].Slot, due[0].Prompt.Version)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, control.ErrConflict):
				conflicts.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != racers-1 {
		t.Fatalf("wins %d conflicts %d", wins.Load(), conflicts.Load())
	}
	got, _ := svc.Get(ctx, promptAlice, r.ID)
	if got.Version != r.Version+1 || !got.LastSlot.Equal(due[0].Slot) {
		t.Fatalf("stored: %+v", got)
	}

	// The same race one level down, with an editor in the mix: still one winner per version.
	next := due[0].Slot.Add(10 * time.Minute)
	clk.set(next.Add(time.Minute))
	wins.Store(0)
	start = make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i == 0 {
				_, err := svc.Update(ctx, promptAlice, r.ID, got.Version, prompt.UpdateInput{BotHandle: "coder-a", Body: "Edited.", Schedule: "*/10 * * * *"})
				if err == nil {
					wins.Add(1)
				}
				return
			}
			if _, err := svc.MarkFired(ctx, r.ID, next, got.Version); err == nil {
				wins.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("editor and firers produced %d winners for one version", wins.Load())
	}
}

func TestPromptExpandAgainstDatabase(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc, _ := promptService(s)
	p := newSkill(t, svc, promptAlice, "review")
	got, err := svc.Expand(ctx, promptAlice, "review", "the parser")
	if err != nil || got != p.Body+prompt.ExpandSeparator+"the parser" {
		t.Fatalf("expand: %q %v", got, err)
	}
	long := strings.Repeat("x", prompt.MaxExpandedBytes)
	if got, err = svc.Expand(ctx, promptAlice, "review", long); !errors.Is(err, control.ErrInvalid) || got != "" {
		t.Fatalf("too long: %d %v", len(got), err)
	}
}
