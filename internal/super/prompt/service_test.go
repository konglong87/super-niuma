package prompt

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
)

var (
	alice = control.Principal{Scope: "team", Owner: "alice"}
	bob   = control.Principal{Scope: "team", Owner: "bob"}
	other = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func newTestService(opts ...Option) (*Service, *clock) {
	clk := &clock{t: time.Date(2026, 12, 1, 10, 3, 0, 0, time.UTC)}
	return NewService(newFakeRepo(), clk.now, opts...), clk
}

func skillInput(name string) CreateInput {
	return CreateInput{Name: name, Kind: KindSkill, Body: "Review the change.\nBe brief."}
}

func routineInput(name, schedule string) CreateInput {
	return CreateInput{Name: name, Kind: KindRoutine, BotHandle: "coder-a", Body: "Run the nightly checks.", Schedule: schedule}
}

func invalid(t *testing.T, label string, err error) {
	t.Helper()
	if !errors.Is(err, control.ErrInvalid) {
		t.Errorf("%s: got %v, want ErrInvalid", label, err)
	}
}

func TestCreateValidatesNames(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	for _, name := range []string{"ab", "a-1", "review", "a" + strings.Repeat("b", 31)} {
		if _, err := svc.Create(ctx, alice, skillInput(name)); err != nil {
			t.Errorf("name %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"", "a", "1ab", "-ab", "Ab", "a_b", "a b", "a.b", "é-é", "a" + strings.Repeat("b", 32)} {
		_, err := svc.Create(ctx, alice, skillInput(name))
		invalid(t, "name "+name, err)
	}
}

func TestCreateValidatesBodyAndKind(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	good := skillInput("good-skill")
	good.Body = strings.Repeat("x", MaxBodyBytes)
	if _, err := svc.Create(ctx, alice, good); err != nil {
		t.Fatalf("8 KiB body rejected: %v", err)
	}
	for label, mut := range map[string]func(*CreateInput){
		"empty body":     func(in *CreateInput) { in.Body = "" },
		"blank body":     func(in *CreateInput) { in.Body = " \n\t" },
		"oversize body":  func(in *CreateInput) { in.Body = strings.Repeat("x", MaxBodyBytes+1) },
		"control char":   func(in *CreateInput) { in.Body = "a\x00b" },
		"carriage ret":   func(in *CreateInput) { in.Body = "a\r\nb" },
		"bad utf8":       func(in *CreateInput) { in.Body = "a\xffb" },
		"unknown kind":   func(in *CreateInput) { in.Kind = "job" },
		"empty kind":     func(in *CreateInput) { in.Kind = "" },
		"skill schedule": func(in *CreateInput) { in.Schedule = "* * * * *" },
		"bad bot handle": func(in *CreateInput) { in.BotHandle = "Not A Handle" },
	} {
		in := skillInput("other-skill")
		mut(&in)
		_, err := svc.Create(ctx, alice, in)
		invalid(t, label, err)
	}
	_, err := svc.Create(ctx, control.Principal{Scope: "bad scope", Owner: "alice"}, skillInput("skill-x"))
	invalid(t, "principal", err)
	// A skill may name a bot.
	in := skillInput("bound-skill")
	in.BotHandle = "coder-a"
	if p, err := svc.Create(ctx, alice, in); err != nil || p.BotHandle != "coder-a" || !p.Enabled || p.Version != 1 {
		t.Fatalf("bound skill: %+v %v", p, err)
	}
}

func TestRoutineNeedsBotAndSchedule(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	in := routineInput("nightly", "0 3 * * *")
	in.BotHandle = ""
	_, err := svc.Create(ctx, alice, in)
	invalid(t, "routine without bot", err)
	for _, schedule := range []string{"", "0 3 * *", "61 3 * * *", "@daily", "0 3 * * * *"} {
		_, err = svc.Create(ctx, alice, routineInput("nightly", schedule))
		invalid(t, "schedule "+schedule, err)
	}
	p, err := svc.Create(ctx, alice, routineInput("nightly", "  0   3 * * * "))
	if err != nil || p.Schedule != "0 3 * * *" || p.Kind != KindRoutine {
		t.Fatalf("routine: %+v %v", p, err)
	}
	// Updates keep the same rules.
	_, err = svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{BotHandle: "", Body: "x", Schedule: "0 3 * * *"})
	invalid(t, "update drops bot", err)
	_, err = svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{BotHandle: "coder-a", Body: "x", Schedule: "nope"})
	invalid(t, "update bad cron", err)
	u, err := svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{BotHandle: "coder-b", Body: "New text.", Schedule: "5 4 * * 1"})
	if err != nil || u.Version != 2 || u.BotHandle != "coder-b" || u.Schedule != "5 4 * * 1" || u.Name != p.Name || u.Kind != KindRoutine {
		t.Fatalf("update: %+v %v", u, err)
	}
	// A skill cannot gain a schedule through Update.
	s, err := svc.Create(ctx, alice, skillInput("plain-skill"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Update(ctx, alice, s.ID, s.Version, UpdateInput{Body: "x", Schedule: "* * * * *"})
	invalid(t, "skill with schedule", err)
}

func TestBotCheck(t *testing.T) {
	ctx := context.Background()
	known := func(_ context.Context, _ control.Principal, handle string) error {
		if handle == "coder-a" {
			return nil
		}
		return control.ErrNotFound
	}
	svc, _ := newTestService(WithBotCheck(known))
	in := routineInput("nightly", "0 3 * * *")
	in.BotHandle = "ghost"
	_, err := svc.Create(ctx, alice, in)
	invalid(t, "unknown bot", err)
	p, err := svc.Create(ctx, alice, routineInput("nightly", "0 3 * * *"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{BotHandle: "ghost", Body: "x", Schedule: p.Schedule})
	invalid(t, "update to unknown bot", err)
	boom := errors.New("boom")
	svc, _ = newTestService(WithBotCheck(func(context.Context, control.Principal, string) error { return boom }))
	if _, err = svc.Create(ctx, alice, routineInput("nightly", "0 3 * * *")); !errors.Is(err, boom) {
		t.Fatalf("check error not passed through: %v", err)
	}
}

func TestCASOwnerAndScope(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	p, err := svc.Create(ctx, alice, skillInput("review"))
	if err != nil {
		t.Fatal(err)
	}
	// Names are unique per scope, whoever owns them, but free in another scope.
	if _, err = svc.Create(ctx, bob, skillInput("review")); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err = svc.Create(ctx, other, skillInput("review")); err != nil {
		t.Fatalf("same name in another scope: %v", err)
	}
	// Another owner is denied, another scope sees nothing.
	if _, err = svc.Get(ctx, bob, p.ID); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner get: %v", err)
	}
	if _, err = svc.Update(ctx, bob, p.ID, p.Version, UpdateInput{Body: "x"}); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner update: %v", err)
	}
	if _, err = svc.SetEnabled(ctx, bob, p.ID, p.Version, false); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner disable: %v", err)
	}
	if _, err = svc.Get(ctx, other, p.ID); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope get: %v", err)
	}
	// Stale and zero versions.
	u, err := svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{Body: "Second body."})
	if err != nil || u.Version != p.Version+1 {
		t.Fatalf("update: %+v %v", u, err)
	}
	if _, err = svc.Update(ctx, alice, p.ID, p.Version, UpdateInput{Body: "Stale body."}); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err = svc.SetEnabled(ctx, alice, p.ID, p.Version, false); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale disable: %v", err)
	}
	_, err = svc.Update(ctx, alice, p.ID, 0, UpdateInput{Body: "x"})
	invalid(t, "zero version", err)
	// Disabled prompts leave the default listing.
	d, err := svc.SetEnabled(ctx, alice, p.ID, u.Version, false)
	if err != nil || d.Enabled {
		t.Fatalf("disable: %+v %v", d, err)
	}
	if list, _ := svc.List(ctx, alice, false); len(list) != 0 {
		t.Fatalf("disabled listed: %+v", list)
	}
	if list, _ := svc.List(ctx, alice, true); len(list) != 1 {
		t.Fatalf("disabled hidden: %+v", list)
	}
	if list, _ := svc.List(ctx, bob, true); len(list) != 0 {
		t.Fatalf("other owner listed: %+v", list)
	}
}

