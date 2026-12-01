package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/task"
)

var (
	alice = control.Principal{Scope: "team", Owner: "alice"}
	bob   = control.Principal{Scope: "team", Owner: "bob"}
	other = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

func testService(repo Repository, opts ...Option) *Service {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return NewService(repo, func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) }, opts...)
}

func input(handle string) CreateInput {
	return CreateInput{Handle: handle, DisplayName: "Coder", Responsibility: "Writes and fixes Go code.", ProfileID: "coder-profile", Role: RoleWorker}
}

func mustCreate(t *testing.T, s *Service, p control.Principal, handle string) Bot {
	t.Helper()
	b, err := s.Create(context.Background(), p, input(handle))
	if err != nil {
		t.Fatalf("create %s: %v", handle, err)
	}
	return b
}

func TestCreateStoresEnabledBotAtVersionOne(t *testing.T) {
	s := testService(newFakeRepo())
	b := mustCreate(t, s, alice, "coder-a")
	if b.Scope != "team" || b.Owner != "alice" || b.Handle != "coder-a" || !b.Enabled || b.Version != 1 || b.Role != RoleWorker || !b.CreatedAt.Equal(b.UpdatedAt) {
		t.Fatalf("unexpected bot: %+v", b)
	}
	got, err := s.Get(context.Background(), alice, "coder-a")
	if err != nil || got != b {
		t.Fatalf("get: %+v %v", got, err)
	}
}

func TestHandleFormat(t *testing.T) {
	valid := []string{"ab", "coder-a", "a1", "a-b-c", "a" + strings.Repeat("b", 31), "r2-d2"}
	invalid := []string{"", "a", "A1", "Coder", "1abc", "-abc", "a_b", "a.b", "a b", "@coder", "ab\n", "é1", "a" + strings.Repeat("b", 32), "ab/c"}
	for _, h := range valid {
		if !ValidHandle(h) {
			t.Errorf("%q should be valid", h)
		}
		if _, err := testService(newFakeRepo()).Create(context.Background(), alice, input(h)); err != nil {
			t.Errorf("create %q: %v", h, err)
		}
	}
	for _, h := range invalid {
		if ValidHandle(h) {
			t.Errorf("%q should be invalid", h)
		}
		if _, err := testService(newFakeRepo()).Create(context.Background(), alice, input(h)); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("create %q: %v", h, err)
		}
	}
}

func TestDuplicateHandleInScopeConflictsEvenAcrossOwners(t *testing.T) {
	s := testService(newFakeRepo())
	mustCreate(t, s, alice, "coder-a")
	for _, p := range []control.Principal{alice, bob} {
		if _, err := s.Create(context.Background(), p, input("coder-a")); !errors.Is(err, control.ErrConflict) {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	// The same handle is free in another scope.
	mustCreate(t, s, other, "coder-a")
}

func TestHandleIsImmutable(t *testing.T) {
	s := testService(newFakeRepo())
	b := mustCreate(t, s, alice, "coder-a")
	updated, err := s.Update(context.Background(), alice, "coder-a", b.Version, UpdateInput{DisplayName: "Renamed", Responsibility: "New job.", ProfileID: "other-profile", Role: RoleReviewer})
	if err != nil || updated.Handle != "coder-a" || updated.CreatedAt != b.CreatedAt || updated.Owner != b.Owner || !updated.Enabled {
		t.Fatalf("update: %+v %v", updated, err)
	}
	// Updating addresses the bot by its handle only; there is no way to rename
	// it, and an unknown handle is not created by Update.
	if _, err = s.Update(context.Background(), alice, "coder-b", 1, UpdateInput{DisplayName: "x", Responsibility: "y", ProfileID: "p", Role: RoleWorker}); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("update of unknown handle: %v", err)
	}
	if list, _ := s.List(context.Background(), alice, true); len(list) != 1 || list[0].Handle != "coder-a" {
		t.Fatalf("roster changed: %+v", list)
	}
}

func TestResponsibilityLimits(t *testing.T) {
	s := testService(newFakeRepo())
	ok := []string{"x", "Line one.\nLine two.", strings.Repeat("a", MaxResponsibilityBytes), "负责写代码"}
	bad := []string{"", "   ", strings.Repeat("a", MaxResponsibilityBytes+1), strings.Repeat("好", MaxResponsibilityBytes/3+1),
		"tab\there", "nul\x00byte", "bell\a", "esc\x1b[0m", "cr\rlf", "del\x7f", "c1\u0085", "sep line", "para sep", "bad\xffutf8"}
	for i, r := range ok {
		in := input(fmt.Sprintf("ok-%d", i))
		in.Responsibility = r
		if _, err := s.Create(context.Background(), alice, in); err != nil {
			t.Errorf("%q: %v", r, err)
		}
	}
	for i, r := range bad {
		in := input(fmt.Sprintf("bad-%d", i))
		in.Responsibility = r
		if _, err := s.Create(context.Background(), alice, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%q: %v", r, err)
		}
	}
	// Update enforces the same rules.
	b, _ := s.Get(context.Background(), alice, "ok-0")
	for _, r := range bad {
		if _, err := s.Update(context.Background(), alice, "ok-0", b.Version, UpdateInput{DisplayName: "n", Responsibility: r, ProfileID: "p", Role: RoleWorker}); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("update %q: %v", r, err)
		}
	}
}

