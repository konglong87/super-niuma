package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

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
