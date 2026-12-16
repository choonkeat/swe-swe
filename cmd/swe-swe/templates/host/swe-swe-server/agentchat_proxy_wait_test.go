package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// freeAddr returns a 127.0.0.1 address that nothing is listening on (yet).
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// startLateBackend serves h on addr after delay; returns a stop func.
func startLateBackend(t *testing.T, addr string, delay time.Duration, h http.Handler) func() {
	t.Helper()
	srvc := make(chan *http.Server, 1)
	go func() {
		time.Sleep(delay)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			t.Errorf("late listen: %v", err)
			srvc <- nil
			return
		}
		srv := &http.Server{Handler: h}
		srvc <- srv
		srv.Serve(ln)
	}()
	return func() {
		if srv := <-srvc; srv != nil {
			srv.Close()
		}
	}
}

func TestAgentChatProxyWaitsForLateUpstream(t *testing.T) {
	addr := freeAddr(t)
	stop := startLateBackend(t, addr, 300*time.Millisecond, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello from agent-chat")
	}))
	defer stop()

	target, _ := url.Parse("http://" + addr)
	proxy := httptest.NewServer(agentChatProxyHandler(target))
	defer proxy.Close()

	start := time.Now()
	resp, err := http.Get(proxy.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "hello from agent-chat") {
		t.Fatalf("want 200 from late upstream, got %d %q", resp.StatusCode, body)
	}
	if elapsed > 2*time.Second {
		t.Errorf("held too long: %v (upstream bound at ~300ms)", elapsed)
	}
}

func TestAgentChatProxyGivesUpAfterHold(t *testing.T) {
	defer func(old time.Duration) { agentChatUpstreamHold = old }(agentChatUpstreamHold)
	agentChatUpstreamHold = 300 * time.Millisecond

	target, _ := url.Parse("http://" + freeAddr(t))
	proxy := httptest.NewServer(agentChatProxyHandler(target))
	defer proxy.Close()

	start := time.Now()
	resp, err := http.Get(proxy.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("want 502 after hold, got %d", resp.StatusCode)
	}
	if e := time.Since(start); e < 250*time.Millisecond || e > 3*time.Second {
		t.Errorf("hold duration %v, want ~300ms", e)
	}
}

func TestAgentChatProxyPostNotHeld(t *testing.T) {
	target, _ := url.Parse("http://" + freeAddr(t))
	proxy := httptest.NewServer(agentChatProxyHandler(target))
	defer proxy.Close()

	start := time.Now()
	resp, err := http.Post(proxy.URL+"/upload", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("want immediate 502 for POST, got %d", resp.StatusCode)
	}
	if e := time.Since(start); e > time.Second {
		t.Errorf("POST was held %v; a non-replayable body must not wait", e)
	}
}

func TestWaitForUpstreamStopsWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if waitForUpstream(ctx, freeAddr(t), 20*time.Second) {
		t.Fatal("nothing is listening; want false")
	}
	if e := time.Since(start); e > 2*time.Second {
		t.Errorf("dial loop ignored cancelled context: ran %v", e)
	}
}

func TestWebSocketRelayWaitsForLateUpstream(t *testing.T) {
	addr := freeAddr(t)
	up := websocket.Upgrader{}
	stop := startLateBackend(t, addr, 300*time.Millisecond, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mt, msg, err := c.ReadMessage()
		if err == nil {
			c.WriteMessage(mt, msg)
		}
	}))
	defer stop()

	target, _ := url.Parse("http://" + addr)
	proxy := httptest.NewServer(agentChatProxyHandler(target))
	defer proxy.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(proxy.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatalf("want relay to wait for late upstream, got %v", err)
	}
	defer conn.Close()
	conn.WriteMessage(websocket.TextMessage, []byte("ping"))
	_, msg, err := conn.ReadMessage()
	if err != nil || string(msg) != "ping" {
		t.Fatalf("echo through relay: %q %v", msg, err)
	}
}