func TestDisplayNameAndProfileIDValidation(t *testing.T) {
	s := testService(newFakeRepo())
	cases := map[string]func(*CreateInput){
		"empty name":      func(in *CreateInput) { in.DisplayName = "" },
		"blank name":      func(in *CreateInput) { in.DisplayName = "  " },
		"long name":       func(in *CreateInput) { in.DisplayName = strings.Repeat("n", MaxDisplayNameBytes+1) },
		"newline in name": func(in *CreateInput) { in.DisplayName = "a\nb" },
		"empty profile":   func(in *CreateInput) { in.ProfileID = "" },
		"spaced profile":  func(in *CreateInput) { in.ProfileID = "has space" },
	}
	for name, mutate := range cases {
		in := input("coder-a")
		mutate(&in)
		if _, err := s.Create(context.Background(), alice, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Create(context.Background(), control.Principal{Scope: "team"}, input("coder-a")); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("empty owner: %v", err)
	}
}

func TestRoleIsWorkerOrReviewer(t *testing.T) {
	s := testService(newFakeRepo())
	for _, r := range []Role{RoleWorker, RoleReviewer} {
		in := input("bot-" + string(r))
		in.Role = r
		if _, err := s.Create(context.Background(), alice, in); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}
	b := mustCreate(t, s, alice, "coder-a")
	for _, r := range []Role{"", "admin", "Worker", "supervisor"} {
		in := input("x-" + string(r))
		in.Role = r
		if _, err := s.Create(context.Background(), alice, in); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("create %q: %v", r, err)
		}
		if _, err := s.Update(context.Background(), alice, "coder-a", b.Version, UpdateInput{DisplayName: "n", Responsibility: "r", ProfileID: "p", Role: r}); !errors.Is(err, control.ErrInvalid) {
			t.Errorf("update %q: %v", r, err)
		}
	}
}

