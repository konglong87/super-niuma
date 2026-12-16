package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/konglong87/super-niuma/internal/super/freemodels"
)

// fakeExchange stands in for the provider's key exchange endpoint and checks
// the PKCE verifier against the challenge sent in the authorize URL.
func fakeExchange(t *testing.T, challenge *string, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode exchange body: %v", err)
		}
		if body["code"] != "the-code" || body["code_challenge_method"] != "S256" || pkceChallenge(body["code_verifier"]) != *challenge {
			http.Error(w, "invalid code or verifier", http.StatusForbidden)
			return
		}
		if status != http.StatusOK {
			http.Error(w, "nope", status)
			return
		}
		_, _ = io.WriteString(w, `{"key":"sk-or-user-key"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func startTestLogin(t *testing.T, exchange *httptest.Server) (*freeModelLogins, FreeModelLoginStart, url.Values) {
	t.Helper()
	logins := &freeModelLogins{sessions: map[string]*freeModelLogin{}, client: exchange.Client()}
	start, err := logins.start("openrouter", freemodels.Login{Method: "oauth_pkce", AuthorizeURL: "https://openrouter.ai/auth", ExchangeURL: exchange.URL + "/keys"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logins.remove(start.ID) })
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "openrouter.ai" || u.Path != "/auth" {
		t.Fatalf("authorize url = %s", start.URL)
	}
	return logins, start, u.Query()
}

// browse plays the browser following the provider's redirect to our callback.
func browse(t *testing.T, callbackURL string, params url.Values) int {
	t.Helper()
	cb, _ := url.Parse(callbackURL)
	cb.Host = strings.Replace(cb.Host, "localhost", "127.0.0.1", 1)
	cb.RawQuery = params.Encode()
	resp, err := http.Get(cb.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestFreeModelLoginSuccessHandsKeyOutOnce(t *testing.T) {
	var challenge string
	exchange := fakeExchange(t, &challenge, http.StatusOK)
	logins, start, q := startTestLogin(t, exchange)
	challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("key_label") != "Niuma" {
		t.Fatalf("authorize query = %v", q)
	}
	if !strings.HasPrefix(q.Get("callback_url"), "http://localhost:") {
		t.Fatalf("callback_url = %s", q.Get("callback_url"))
	}

	if got, _ := logins.poll(start.ID); got.Status != loginPending || got.Key != "" {
		t.Fatalf("before callback: %+v", got)
	}
	if code := browse(t, q.Get("callback_url"), url.Values{"code": {"the-code"}, "state": {q.Get("state")}}); code != http.StatusOK {
		t.Fatalf("callback status %d", code)
	}
	got, ok := logins.poll(start.ID)
	if !ok || got.Status != loginSuccess || got.Key != "sk-or-user-key" {
		t.Fatalf("after callback: %+v ok=%v", got, ok)
	}
	if _, ok := logins.poll(start.ID); ok {
		t.Fatal("key must be handed out only once")
	}
}

func TestFreeModelLoginIgnoresWrongState(t *testing.T) {
	var challenge string
	logins, start, q := startTestLogin(t, fakeExchange(t, &challenge, http.StatusOK))
	challenge = q.Get("code_challenge")
	if code := browse(t, q.Get("callback_url"), url.Values{"code": {"the-code"}, "state": {"forged"}}); code != http.StatusBadRequest {
		t.Fatalf("forged callback status %d", code)
	}
	if got, _ := logins.poll(start.ID); got.Status != loginPending {
		t.Fatalf("forged state must not finish the sign-in: %+v", got)
	}
}

func TestFreeModelLoginFailures(t *testing.T) {
	var challenge string
	logins, start, q := startTestLogin(t, fakeExchange(t, &challenge, http.StatusOK))
	browse(t, q.Get("callback_url"), url.Values{"state": {q.Get("state")}, "error": {"access_denied"}})
	if got, _ := logins.poll(start.ID); got.Status != loginFailed || got.Reason != "denied" || got.Key != "" {
		t.Fatalf("denied: %+v", got)
	}

	logins, start, q = startTestLogin(t, fakeExchange(t, &challenge, http.StatusOK))
	challenge = "does-not-match"
	browse(t, q.Get("callback_url"), url.Values{"code": {"the-code"}, "state": {q.Get("state")}})
	if got, _ := logins.poll(start.ID); got.Status != loginFailed || got.Reason != "exchange_failed" {
		t.Fatalf("bad verifier: %+v", got)
	}
}

func TestFreeModelLoginRoutes(t *testing.T) {
	router := newRouter(Options{AuthToken: "tok"}, nil)
	do := func(method, path string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer tok")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(http.MethodPost, "/runtime/free-models/openrouter/login", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/runtime/free-models/zhipu-glm/login", true); rec.Code != http.StatusBadRequest {
		t.Fatalf("provider without login: %d", rec.Code)
	}
	if rec := do(http.MethodPost, "/runtime/free-models/nope/login", true); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown provider: %d", rec.Code)
	}
	rec := do(http.MethodPost, "/runtime/free-models/openrouter/login", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var start FreeModelLoginStart
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || start.ID == "" || !strings.HasPrefix(start.URL, "https://openrouter.ai/auth?") {
		t.Fatalf("start = %+v, %v", start, err)
	}
	if rec := do(http.MethodGet, "/runtime/free-models/login/"+start.ID, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending"`) {
		t.Fatalf("poll: %d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodDelete, "/runtime/free-models/login/"+start.ID, true); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d", rec.Code)
	}
	if rec := do(http.MethodGet, "/runtime/free-models/login/"+start.ID, true); rec.Code != http.StatusNotFound {
		t.Fatalf("poll after cancel: %d", rec.Code)
	}
}
