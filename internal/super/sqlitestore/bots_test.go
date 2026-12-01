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

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
)

var (
	botAlice = control.Principal{Scope: "team", Owner: "alice"}
	botBob   = control.Principal{Scope: "team", Owner: "bob"}
	botOther = control.Principal{Scope: "elsewhere", Owner: "alice"}
)

func botService(s *Store) *bot.Service {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var n atomic.Int64
	return bot.NewService(s, func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) })
}

func botInput(handle string) bot.CreateInput {
	return bot.CreateInput{Handle: handle, DisplayName: "Coder", Responsibility: "Writes and fixes Go code.\nPrefers small changes.", ProfileID: "coder-profile", Role: bot.RoleWorker}
}

func newBot(t *testing.T, svc *bot.Service, p control.Principal, handle string) bot.Bot {
	t.Helper()
	b, err := svc.Create(context.Background(), p, botInput(handle))
	if err != nil {
		t.Fatalf("create %s: %v", handle, err)
	}
	return b
}

func TestBotRosterPersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	s, path := openTestStore(t)
	svc := botService(s)
	b := newBot(t, svc, botAlice, "coder-a")
	updated, err := svc.Update(ctx, botAlice, "coder-a", b.Version, bot.UpdateInput{DisplayName: "Reviewer", Responsibility: "Reviews diffs.", ProfileID: "review-profile", Role: bot.RoleReviewer})
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := svc.SetEnabled(ctx, botAlice, "coder-a", updated.Version, false)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := botService(s).Get(ctx, botAlice, "coder-a")
	if err != nil || got != disabled || got.Version != 3 || got.Role != bot.RoleReviewer || got.Enabled || got.ProfileID != "review-profile" || !got.CreatedAt.Equal(b.CreatedAt) {
		t.Fatalf("after reopen: %+v %v", got, err)
	}
}

