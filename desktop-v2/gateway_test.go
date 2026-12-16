package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/konglong87/super-niuma/internal/super/gateway"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln := httptest.NewServer(http.NotFoundHandler())
	port := ln.Listener.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestDesktopGatewaySaveKeepsKeyAndAppliesListener(t *testing.T) {
	g := &desktopGateway{}
	g.init(func() string { return t.TempDir() })
	g.path = filepath.Join(t.TempDir(), "gateway.json")
	defer g.stop()

	port := freePort(t)
	view, err := g.save(`{"enabled":true,"port":`+strconv.Itoa(port)+`,"key":"from-the-page"}`, false)
	if err != nil {
		t.Fatal(err)
	}
	key := view.Settings.Key
	if key == "" || key == "from-the-page" {
		t.Fatalf("key = %q; the page must not set it", key)
	}
	if !view.Status.Running || view.BaseURL != "http://127.0.0.1:"+strconv.Itoa(port)+"/v1" || view.Groups[0].ID != gateway.DefaultGroupID {
		t.Fatalf("view = %+v", view)
	}
	resp, err := http.Get(view.BaseURL + "/models")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("models without key = %d", resp.StatusCode)
	}

	view, err = g.save(`{"enabled":true,"port":`+strconv.Itoa(port)+`}`, false)
	if err != nil || view.Settings.Key != key {
		t.Fatalf("plain save must keep the key: %v %q", err, view.Settings.Key)
	}
	view, err = g.save("", true)
	if err != nil || view.Settings.Key == key || view.Settings.Key == "" {
		t.Fatalf("reset must replace the key: %v %q", err, view.Settings.Key)
	}
	view, err = g.save(`{"enabled":false}`, false)
	if err != nil || view.Status.Running {
		t.Fatalf("disable: %v %+v", err, view.Status)
	}
}

func TestDesktopGatewayTrafficRanges(t *testing.T) {
	g := &desktopGateway{}
	g.init(func() string { return t.TempDir() })
	g.store = &gateway.Store{Dir: t.TempDir()}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.Local)
	for _, d := range []gateway.Decision{
		{At: now.AddDate(0, 0, -10), Model: "old", Status: 200},
		{At: now.AddDate(0, 0, -3), Model: "week", Status: 200, InputTokens: 4},
		{At: now.Add(-time.Hour), Model: "today", Status: 502},
	} {
		if err := g.store.Append(d); err != nil {
			t.Fatal(err)
		}
	}
	counts := map[string]int{}
	for _, r := range []string{"live", "today", "7d", "30d"} {
		view, err := g.traffic(r, now)
		if err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		counts[r] = view.Summary.Requests
		if view.Decisions == nil {
			t.Fatalf("%s: decisions must be a list", r)
		}
	}
	if counts["live"] != 0 || counts["today"] != 1 || counts["7d"] != 2 || counts["30d"] != 3 {
		t.Fatalf("counts = %v", counts)
	}
	if _, err := g.traffic("forever", now); err == nil {
		t.Fatal("unknown range must fail")
	}
}

func TestDesktopGatewayUsageSteps(t *testing.T) {
	g := &desktopGateway{}
	g.init(func() string { return t.TempDir() })
	g.store = &gateway.Store{Dir: t.TempDir()}
	g.quotaKeep, g.quotaAt = []gateway.Quota{{Route: "openrouter", Provider: "OpenRouter"}}, time.Now()
	now := time.Date(2026, 12, 16, 12, 30, 0, 0, time.Local)
	for _, d := range []gateway.Decision{
		{At: now.Add(-time.Hour), Route: "openrouter", Status: 200, InputTokens: 7, OutputTokens: 3},
		{At: now.AddDate(0, 0, -2), Route: "glm", Status: 200, InputTokens: 100},
	} {
		if err := g.store.Append(d); err != nil {
			t.Fatal(err)
		}
	}
	today, err := g.usage(t.Context(), "today", now)
	if err != nil || today.Step != "hour" || len(today.Buckets) != 24 || today.Buckets[11].InputTokens != 7 || today.Summary.Requests != 1 {
		t.Fatalf("today = %+v, %v", today, err)
	}
	if len(today.Quotas) != 1 || today.Quotas[0].UsedToday != 1 {
		t.Fatalf("quotas = %+v", today.Quotas)
	}
	week, err := g.usage(t.Context(), "7d", now)
	if err != nil || week.Step != "day" || len(week.Buckets) != 7 || week.Buckets[4].InputTokens != 100 || week.Summary.InputTokens != 107 || week.Quotas[0].UsedToday != 1 {
		t.Fatalf("week = %+v, %v", week, err)
	}
	if _, err := g.usage(t.Context(), "forever", now); err == nil {
		t.Fatal("unknown range must fail")
	}
}