func dueNames(due []DueRoutine) []string {
	names := []string{}
	for _, d := range due {
		names = append(names, d.Prompt.Name)
	}
	return names
}

func TestDueReturnsOnlyTheLatestMissedSlot(t *testing.T) {
	ctx := context.Background()
	svc, clk := newTestService()
	// Created at 10:03.
	p, err := svc.Create(ctx, alice, routineInput("every-ten", "*/10 * * * *"))
	if err != nil {
		t.Fatal(err)
	}
	utc := time.UTC
	// Before the first slot after creation: nothing (10:00 is before creation).
	if due, err := svc.Due(ctx, "team", at(utc, 2026, 12, 1, 10, 9)); err != nil || len(due) != 0 {
		t.Fatalf("early: %+v %v", due, err)
	}
	// Four slots were missed (10:10..10:40): only 10:40 is due.
	due, err := svc.Due(ctx, "team", at(utc, 2026, 12, 1, 10, 47))
	if err != nil || len(due) != 1 || !due[0].Slot.Equal(at(utc, 2026, 12, 1, 10, 40)) || due[0].Prompt.ID != p.ID {
		t.Fatalf("missed slots: %+v %v", due, err)
	}
	clk.set(at(utc, 2026, 12, 1, 10, 47))
	fired, err := svc.MarkFired(ctx, p.ID, due[0].Slot, due[0].Prompt.Version)
	if err != nil || !fired.LastSlot.Equal(at(utc, 2026, 12, 1, 10, 40)) || fired.Version != p.Version+1 {
		t.Fatalf("mark: %+v %v", fired, err)
	}
	if due, _ = svc.Due(ctx, "team", at(utc, 2026, 12, 1, 10, 49)); len(due) != 0 {
		t.Fatalf("fired slot due again: %+v", due)
	}
	// A long outage after that: one slot again, never the earlier ones.
	due, _ = svc.Due(ctx, "team", at(utc, 2026, 12, 3, 8, 5))
	if len(due) != 1 || !due[0].Slot.Equal(at(utc, 2026, 12, 3, 8, 0)) {
		t.Fatalf("after outage: %+v", due)
	}
	// Disabled routines, skills and other scopes are never due.
	if _, err = svc.Create(ctx, alice, skillInput("a-skill")); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Create(ctx, other, routineInput("other-scope", "* * * * *")); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetEnabled(ctx, alice, p.ID, fired.Version, false); err != nil {
		t.Fatal(err)
	}
	due, err = svc.Due(ctx, "team", at(utc, 2026, 12, 3, 8, 5))
	if err != nil || len(due) != 0 {
		t.Fatalf("disabled/skill/other scope due: %+v %v", due, err)
	}
	_, err = svc.Due(ctx, "bad scope", at(utc, 2026, 12, 3, 8, 5))
	invalid(t, "scope", err)
	_, err = svc.Due(ctx, "team", time.Time{})
	invalid(t, "zero now", err)
}