func TestBotHandleIsUniquePerScope(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	newBot(t, svc, botAlice, "coder-a")
	for _, p := range []control.Principal{botAlice, botBob} {
		if _, err := svc.Create(ctx, p, botInput("coder-a")); !errors.Is(err, control.ErrConflict) {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	newBot(t, svc, botOther, "coder-a")
	if n := rowCount(t, s, "SELECT count(*) FROM super_bots"); n != 2 {
		t.Fatalf("%d rows", n)
	}
}

func TestBotCasConflictAndIsolation(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	b := newBot(t, svc, botAlice, "coder-a")
	if _, err := svc.SetEnabled(ctx, botAlice, "coder-a", b.Version, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetEnabled(ctx, botAlice, "coder-a", b.Version, true); !errors.Is(err, control.ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := svc.Get(ctx, botBob, "coder-a"); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner: %v", err)
	}
	if _, err := svc.SetEnabled(ctx, botBob, "coder-a", 2, true); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("other owner write: %v", err)
	}
	if _, err := svc.Get(ctx, botOther, "coder-a"); !errors.Is(err, control.ErrNotFound) {
		t.Fatalf("other scope: %v", err)
	}
	// The store itself refuses a different owner and a forged version.
	cur, _ := svc.Get(ctx, botAlice, "coder-a")
	forged := cur
	forged.Owner, forged.Version = "bob", cur.Version+1
	if _, err := s.SaveBot(ctx, cur.Version, forged); !errors.Is(err, control.ErrDenied) {
		t.Fatalf("store accepted another owner: %v", err)
	}
	forged = cur
	forged.Version = cur.Version + 5
	if _, err := s.SaveBot(ctx, cur.Version, forged); !errors.Is(err, control.ErrInvalid) {
		t.Fatalf("store accepted a skipped version: %v", err)
	}
	forged = cur
	forged.CreatedAt, forged.Version = cur.CreatedAt.Add(-time.Hour), cur.Version+1
	if _, err := s.SaveBot(ctx, cur.Version, forged); err == nil {
		t.Fatal("store accepted a changed creation time")
	}
	if now, _ := svc.Get(ctx, botAlice, "coder-a"); now != cur {
		t.Fatalf("a rejected write changed the bot: %+v", now)
	}
}

func TestBotConcurrentWritersOnlyOneWins(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	b := newBot(t, svc, botAlice, "coder-a")
	const n = 8
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.SetEnabled(ctx, botAlice, "coder-a", b.Version, false); err == nil {
				wins.Add(1)
			} else if !errors.Is(err, control.ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d writers won", wins.Load())
	}
}

func TestBotCapPerScopeHoldsUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	var wg sync.WaitGroup
	var created, full atomic.Int32
	for i := 0; i < bot.MaxBotsPerScope+8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Create(ctx, botAlice, botInput(fmt.Sprintf("bot-%02d", i)))
			switch {
			case err == nil:
				created.Add(1)
			case errors.Is(err, control.ErrCapacity):
				full.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if created.Load() != bot.MaxBotsPerScope || full.Load() != 8 {
		t.Fatalf("created %d, refused %d", created.Load(), full.Load())
	}
	if _, err := svc.Create(ctx, botBob, botInput("bob-bot")); !errors.Is(err, control.ErrCapacity) {
		t.Fatalf("same scope, other owner: %v", err)
	}
	newBot(t, svc, botOther, "bot-00")
}

func TestBotListOrderAndDisabledFilter(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	for _, h := range []string{"zed", "alpha", "mid-2", "mid-10", "bravo"} {
		newBot(t, svc, botAlice, h)
	}
	newBot(t, svc, botBob, "bob-bot")
	newBot(t, svc, botOther, "other-bot")
	b, _ := svc.Get(ctx, botAlice, "bravo")
	if _, err := svc.SetEnabled(ctx, botAlice, "bravo", b.Version, false); err != nil {
		t.Fatal(err)
	}
	handles := func(list []bot.Bot) string {
		var out []string
		for _, b := range list {
			out = append(out, b.Handle)
		}
		return strings.Join(out, ",")
	}
	for i := 0; i < 3; i++ {
		all, err := svc.List(ctx, botAlice, true)
		if err != nil || handles(all) != "alpha,bravo,mid-10,mid-2,zed" {
			t.Fatalf("all: %s %v", handles(all), err)
		}
		on, err := svc.List(ctx, botAlice, false)
		if err != nil || handles(on) != "alpha,mid-10,mid-2,zed" {
			t.Fatalf("enabled: %s %v", handles(on), err)
		}
	}
	if list, err := svc.List(ctx, control.Principal{Scope: "team", Owner: "nobody"}, true); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("empty: %+v %v", list, err)
	}
}

func TestBotTableRefusesIdentityChangesAndBadRows(t *testing.T) {
	s, _ := openTestStore(t)
	svc := botService(s)
	newBot(t, svc, botAlice, "coder-a")
	for _, q := range []string{
		"UPDATE super_bots SET handle='renamed'",
		"UPDATE super_bots SET owner='bob'",
		"UPDATE super_bots SET scope='elsewhere'",
		"UPDATE super_bots SET created_at_ms=1",
		"UPDATE super_bots SET role='admin'",
		"UPDATE super_bots SET enabled=2",
		"UPDATE super_bots SET version=0",
		"UPDATE super_bots SET responsibility=''",
		"UPDATE super_bots SET responsibility=printf('%01001d',0)",
		"UPDATE super_bots SET display_name=''",
	} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
	if b, err := svc.Get(context.Background(), botAlice, "coder-a"); err != nil || b.Handle != "coder-a" || b.Owner != "alice" || b.Version != 1 {
		t.Fatalf("bot damaged: %+v %v", b, err)
	}
}

func TestBotCorruptRowIsUnavailable(t *testing.T) {
	ctx := context.Background()
	s, _ := openTestStore(t)
	svc := botService(s)
	newBot(t, svc, botAlice, "coder-a")
	// A stored responsibility with a control character cannot come from the
	// service; reading it must not hand it to callers.
	if _, err := s.db.Exec("UPDATE super_bots SET responsibility='bad' || char(7)"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx, botAlice, "coder-a"); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("get: %v", err)
	}
	if _, err := svc.List(ctx, botAlice, true); !errors.Is(err, control.ErrUnavailable) {
		t.Fatalf("list: %v", err)
	}
}
