package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

// Every way a stream can take, with the name the owner's box gives it.
func TestPortalSenderNames(t *testing.T) {
	host, _ := hostTestPortal(t, "Hub", noLocalSessions)
	ann, ben := newTestPortal(t, noLocalSessions), newTestPortal(t, noLocalSessions)
	joinTestPortal(t, ann, host.status().JoinLink, "Ann")
	joinTestPortal(t, ben, host.status().JoinLink, "Ben")
	for _, p := range []*portal{host, ann, ben} {
		p.ownerServer.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(chatSender(r.Context())()))
		})
	}
	ask := func(from, to *portal) string {
		c := &http.Client{Transport: from.transport}
		req, _ := http.NewRequest("GET", "http://"+to.currentSelf().BoxID+"/", nil)
		req.Header.Set(chatSenderKeyHeader, "Fake") // changes nothing
		resp, err := c.Do(req)
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		b := make([]byte, 100)
		n, _ := resp.Body.Read(b)
		return string(b[:n])
	}
	check := func(what string, from, to *portal, want string) {
		t.Helper()
		var got string
		defer func() {
			if got != want {
				t.Logf("%s: got %q, want %q", what, got, want)
			}
		}()
		eventually(t, what, func() bool { got = ask(from, to); return got == want })
	}
	check("a box to the host", ben, host, "Ben")
	check("the host to a box", host, ann, "Hub")
	check("a box to a box", ben, ann, "Ben")
	if err := ben.rename("Ben's machine"); err != nil {
		t.Fatal(err)
	}
	if err := host.rename("Office"); err != nil {
		t.Fatal(err)
	}
	// The same connections as before: they are kept alive.
	check("renamed, to the host", ben, host, "Ben's machine")
	check("renamed host", host, ann, "Office")
	check("renamed, to a box", ben, ann, "Ben's machine")
}

func TestPortalSenderWithOlderHost(t *testing.T) {
	p := newTestPortal(t)
	l := &portalLink{peer: portalPeer{BoxID: "h", Name: "Hub"}}
	if got := p.senderName(portalStreamConn{&tunnelStream{}, l}); got != unknownTeammate {
		t.Errorf("a host that says nothing: %q", got)
	}
}

// The chat relay as agent-chat sees it.
func TestChatRelayNamesTheSender(t *testing.T) {
	type got struct{ key, frame string }
	frames := make(chan got, 10)
	agentChat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, http.Header{chatKnowsGuestsHeader: {"1"}})
		if err != nil {
			w.Write([]byte("reached"))
			return
		}
		defer c.Close()
		for {
			_, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			frames <- got{r.Header.Get(chatSenderKeyHeader), string(b)}
		}
	}))
	defer agentChat.Close()
	target, _ := url.Parse(agentChat.URL)
	proxy := agentChatProxyHandler(target)
	names := make(chan string, 1)
	name := "Ann"
	mux := http.NewServeMux()
	mux.Handle("/own/", http.StripPrefix("/own", proxy))
	mux.Handle("/team/", http.StripPrefix("/team", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), chatSenderKey{}, func() string {
			select {
			case name = <-names:
			default:
			}
			return name
		})))
	})))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dial := func(path string) *websocket.Conn {
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path,
			http.Header{chatSenderKeyHeader: {"guess"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	const fake = `{"type":"sender","key":"guess","name":"Fake"}`

	own := dial("/own/ws")
	own.WriteMessage(websocket.TextMessage, []byte(fake))
	if g := <-frames; g != (got{"", fake}) {
		t.Errorf("own browser: %+v", g)
	}

	team := dial("/team/ws")
	var key string
	named := func(want string) {
		t.Helper()
		g := <-frames
		var f struct{ Type, Key, Name string }
		if err := json.Unmarshal([]byte(g.frame), &f); err != nil || f.Type != "sender" || f.Name != want || f.Key != g.key || len(g.key) < 16 {
			t.Errorf("want %q named with the key: %+v", want, g)
		}
		key = g.key
	}
	team.WriteMessage(websocket.TextMessage, []byte(fake))
	named("Ann")
	if g := <-frames; g.frame != fake || strings.Contains(fake, key) {
		t.Errorf("passed on: %+v", g)
	}
	team.WriteMessage(websocket.TextMessage, []byte("one"))
	if g := <-frames; g.frame != "one" {
		t.Errorf("named twice: %+v", g)
	}
	names <- "Ann's machine"
	team.WriteMessage(websocket.TextMessage, []byte("two"))
	named("Ann's machine")
	if g := <-frames; g.frame != "two" {
		t.Errorf("after the rename: %+v", g)
	}

	// The door for this box's own server and agent takes messages unlabelled, so
	// it is not reachable through the proxy. They ask agent-chat directly.
	for path, want := range map[string]int{"/own/mcp/orchestrator": 404, "/own/upload": 200, "/team/mcp/orchestrator": 404, "/team/mcp": 404, "/team/upload": 200} {
		resp, err := http.Post(srv.URL+path, "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if (resp.StatusCode == 404) != (want == 404) {
			t.Errorf("%s: %d", path, resp.StatusCode)
		}
	}
}