func TestUpdateAndSetEnabledAreCAS(t *testing.T) {
	ctx := context.Background()
	s := testService(newFakeRepo())
	b := mustCreate(t, s, alice, "coder-a")
	in := UpdateInput{DisplayName: "New", Responsibility: "New job.", ProfileID: "p2", Role: RoleReviewer}
	updated, err := s.Update(ctx, alice, "coder-a", b.Version, in)
	if err != nil || updated.Version != 2 || updated.DisplayName != "New" || updated.Role != RoleReviewer || !updated.UpdatedAt.After(b.UpdatedAt) {
		t.Fatalf("update: %+v %v", updated, err)
	}
	// A stale version fails and changes nothing.
	if _, err = s.Update(ctx, alice, "coder-a", b.Version, in); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err = s.SetEnabled(ctx, alice, "coder-a", b.Version, false); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale SetEnabled: %v", err)
	}
	if _, err = s.SetEnabled(ctx, alice, "coder-a", 0, false); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("zero version: %v", err)
	}
	off, err := s.SetEnabled(ctx, alice, "coder-a", updated.Version, false)
	if err != nil || off.Enabled || off.Version != 3 || off.DisplayName != "New" {
		t.Fatalf("disable: %+v %v", off, err)
	}
	on, err := s.SetEnabled(ctx, alice, "coder-a", off.Version, true)
	if err != nil || !on.Enabled || on.Version != 4 {
		t.Fatalf("enable: %+v %v", on, err)
	}
}

func TestConcurrentUpdatesOnlyOneWins(t *testing.T) {
	ctx := context.Background()
	s := testService(newFakeRepo())
	b := mustCreate(t, s, alice, "coder-a")
	const n = 8
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			_, err := s.SetEnabled(ctx, alice, "coder-a", b.Version, i%2 == 0)
			results <- err
		}()
	}
	wins := 0
	for i := 0; i < n; i++ {
		err := <-results
		if err == nil {
			wins++
		} else if !errors.Is(err, control.ErrConflict) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d writers won", wins)
	}
}

func TestOwnerAndScopeIsolation(t *testing.T) {
	ctx := context.Background()
	s := testService(newFakeRepo())
	b := mustCreate(t, s, alice, "coder-a")
	if _, err := s.Get(ctx, bob, "coder-a"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner get: %v", err)
	}
	if _, err := s.Update(ctx, bob, "coder-a", b.Version, UpdateInput{DisplayName: "n", Responsibility: "r", ProfileID: "p", Role: RoleWorker}); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner update: %v", err)
	}
	if _, err := s.SetEnabled(ctx, bob, "coder-a", b.Version, false); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner disable: %v", err)
	}
	// Owner is checked before the version, so a wrong owner learns nothing.
	if _, err := s.SetEnabled(ctx, bob, "coder-a", 99, false); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner stale: %v", err)
	}
	if list, err := s.List(ctx, bob, true); err != nil || len(list) != 0 {
		t.Fatalf("other owner list: %+v %v", list, err)
	}
	// Another scope cannot see the bot at all.
	if _, err := s.Get(ctx, other, "coder-a"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope get: %v", err)
	}
	if _, err := s.SetEnabled(ctx, other, "coder-a", b.Version, false); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope disable: %v", err)
	}
	if list, err := s.List(ctx, other, true); err != nil || len(list) != 0 {
		t.Fatalf("other scope list: %+v %v", list, err)
	}
	if got, err := s.Get(ctx, alice, "coder-a"); err != nil || !got.Enabled || got.Version != 1 {
		t.Fatalf("bot changed by a denied call: %+v %v", got, err)
	}
	if _, err := s.Get(ctx, alice, "Not-A-Handle"); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("bad handle get: %v", err)
	}
}

func TestScopeHoldsAtMostThirtyTwoBots(t *testing.T) {
	ctx := context.Background()
	s := testService(newFakeRepo())
	for i := 0; i < MaxBotsPerScope; i++ {
		mustCreate(t, s, alice, fmt.Sprintf("bot-%02d", i))
	}
	if _, err := s.Create(ctx, alice, input("one-too-many")); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("33rd bot: %v", err)
	}
	// The cap counts the whole scope and disabled bots, but not other scopes.
	if _, err := s.Create(ctx, bob, input("bob-bot")); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("other owner, same scope: %v", err)
	}
	b, _ := s.Get(ctx, alice, "bot-00")
	if _, err := s.SetEnabled(ctx, alice, "bot-00", b.Version, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, alice, input("still-full")); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("disabled bots still count: %v", err)
	}
	mustCreate(t, s, other, "bot-00")
}

