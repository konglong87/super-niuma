package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWebSearchServicesRoute(t *testing.T) {
	router := newRouter(Options{AuthToken: "tok"}, nil)
	for _, route := range [][2]string{{http.MethodGet, "/runtime/web-search"}, {http.MethodPost, "/runtime/web-search/test"}} {
		if rec := settingsRequest(router, route[0], route[1], "{}", "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a token: %d", route[1], rec.Code)
		}
	}
	rec := settingsRequest(router, http.MethodGet, "/runtime/web-search", "", "tok", "")
	var resp WebSearchServicesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != 200 || len(resp.Services) != 10 || resp.Default != "bing-cn" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestWebSearchTestRoute(t *testing.T) {
	handler, path := settingsTestHandler(t, "")
	reply := `{"results":[{"title":"A","url":"https://a.example/"},{"title":"B","url":"https://b.example/"}]}`
	instance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }))
	defer instance.Close()
	test := func(body string) (int, WebSearchTestResponse) {
		rec := settingsRequest(handler, http.MethodPost, "/runtime/web-search/test", body, "", "")
		var resp WebSearchTestResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, resp
	}
	// The unrelated masked placeholder has nothing stored behind it.
	draft := `{"doc":{"apiKey":"••••••","webSearch":{"providers":{"searxng":{"baseURL":"` + instance.URL + `"}}}},"provider":"searxng","action":"search"}`
	if code, resp := test(draft); code != 200 || !resp.OK || resp.Count != 2 {
		t.Fatalf("%d %+v", code, resp)
	}
	reply = `{"results":[]}`
	if code, resp := test(draft); code != 200 || resp.OK || resp.Reason != "no_results" {
		t.Fatalf("%d %+v", code, resp)
	}
	if code, resp := test(`{"doc":{},"provider":"bocha","action":"search"}`); code != 200 || resp.OK || resp.Reason != "not_configured" {
		t.Fatalf("%d %+v", code, resp)
	}
	for _, body := range []string{`{}`, `{"doc":{},"provider":"nope","action":"search"}`, `{"doc":{},"provider":"bocha","action":"read"}`, `{"doc":{},"provider":"exa","action":"x"}`, `{"doc":{"webSearch":[]},"provider":"exa","action":"search"}`} {
		if code, _ := test(body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), "searxng") {
		t.Fatal("a test must not save the draft")
	}
}

func TestWebSearchKeysAreMaskedAndRestored(t *testing.T) {
	handler, path := settingsTestHandler(t, "")
	if err := os.WriteFile(path, []byte(`{"webSearch":{"order":["exa"],"providers":{"exa":{"apiKey":"exa-secret"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := settingsRequest(handler, http.MethodGet, "/runtime/settings", "", "", "")
	if strings.Contains(rec.Body.String(), "exa-secret") {
		t.Fatal("key left the server")
	}
	var got GlobalSettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	got.Doc["webSearch"].(map[string]any)["order"] = []string{"bing-cn", "exa"}
	body, _ := json.Marshal(got.Doc)
	if rec := settingsRequest(handler, http.MethodPut, "/runtime/settings", string(body), "", got.Revision); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "exa-secret") || !strings.Contains(string(data), "bing-cn") {
		t.Fatalf("saved = %s", data)
	}
	// Removing the entry removes the key.
	delete(got.Doc["webSearch"].(map[string]any), "providers")
	body, _ = json.Marshal(got.Doc)
	settingsRequest(handler, http.MethodPut, "/runtime/settings", string(body), "", "")
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "exa-secret") {
		t.Fatalf("key survived removal: %s", data)
	}
}