func TestDueOrderAndOwners(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	for _, c := range []struct {
		p        control.Principal
		name     string
		schedule string
	}{{alice, "zeta", "30 10 * * *"}, {bob, "alpha", "30 10 * * *"}, {alice, "early", "5 10 * * *"}} {
		if _, err := svc.Create(ctx, c.p, routineInput(c.name, c.schedule)); err != nil {
			t.Fatal(err)
		}
	}
	// "early" was created at 10:03, so its 10:05 slot counts.
	due, err := svc.Due(ctx, "team", at(time.UTC, 2026, 12, 1, 11, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(dueNames(due), ","); got != "early,alpha,zeta" {
		t.Fatalf("order %s", got)
	}
}

func TestDueHonoursCallerTimeZone(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService() // created 2026-12-01 10:03Z
	if _, err := svc.Create(ctx, alice, routineInput("morning", "0 9 * * *")); err != nil {
		t.Fatal(err)
	}
	tokyo := mustLoc(t, "Asia/Tokyo")
	now := at(time.UTC, 2026, 12, 2, 1, 0) // 10:00 in Tokyo on Dec 2
	inTokyo, err := svc.Due(ctx, "team", now.In(tokyo))
	if err != nil || len(inTokyo) != 1 || !inTokyo[0].Slot.Equal(at(tokyo, 2026, 12, 2, 9, 0)) {
		t.Fatalf("tokyo: %+v %v", inTokyo, err)
	}
	// In UTC the 09:00 slot of Dec 2 has not come yet.
	if inUTC, err := svc.Due(ctx, "team", now); err != nil || len(inUTC) != 0 {
		t.Fatalf("utc: %+v %v", inUTC, err)
	}
}

func TestDueAcrossDaylightSavingJump(t *testing.T) {
	ctx := context.Background()
	ny := mustLoc(t, "America/New_York")
	svc, clk := newTestService()
	clk.set(at(ny, 2026, 3, 7, 12, 0))
	if _, err := svc.Create(ctx, alice, routineInput("small-hours", "30 2 * * *")); err != nil {
		t.Fatal(err)
	}
	// The night 02:30 does not exist: nothing is due the morning after.
	if due, _ := svc.Due(ctx, "team", at(ny, 2026, 3, 8, 12, 0)); len(due) != 0 {
		t.Fatalf("skipped hour fired: %+v", due)
	}
	due, _ := svc.Due(ctx, "team", at(ny, 2026, 3, 9, 12, 0))
	if len(due) != 1 || !due[0].Slot.Equal(at(ny, 2026, 3, 9, 2, 30)) {
		t.Fatalf("next night: %+v", due)
	}
}

func TestMarkFiredRules(t *testing.T) {
	ctx := context.Background()
	svc, clk := newTestService()
	utc := time.UTC
	p, err := svc.Create(ctx, alice, routineInput("every-ten", "*/10 * * * *"))
	if err != nil {
		t.Fatal(err)
	}
	clk.set(at(utc, 2026, 12, 1, 11, 0))
	_, err = svc.MarkFired(ctx, "bad id!", at(utc, 2026, 12, 1, 10, 10), 1)
	invalid(t, "bad id", err)
	_, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 10), 0)
	invalid(t, "zero version", err)
	_, err = svc.MarkFired(ctx, p.ID, time.Time{}, 1)
	invalid(t, "zero slot", err)
	_, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 15), 1)
	invalid(t, "off-schedule slot", err)
	_, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 11, 10), 1)
	invalid(t, "future slot", err)
	_, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 0), 1)
	invalid(t, "slot before creation", err)
	if _, err = svc.MarkFired(ctx, "prm-0000", at(utc, 2026, 12, 1, 10, 10), 1); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	s, err := svc.Create(ctx, alice, skillInput("a-skill"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.MarkFired(ctx, s.ID, at(utc, 2026, 12, 1, 10, 10), 1)
	invalid(t, "skill", err)

	// The first fire wins; the same slot cannot fire again, with the old or the new version.
	got, err := svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 30), 1)
	if err != nil || got.Version != 2 {
		t.Fatalf("first fire: %+v %v", got, err)
	}
	if _, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 30), 1); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("same slot, old version: %v", err)
	}
	if _, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 30), 2); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("same slot, new version: %v", err)
	}
	// An older slot cannot rewind the record.
	if _, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 20), 2); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("older slot: %v", err)
	}
	if _, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 40), 1); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale version, later slot: %v", err)
	}
	if _, err = svc.MarkFired(ctx, p.ID, at(utc, 2026, 12, 1, 10, 40), 2); err != nil {
		t.Fatalf("later slot: %v", err)
	}
}

