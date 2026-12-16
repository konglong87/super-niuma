package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/konglong87/super-niuma/internal/super/freemodels"
)

// One-click sign-in for catalog providers that officially offer an OAuth PKCE
// flow to third-party apps (today: OpenRouter). The browser does the sign-in
// on the provider's own pages; we only listen on a localhost callback, check
// state, and exchange the code with the PKCE verifier for a key that belongs to
// the user's own account. Nothing here imitates another vendor's client.

const (
	freeModelLoginTimeout = 10 * time.Minute // provider codes expire after 10 minutes
	freeModelLoginLabel   = "Niuma"
)

const (
	loginPending = "pending"
	loginSuccess = "success"
	loginFailed  = "failed"
)

// FreeModelLoginStart is returned by POST /runtime/free-models/:slug/login.
type FreeModelLoginStart struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// FreeModelLoginStatus is returned by GET /runtime/free-models/login/:id. Key
// is set once, on the first read after success; the session is then removed.
type FreeModelLoginStatus struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Key    string `json:"key,omitempty"`
}

type freeModelLogin struct {
	slug     string
	state    string
	verifier string
	exchange string
	client   *http.Client
	servers  []*http.Server
	timer    *time.Timer

	mu     sync.Mutex
	status string
	reason string
	key    string
}

type freeModelLogins struct {
	mu       sync.Mutex
	sessions map[string]*freeModelLogin
	client   *http.Client
}

var defaultFreeModelLogins = &freeModelLogins{
	sessions: map[string]*freeModelLogin{},
	client:   &http.Client{Timeout: 30 * time.Second},
}

