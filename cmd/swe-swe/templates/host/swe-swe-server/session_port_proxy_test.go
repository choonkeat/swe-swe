package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// A per-port proxy listener started for a session that was already
// closed (the session is registered in the sessions map before its listeners are
// wired, so a fast teardown can race listener setup) must NOT be stored on the
// session and must be shut down immediately. Otherwise it outlives the session
// and squats the port forever.
func TestTrackProxyServerSelfTeardownWhenClosed(t *testing.T) {
	s := &Session{UUID: "closed-race"}
	s.mu.Lock()
	s.closed = true // simulate Close() having already run
	s.mu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	srv := &http.Server{}
	serveDone := make(chan struct{})
	go func() { srv.Serve(ln); close(serveDone) }()

	s.trackProxyServer(srv, func(s *Session, x *http.Server) { s.AgentChatProxyServer = x })

	if s.AgentChatProxyServer != nil {
		t.Fatal("listener stored on an already-closed session -> would leak/squat the port")
	}
	select {
	case <-serveDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return; listener leaked")
	}
	ln2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("port not freed after self-teardown: %v", err)
	}
	ln2.Close()
}

// A listener tracked on a live (not-closed) session is stored so Close() can
// later shut it down; a nil server (bind-failure path) is a no-op.
func TestTrackProxyServerStoresWhenOpen(t *testing.T) {
	s := &Session{UUID: "open"}
	srv := &http.Server{}
	s.trackProxyServer(srv, func(s *Session, x *http.Server) { s.AgentChatProxyServer = x })
	if s.AgentChatProxyServer != srv {
		t.Fatal("listener not stored on a live session")
	}
	s.trackProxyServer(nil, func(s *Session, x *http.Server) { s.AgentChatProxyServer = x })
	if s.AgentChatProxyServer != srv {
		t.Fatal("nil track must be a no-op")
	}
}

// startProxyListener binds synchronously (so the returned server always has a
// live listener for Close to shut down) and returns nil when the port is taken.
func TestStartProxyListenerBindsAndShutsDown(t *testing.T) {
	// Grab a free port, release it, reuse the number for the listener.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	probe.Close()

	srv := startProxyListener("test", "sess", addr, http.NotFoundHandler())
	if srv == nil {
		t.Fatal("startProxyListener returned nil for a free port")
	}
	// Port is bound: a second bind fails, and startProxyListener returns nil.
	if got := startProxyListener("test", "sess", addr, http.NotFoundHandler()); got != nil {
		got.Shutdown(context.Background())
		t.Fatal("startProxyListener should return nil when the port is already taken")
	}
	// Shutdown frees the port.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	var freed bool
	for i := 0; i < 50; i++ {
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			freed = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !freed {
		t.Fatal("port not freed after Shutdown")
	}
}