func TestExpand(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	p, err := svc.Create(ctx, alice, CreateInput{Name: "review", Kind: KindSkill, Body: "Review the change.\nBe brief."})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Expand(ctx, alice, "review", "please look at the parser")
	want := "Review the change.\nBe brief." + ExpandSeparator + "please look at the parser"
	if err != nil || got != want {
		t.Fatalf("expand: %q %v", got, err)
	}
	// Exactly the limit fits; one byte more is refused, never truncated.
	fill := MaxExpandedBytes - len(p.Body) - len(ExpandSeparator)
	if got, err = svc.Expand(ctx, alice, "review", strings.Repeat("x", fill)); err != nil || len(got) != MaxExpandedBytes {
		t.Fatalf("at the limit: %d %v", len(got), err)
	}
	if got, err = svc.Expand(ctx, alice, "review", strings.Repeat("x", fill+1)); !errors.Is(err, control.ErrInvalid) || got != "" {
		t.Fatalf("over the limit: %d %v", len(got), err)
	}
	// A body of the maximum size leaves no room for any text.
	_, err = svc.Create(ctx, alice, CreateInput{Name: "big", Kind: KindSkill, Body: strings.Repeat("b", MaxBodyBytes)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Expand(ctx, alice, "big", "x")
	invalid(t, "full body plus text", err)
	_, err = svc.Expand(ctx, alice, "review", "  \n")
	invalid(t, "blank text", err)
	_, err = svc.Expand(ctx, alice, "review", "bad \xff text")
	invalid(t, "bad utf8", err)
	_, err = svc.Expand(ctx, alice, "Not A Name", "x")
	invalid(t, "bad name", err)
	if _, err = svc.Expand(ctx, alice, "missing", "x"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("unknown skill: %v", err)
	}
	if _, err = svc.Expand(ctx, other, "review", "x"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope: %v", err)
	}
	if _, err = svc.Expand(ctx, bob, "review", "x"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner: %v", err)
	}
	if _, err = svc.Create(ctx, alice, routineInput("nightly", "0 3 * * *")); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Expand(ctx, alice, "nightly", "x")
	invalid(t, "routine as skill", err)
	if _, err = svc.SetEnabled(ctx, alice, p.ID, p.Version, false); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Expand(ctx, alice, "review", "x"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("disabled skill: %v", err)
	}
}
