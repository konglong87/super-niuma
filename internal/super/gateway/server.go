package gateway

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// Server owns the loopback listener. Apply is safe to call repeatedly with
// the latest settings; it starts, moves or stops the listener as needed.
type Server struct {
	Proxy *Proxy

	mu   sync.Mutex
	srv  *http.Server
	addr string
	err  string
}

// Status reports whether the gateway listens, where, and the last start error.
type Status struct {
	Running bool   `json:"running"`
	Address string `json:"address"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Running: s.srv != nil, Address: s.addr, Error: s.err}
}

// Apply makes the listener match the settings.
func (s *Server) Apply(settings Settings) Status {
	addr := fmt.Sprintf("127.0.0.1:%d", settings.port())
	s.mu.Lock()
	defer s.mu.Unlock()
	if !settings.Enabled {
		s.stopLocked()
		s.addr, s.err = addr, ""
		return Status{Address: addr}
	}
	if s.srv != nil && s.addr == addr {
		return Status{Running: true, Address: addr}
	}
	s.stopLocked()
	s.addr = addr
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.err = fmt.Sprintf("could not listen on %s: %v", addr, err)
		return Status{Address: addr, Error: s.err}
	}
	s.err = ""
	srv := &http.Server{Handler: s.Proxy, ReadHeaderTimeout: 10 * time.Second}
	s.srv = srv
	go func() { _ = srv.Serve(ln) }()
	return Status{Running: true, Address: addr}
}

// Stop closes the listener; in-flight requests get a few seconds to finish.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Server) stopLocked() {
	if s.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	s.srv = nil
}