func TestListIsOrderedByHandleAndFiltersDisabled(t *testing.T) {
	ctx := context.Background()
	s := testService(newFakeRepo())
	for _, h := range []string{"zed", "alpha", "mid-2", "mid-10", "bravo"} {
		mustCreate(t, s, alice, h)
	}
	mustCreate(t, s, bob, "bob-bot")
	b, _ := s.Get(ctx, alice, "bravo")
	if _, err := s.SetEnabled(ctx, alice, "bravo", b.Version, false); err != nil {
		t.Fatal(err)
	}
	handles := func(list []Bot) string {
		var out []string
		for _, b := range list {
			out = append(out, b.Handle)
		}
		return strings.Join(out, ",")
	}
	all, err := s.List(ctx, alice, true)
	if err != nil || handles(all) != "alpha,bravo,mid-10,mid-2,zed" {
		t.Fatalf("all: %s %v", handles(all), err)
	}
	enabled, err := s.List(ctx, alice, false)
	if err != nil || handles(enabled) != "alpha,mid-10,mid-2,zed" {
		t.Fatalf("enabled: %s %v", handles(enabled), err)
	}
	if empty, err := s.List(ctx, control.Principal{Scope: "team", Owner: "nobody"}, false); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}
	if _, err = s.List(ctx, control.Principal{}, false); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("empty principal: %v", err)
	}
}

func TestProfileCheckRunsOnCreateAndOnProfileChange(t *testing.T) {
	ctx := context.Background()
	var calls []string
	known := map[string]bool{"good": true, "also-good": true}
	check := func(_ context.Context, _ control.Principal, id string) error {
		calls = append(calls, id)
		if id == "broken" {
			return control.ErrUnavailable
		}
		if !known[id] {
			return control.ErrNotFound
		}
		return nil
	}
	s := testService(newFakeRepo(), WithProfileCheck(check))
	in := input("coder-a")
	in.ProfileID = "missing"
	if _, err := s.Create(ctx, alice, in); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("unknown profile: %v", err)
	}
	in.ProfileID = "broken"
	if _, err := s.Create(ctx, alice, in); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("failing check: %v", err)
	}
	in.ProfileID = "good"
	b, err := s.Create(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	calls = nil
	same := UpdateInput{DisplayName: "n", Responsibility: "r", ProfileID: "good", Role: RoleWorker}
	b, err = s.Update(ctx, alice, "coder-a", b.Version, same)
	if err != nil || len(calls) != 0 {
		t.Fatalf("unchanged profile must not be rechecked: %v %v", calls, err)
	}
	same.ProfileID = "missing"
	if _, err = s.Update(ctx, alice, "coder-a", b.Version, same); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("update to unknown profile: %v", err)
	}
	same.ProfileID = "also-good"
	if _, err = s.Update(ctx, alice, "coder-a", b.Version, same); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidInputNeverReachesTheRepository(t *testing.T) {
	repo := newFakeRepo()
	s := testService(repo)
	in := input("coder-a")
	in.Role = "boss"
	if _, err := s.Create(context.Background(), alice, in); !errors.Is(err, control.ErrInvalid) {
		t.Fatal(err)
	}
	if len(repo.bots) != 0 {
		t.Fatal("invalid bot stored")
	}
}

// A dispatch decision lists every candidate, and an assignment names at most
// task.MaxHandles of them, so a roster must never outgrow that.
func TestRosterCapFitsAnAssignment(t *testing.T) {
	if MaxBotsPerScope > task.MaxHandles {
		t.Fatalf("MaxBotsPerScope %d exceeds task.MaxHandles %d", MaxBotsPerScope, task.MaxHandles)
	}
}