func registerFreeModelLoginRoutes(router *gin.Engine, opts Options) {
	logins := defaultFreeModelLogins
	router.POST("/runtime/free-models/:slug/login", func(c *gin.Context) {
		if !authorize(c.Writer, c.Request, opts.AuthToken) {
			return
		}
		catalog, err := freemodels.Load()
		if err != nil {
			http.Error(c.Writer, "free model catalog unavailable", http.StatusInternalServerError)
			return
		}
		for _, p := range catalog.Providers {
			if p.Slug == c.Param("slug") {
				if p.Login == nil {
					http.Error(c.Writer, "provider has no one-click sign-in", http.StatusBadRequest)
					return
				}
				start, err := logins.start(p.Slug, *p.Login)
				if err != nil {
					http.Error(c.Writer, "could not start sign-in", http.StatusInternalServerError)
					return
				}
				writeJSON(c.Writer, start)
				return
			}
		}
		http.Error(c.Writer, "unknown provider", http.StatusNotFound)
	})
	router.GET("/runtime/free-models/login/:id", func(c *gin.Context) {
		if !authorize(c.Writer, c.Request, opts.AuthToken) {
			return
		}
		status, ok := logins.poll(c.Param("id"))
		if !ok {
			http.Error(c.Writer, "unknown sign-in", http.StatusNotFound)
			return
		}
		writeJSON(c.Writer, status)
	})
	router.DELETE("/runtime/free-models/login/:id", func(c *gin.Context) {
		if !authorize(c.Writer, c.Request, opts.AuthToken) {
			return
		}
		logins.remove(c.Param("id"))
		c.Status(http.StatusNoContent)
	})
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// start opens a loopback callback listener and returns the authorize URL the
// UI must open in the system browser. A new sign-in for the same provider
// replaces the previous one.
func (l *freeModelLogins) start(slug string, login freemodels.Login) (FreeModelLoginStart, error) {
	id, err := randomToken()
	if err != nil {
		return FreeModelLoginStart{}, err
	}
	state, err := randomToken()
	if err != nil {
		return FreeModelLoginStart{}, err
	}
	verifier, err := randomToken()
	if err != nil {
		return FreeModelLoginStart{}, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return FreeModelLoginStart{}, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	listeners := []net.Listener{ln}
	// The callback uses "localhost", which a browser may resolve to ::1 first.
	if ln6, err := net.Listen("tcp", "[::1]:"+strconv.Itoa(port)); err == nil {
		listeners = append(listeners, ln6)
	}

	s := &freeModelLogin{slug: slug, state: state, verifier: verifier, exchange: login.ExchangeURL, client: l.client, status: loginPending}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", s.callback)
	for _, listener := range listeners {
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		s.servers = append(s.servers, srv)
		go func(srv *http.Server, listener net.Listener) { _ = srv.Serve(listener) }(srv, listener)
	}

	l.mu.Lock()
	for oldID, old := range l.sessions {
		if old.slug == slug {
			delete(l.sessions, oldID)
			old.close()
		}
	}
	l.sessions[id] = s
	l.mu.Unlock()
	s.timer = time.AfterFunc(freeModelLoginTimeout, func() {
		s.finish(loginFailed, "expired", "")
		// Leave the outcome readable for a minute, then drop it even if the UI
		// never comes back, so an unread key does not stay in memory.
		time.AfterFunc(time.Minute, func() { l.remove(id) })
	})

	q := url.Values{}
	q.Set("callback_url", fmt.Sprintf("http://localhost:%d/callback", port))
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("key_label", freeModelLoginLabel)
	authorizeURL, _ := url.Parse(login.AuthorizeURL) // validated by the catalog
	authorizeURL.RawQuery = q.Encode()
	return FreeModelLoginStart{ID: id, URL: authorizeURL.String()}, nil
}

func (l *freeModelLogins) poll(id string) (FreeModelLoginStatus, bool) {
	l.mu.Lock()
	s, ok := l.sessions[id]
	l.mu.Unlock()
	if !ok {
		return FreeModelLoginStatus{}, false
	}
	s.mu.Lock()
	status := FreeModelLoginStatus{Status: s.status, Reason: s.reason, Key: s.key}
	s.mu.Unlock()
	if status.Status != loginPending {
		l.remove(id) // the key is handed out exactly once
	}
	return status, true
}

func (l *freeModelLogins) remove(id string) {
	l.mu.Lock()
	s, ok := l.sessions[id]
	delete(l.sessions, id)
	l.mu.Unlock()
	if ok {
		s.close()
	}
}

func (s *freeModelLogin) currentStatus() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// finish records the first outcome only; later callbacks cannot overwrite it.
func (s *freeModelLogin) finish(status, reason, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != loginPending {
		return false
	}
	s.status, s.reason, s.key = status, reason, key
	return true
}

func (s *freeModelLogin) close() {
	if s.timer != nil {
		s.timer.Stop()
	}
	for _, srv := range s.servers {
		go func(srv *http.Server) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
		}(srv)
	}
}

const loginPage = `<!DOCTYPE html><html lang="zh"><head><meta charset="utf-8"><title>Niuma</title>
<style>body{font:15px -apple-system,system-ui,sans-serif;display:grid;place-items:center;height:100vh;margin:0;color:#222}p{color:#666}</style>
</head><body><div><h2>%s</h2><p>%s</p></div></body></html>`

func (s *freeModelLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("content-type", "text/html; charset=utf-8")
	w.Header().Set("cache-control", "no-store")
	q := r.URL.Query()
	if s.currentStatus() != loginPending {
		fmt.Fprintf(w, loginPage, "登录已结束", "请回到牛马查看结果。You can close this tab.")
		return
	}
	if q.Get("state") != s.state {
		// A stray or forged request: ignore it and keep waiting for the real one.
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, loginPage, "登录链接无效", "请回到牛马重新点击登录。")
		return
	}
	code := q.Get("code")
	if code == "" {
		s.finish(loginFailed, "denied", "")
		fmt.Fprintf(w, loginPage, "已取消授权", "请回到牛马，可以重新登录或改用粘贴 Key。")
		return
	}
	key, reason := s.exchangeCode(r.Context(), code)
	if key == "" {
		s.finish(loginFailed, reason, "")
		fmt.Fprintf(w, loginPage, "登录没有完成", "请回到牛马重试。")
		return
	}
	s.finish(loginSuccess, "", key)
	fmt.Fprintf(w, loginPage, "登录成功", "可以关闭这个页面，回到牛马继续。You can close this tab.")
}

func (s *freeModelLogin) exchangeCode(ctx context.Context, code string) (string, string) {
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": s.verifier, "code_challenge_method": "S256"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.exchange, bytes.NewReader(body))
	if err != nil {
		return "", "exchange_failed"
	}
	req.Header.Set("content-type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", "network"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "exchange_failed"
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil || out.Key == "" {
		return "", "exchange_failed"
	}
	return out.Key, ""
}
