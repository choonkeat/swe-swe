package main

// Joining a teammate's session: three boxes in one process. Real sessions live
// in the process-wide map, so only the owning box is given access to it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

func TestTunnelStreamDeadlines(t *testing.T) {
	a, _ := newPortalMuxPair(t, nil, func(*tunnelStream, string) {}) // never reads, never writes
	s, err := a.openTarget("x")
	if err != nil {
		t.Fatal(err)
	}
	s.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := s.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("read: %v", err)
	}
	// A deadline set while a read is waiting wakes it; net/http relies on it.
	s.SetReadDeadline(time.Time{})
	got := make(chan error, 1)
	go func() { _, err := s.Read(make([]byte, 1)); got <- err }()
	time.Sleep(10 * time.Millisecond)
	s.SetReadDeadline(time.Unix(1, 0))
	select {
	case err := <-got:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("woken read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a waiting read ignored its new deadline")
	}
	s.SetWriteDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := s.Write(make([]byte, 2*portalStreamWindow)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("write: %v", err)
	}
}

// joinMux routes as main() does, for one box.
func joinMux(p *portal) http.Handler {
	return authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case p.routeJoined(w, r), p.route(w, r):
		case strings.HasPrefix(r.URL.Path, "/ws/"):
			id := strings.TrimPrefix(r.URL.Path, "/ws/")
			if findLocalSession(id) != nil { // the owner's; not in this box's map
				refuseGone(w, r, id, false, "")
				return
			}
			handleWebSocket(w, r, id)
		default:
			http.NotFound(w, r)
		}
	}), portalTestPassword)
}

type joinRig struct {
	host, owner, guest *portal
	guestSrv           *httptest.Server
	client             *http.Client // logged in on the guest's box
	sess               *Session
	page               string // where the guest opens it
}

func noLocalSessions(o *portalOptions) {
	o.findSession = func(string) *Session { return nil }
	o.listOwn = func(*portal) []portalSession { return nil }
	o.hasRecording = func(string) bool { return false }
}

// fakeAgentChat listens where a session's agent-chat would.
func fakeAgentChat(t *testing.T, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "kept"})
		http.SetCookie(w, &http.Cookie{Name: authCookieName, Value: "from-owner"})
		fmt.Fprintf(w, "chat page; cookies=%s", r.Header.Get("Cookie"))
	})
	mux.HandleFunc("/uploads/a.txt", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "attachment") })
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, n)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, http.Header{chatKnowsGuestsHeader: {"1"}})
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			c.WriteMessage(mt, append([]byte("echo "), b...))
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

func newJoinRig(t *testing.T, tweakOwner ...func(*portalOptions)) *joinRig {
	t.Helper()
	t.Setenv("SWE_SWE_PASSWORD", portalTestPassword)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", "/usr/bin:/bin") // no md-serve
	swapSessions(t, map[string]*Session{})
	saved := []any{availableAssistants, recordingsDir, previewPortStart, previewPortEnd, indexTemplate}
	t.Cleanup(func() {
		availableAssistants, recordingsDir = saved[0].([]AssistantConfig), saved[1].(string)
		previewPortStart, previewPortEnd = saved[2].(int), saved[3].(int)
		indexTemplate = saved[4].(*template.Template)
	})
	availableAssistants = []AssistantConfig{{Name: "Fake", Binary: "fake", ShellCmd: "cat"}, {Name: "Shell", Binary: "shell", ShellCmd: "sh"}}
	recordingsDir = t.TempDir()
	// A range of its own per process, so test binaries can run side by side.
	previewPortStart = 8300 + os.Getpid()%100*4
	previewPortEnd = previewPortStart + 2
	if serverCtx == nil { // main() sets it
		serverCtx = context.Background()
	}
	content, err := os.ReadFile("page-templates/index.html")
	if err != nil {
		t.Fatal(err)
	}
	indexTemplate = template.Must(template.New("index").Parse(string(content)))

	rig := &joinRig{}
	rig.sess, _, err = getOrCreateSession(SessionParams{UUID: uuid.New().String(), Assistant: "fake", Name: "demo",
		WorkDir: t.TempDir(), SessionMode: "chat"}, true)
	if err != nil {
		t.Fatal(err)
	}
	rig.sess.startPTYReader()
	t.Cleanup(func() { endSessionByUUID(rig.sess.UUID) })
	fakeAgentChat(t, rig.sess.AgentChatPort)

	rig.host, _ = hostTestPortal(t, "Hub", noLocalSessions)
	rig.owner, rig.guest = newTestPortal(t, tweakOwner...), newTestPortal(t, noLocalSessions)
	joinTestPortal(t, rig.owner, rig.host.status().JoinLink, "Ann")
	joinTestPortal(t, rig.guest, rig.host.status().JoinLink, "Ben")
	rig.guestSrv = httptest.NewServer(joinMux(rig.guest))
	t.Cleanup(rig.guestSrv.Close)
	jar, _ := cookiejar.New(nil)
	u, _ := url.Parse(rig.guestSrv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: authCookieName, Value: authSignCookie(portalTestPassword)}, {Name: "mine", Value: "yes"}})
	rig.client = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rig.page = "/session/" + rig.sess.UUID
	rig.share(t)
	return rig
}

func (rig *joinRig) share(t *testing.T) {
	t.Helper()
	rig.owner.setSessionShared(rig.sess, true)
	eventually(t, "the guest sees the session", func() bool { return teamList(rig.guest) == "Ann:demo" })
}

func (rig *joinRig) get(t *testing.T, path string) (int, string, http.Header) {
	t.Helper()
	if !strings.HasPrefix(path, "http") {
		path = rig.guestSrv.URL + path
	}
	resp, err := rig.client.Get(path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func (rig *joinRig) open(t *testing.T) {
	t.Helper()
	if code, body, _ := rig.get(t, rig.page); code != 200 || !strings.Contains(body, rig.sess.UUID) {
		t.Fatalf("opening the session: %d %.300s", code, body)
	}
}

func (rig *joinRig) dial(t *testing.T, wsURL string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	if !strings.HasPrefix(wsURL, "ws") {
		wsURL = "ws" + strings.TrimPrefix(rig.guestSrv.URL, "http") + wsURL
	}
	u, _ := url.Parse(wsURL)
	d := websocket.Dialer{Jar: rig.client.Jar, HandshakeTimeout: 5 * time.Second}
	c, resp, err := d.Dial(wsURL, http.Header{"Origin": {"http://" + u.Host}})
	if err == nil {
		t.Cleanup(func() { c.Close() })
	}
	return c, resp, err
}

// until reads frames until ok says so.
func until(t *testing.T, c *websocket.Conn, what string, ok func(mt int, b []byte) bool) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		mt, b, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		if ok(mt, b) {
			return
		}
	}
}

func message(typ string, into *map[string]any) func(int, []byte) bool {
	return func(mt int, b []byte) bool {
		m := map[string]any{}
		if mt != websocket.TextMessage || json.Unmarshal(b, &m) != nil || m["type"] != typ {
			return false
		}
		*into = m
		return true
	}
}

func (rig *joinRig) joined() bool { return rig.guest.hasJoined(rig.sess.UUID) }

func slotsInUse() int {
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	return len(joinedSlots)
}

func TestPortalJoinTerminalAndChat(t *testing.T) {
	rig := newJoinRig(t)
	id := rig.sess.UUID
	code, body, hdr := rig.get(t, rig.page)
	if code != 200 || !strings.Contains(body, `data-team-box="Ann"`) || !strings.Contains(body, `data-session-mode="chat"`) ||
		!strings.Contains(body, `assistant="fake"`) || hdr.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("page: %d %v %.2000s", code, hdr, body)
	}
	if s := rig.guest.status().Sessions; len(s) != 1 || !s[0].Joined || s[0].Offline {
		t.Errorf("status: %+v", s)
	}

	// Terminal, with the owner's addresses replaced by the guest's.
	ws, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake&team=1")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	until(t, ws, "status", message("status", &st))
	acProxy := agentChatProxyPort(agentChatPortFromPreview(previewPortStart + 1))
	if st["agentChatProxyPort"] != float64(acProxy) || st["publicPort"] != float64(0) || st["sessionName"] != "demo" {
		t.Errorf("status: %v", st)
	}
	// The guest sees what the user types, and cannot type.
	ws.WriteMessage(websocket.BinaryMessage, []byte("typed by ben\r"))
	ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
	until(t, ws, "pong", message("pong", &st)) // so that was read
	rig.sess.WriteInput([]byte("hello from ann\r"))
	var out bytes.Buffer
	until(t, ws, "terminal output", func(mt int, b []byte) bool {
		out.Write(b)
		return strings.Contains(out.String(), "hello from ann")
	})
	if strings.Contains(out.String(), "ben") {
		t.Errorf("a guest typed: %q", out.String())
	}

	// The Terminal pane: there once the user has opened it.
	child := uuid.New().String()
	q := "?assistant=shell&parent=" + id
	if code, body, _ := rig.get(t, "/session/"+child+q); code != 200 || !strings.Contains(body, `data-team-box="Ann"`) || !strings.Contains(body, `assistant="shell"`) {
		t.Fatalf("child page: %d", code)
	}
	cws, _, err := rig.dial(t, "/ws/"+child+q)
	if err != nil {
		t.Fatal(err)
	}
	cws.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, _, err := cws.ReadMessage(); !websocket.IsCloseError(err, 4001) {
		t.Errorf("a Terminal nobody opened: %v", err)
	}
	if findLocalSession(child) != nil {
		t.Fatal("a guest started a shell")
	}
	c, _, err := getOrCreateSession(SessionParams{UUID: child, Assistant: "shell", ParentUUID: id, WorkDir: rig.sess.WorkDir}, true)
	if err != nil {
		t.Fatal(err)
	}
	c.startPTYReader()
	if cws, _, err = rig.dial(t, "/ws/"+child+q); err != nil {
		t.Fatal(err)
	}
	cws.WriteMessage(websocket.BinaryMessage, []byte("echo $((40+3))x\r"))
	cws.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
	until(t, cws, "pong", message("pong", &st))
	c.WriteInput([]byte("echo $((40+2))x\r"))
	out.Reset()
	until(t, cws, "shell output", func(mt int, b []byte) bool { out.Write(b); return strings.Contains(out.String(), "42x") })
	if strings.Contains(out.String(), "43x") {
		t.Errorf("a guest typed in the Terminal: %q", out.String())
	}

	// Chat, in both forms.
	for _, base := range []string{rig.guestSrv.URL + "/proxy/" + id + "/agentchat", fmt.Sprintf("http://127.0.0.1:%d", acProxy)} {
		code, body, hdr := rig.get(t, base+"/")
		if code != 200 || hdr.Get("X-Agent-Reverse-Proxy") == "" || !strings.Contains(body, "chat page") {
			t.Fatalf("%s: %d %s", base, code, body)
		}
		if strings.Contains(body, authCookieName) || !strings.Contains(body, "mine=yes") {
			t.Errorf("%s: request cookies: %s", base, body)
		}
		if set := strings.Join(hdr.Values("Set-Cookie"), ";"); strings.Contains(set, authCookieName) || !strings.Contains(set, "app=kept") {
			t.Errorf("%s: Set-Cookie: %s", base, set)
		}
		if port := strings.Contains(base, fmt.Sprint(acProxy)); port != (hdr.Get("X-Frame-Options") == "") {
			t.Errorf("%s: X-Frame-Options = %q", base, hdr.Get("X-Frame-Options"))
		}
		cw, _, err := rig.dial(t, "ws"+strings.TrimPrefix(base, "http")+"/ws")
		if err != nil {
			t.Fatal(err)
		}
		cw.WriteMessage(websocket.TextMessage, []byte("hi"))
		until(t, cw, "the sender's name", func(_ int, b []byte) bool {
			return strings.HasPrefix(string(b), "echo {") && strings.Contains(string(b), `"name":"Ben"`)
		})
		until(t, cw, "chat echo", func(_ int, b []byte) bool { return string(b) == "echo hi" })
		resp, err := rig.client.Post(base+"/upload", "application/octet-stream", bytes.NewReader(make([]byte, 3<<20)))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != fmt.Sprint(3<<20) {
			t.Errorf("upload: %s", b)
		}
		if code, body, _ := rig.get(t, base+"/uploads/a.txt"); code != 200 || body != "attachment" {
			t.Errorf("attachment: %d %s", code, body)
		}
	}
	// The port form has the usual login check.
	for _, cookie := range []string{"", oldGuestCookie(portalTestPassword, id)} {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", acProxy), nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: authCookieName, Value: cookie})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("chat port with cookie %q: %d", cookie, resp.StatusCode)
		}
	}
}

func TestPortalOwnerServesOnlySharedSessions(t *testing.T) {
	rig := newJoinRig(t)
	id := rig.sess.UUID
	other := uuid.New().String()
	registerTestSession(t, other, &Session{Name: "private"})
	staged := uuid.New().String()
	stageSession(staged, SessionParams{Assistant: "fake"}, "new", "")
	defer takePendingSession(staged)

	ask := func(method, path string) int {
		req, _ := http.NewRequestWithContext(context.Background(), method, "http://"+rig.owner.state.BoxID+path, nil)
		resp, err := rig.guest.transport.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := ask("GET", portalSessionPath+id); code != 200 {
		t.Fatalf("shared session: %d", code)
	}
	for _, path := range []string{
		"/", "/session/" + id, "/api/repos", "/api/repo/branches", "/api/server/env", "/api/server/shutdown", "/api/sessions/live",
		"/api/session/new", "/api/session/" + id + "/share", "/api/session/" + id + "/aside", "/api/session/" + id + "/mcp-less/restart",
		"/api/session/" + id, "/api/portal", "/mcp", "/recording/" + id, "/api/recording/" + id, "/api/fork/" + id,
		"/proxy/" + id + "/preview/mcp", "/proxy/" + id, "/ws/" + id + "/x",
		portalSessionPath + other, "/ws/" + other, "/proxy/" + other + "/agentchat/", "/api/session/" + other + "/end",
		"/ws/" + staged, "/ws/" + uuid.New().String(), "/ws/" + staged + "?parent=" + other, "/ws/", "/proxy//agentchat/",
		"/api/session/" + other + "/end?parent=" + id,
		// Not for a guest, though the session is shared.
		"/api/session/" + id + "/end", "/api/session/" + id + "/chatlog",
		"/proxy/" + id + "/agentchat/mcp", "/proxy/" + id + "/agentchat/mcp/orchestrator", "/proxy/" + id + "/agentchat/api/secret",
		"/proxy/" + id + "/agentchat/api/mcp-app/call", "/proxy/" + id + "/agentchat/x/../api/secret",
		"/proxy/" + id + "/agentchat//api/secret", "/proxy/" + id + "/agentchat/%61pi/secret",
		portalPanePath + id + "/agentchat/api/ctx-only", portalPanePath + id + "/nothing/",
	} {
		for _, method := range []string{"GET", "POST"} {
			if code := ask(method, path); code != http.StatusNotFound {
				t.Errorf("%s %s: %d, want 404", method, path, code)
			}
		}
	}
	sessionsMu.RLock()
	n := len(sessions)
	sessionsMu.RUnlock()
	if n != 2 {
		t.Errorf("%d sessions, want 2: a request over the link made one", n)
	}

	// A web page on another site cannot open the guest's terminal.
	rig.open(t)
	d := websocket.Dialer{Jar: rig.client.Jar}
	if _, resp, err := d.Dial("ws"+strings.TrimPrefix(rig.guestSrv.URL, "http")+"/ws/"+id, http.Header{"Origin": {"https://evil.example"}}); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site WebSocket: %v %v", resp, err)
	}
	// Nor can a cookie from the removed link sharing, even one for this session.
	for _, path := range []string{"/session/" + id, "/ws/" + id, "/proxy/" + id + "/agentchat/", "/api/session/" + id + "/leave"} {
		r := httptest.NewRequest("POST", path, nil)
		r.AddCookie(&http.Cookie{Name: authCookieName, Value: oldGuestCookie(portalTestPassword, id)})
		w := httptest.NewRecorder()
		joinMux(rig.guest).ServeHTTP(w, r)
		if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "/swe-swe-auth/login") {
			t.Errorf("old guest cookie on %s: %d", path, w.Code)
		}
	}
	if rig.guest.joinedFor(id, "") == nil {
		t.Error("an old guest cookie left the joined session")
	}
}

func TestPortalUnshareAndEndCloseJoinedSession(t *testing.T) {
	rig := newJoinRig(t)
	id := rig.sess.UUID
	gone := func(what string) {
		t.Helper()
		eventually(t, what+": released", func() bool { return !rig.joined() && slotsInUse() == 0 })
		c, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake&team=1")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		until(t, c, "session_gone", message("session_gone", &m))
		if m["canRejoin"] == true || m["canResume"] == true || m["reason"] != what {
			t.Errorf("%s: %v", what, m)
		}
	}

	rig.open(t)
	ws, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake")
	if err != nil {
		t.Fatal(err)
	}
	rig.owner.setSessionShared(rig.sess, false)
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for err = nil; err == nil; {
		_, _, err = ws.ReadMessage()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Error("unsharing left the terminal connected")
	}
	gone("unshared")

	rig.share(t)
	rig.open(t)
	resp, err := rig.client.Post(rig.guestSrv.URL+"/api/session/"+id+"/end", "", nil)
	if err != nil || resp.StatusCode != http.StatusNotFound || rig.sess.isEnding() {
		t.Fatalf("end from the guest: %v %v", resp, err)
	}
	endSessionByUUID(id)
	eventually(t, "ended on the owner's box", func() bool {
		sessionsMu.RLock()
		defer sessionsMu.RUnlock()
		return len(sessions) == 0
	})
	gone("ended")
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	if len(sessions) != 0 {
		t.Error("asking for an ended session created one")
	}
}

func TestPortalLeaveKeepsOwnersSession(t *testing.T) {
	rig := newJoinRig(t)
	id := rig.sess.UUID
	rig.open(t)
	ws, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake")
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := rig.client.Post(rig.guestSrv.URL+"/api/session/"+id+"/leave", "", nil); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("leave: %v %v", resp, err)
	}
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for err = nil; err == nil; {
		_, _, err = ws.ReadMessage()
	}
	eventually(t, "slot released", func() bool { return slotsInUse() == 0 })
	if rig.sess.isEnding() || teamList(rig.guest) != "Ann:demo" {
		t.Error("leaving touched the owner's session")
	}
	// An open tab reconnecting must not join again by itself.
	c, _, err := rig.dial(t, "/ws/"+id+"?assistant=fake&team=1")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	until(t, c, "session_gone", message("session_gone", &m))
	if m["canRejoin"] != true || rig.joined() {
		t.Errorf("after leaving: %v", m)
	}
	rig.open(t)
	if !rig.joined() {
		t.Error("could not open it again")
	}
}

func (rig *joinRig) post(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := rig.client.Post(rig.guestSrv.URL+path, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// The homepage's Preview button opens the session without going to its page.
func TestPortalJoinWithoutThePage(t *testing.T) {
	rig := newJoinRig(t)
	path := "/api/session/" + rig.sess.UUID + "/join"
	if code, _, _ := rig.get(t, path); code != http.StatusMethodNotAllowed || rig.joined() {
		t.Errorf("GET: %d, joined %v", code, rig.joined())
	}
	for _, what := range []string{"first", "again"} {
		code, body := rig.post(t, path)
		var got struct {
			UUID string `json:"uuid"`
			Port int    `json:"previewProxyPort"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil || code != 200 || got.UUID != rig.sess.UUID {
			t.Fatalf("%s: %d %s %v", what, code, body, err)
		}
		if !singlePortMode && got.Port == 0 {
			t.Errorf("%s: no preview port in %s", what, body)
		}
		if !rig.joined() || slotsInUse() != 1 {
			t.Errorf("%s: joined %v, %d slots", what, rig.joined(), slotsInUse())
		}
	}
	if code, _ := rig.post(t, "/api/session/"+uuid.New().String()+"/join"); code != http.StatusNotFound {
		t.Errorf("a session nobody shares: %d", code)
	}
}

func TestPortalJoinedSlotSurvivesLinkLoss(t *testing.T) {
	rig := newJoinRig(t)
	rig.open(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { // keep every link going up and down for a while
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
				dropLinks(rig.host)
			}
		}
	}()
	for end := time.Now().Add(400 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if !rig.joined() || slotsInUse() != 1 {
			t.Error("a lost link released the slot")
			break
		}
	}
	close(stop)
	<-done

	// The owner's box goes away; the guest stays connected to the host.
	eventually(t, "steady", func() bool { return teamList(rig.guest) == "Ann:demo" })
	rig.owner.leave()
	eventually(t, "shown as offline", func() bool {
		s := rig.guest.status().Sessions
		return len(s) == 1 && s[0].Offline && s[0].Joined
	})
	if !rig.joined() {
		t.Error("released while the owner was away")
	}
	if code, _, _ := rig.get(t, rig.page); code != 200 {
		t.Errorf("page while the owner is away: %d", code)
	}
	if code, _, _ := rig.get(t, "/proxy/"+rig.sess.UUID+"/agentchat/"); code != http.StatusBadGateway {
		t.Errorf("chat while the owner is away: %d", code)
	}
	rig.guest.leave()
	eventually(t, "leaving the portal releases it", func() bool { return !rig.joined() && slotsInUse() == 0 })
}

func TestPortalJoinWhenFullOrLocal(t *testing.T) {
	rig := newJoinRig(t)
	previewPortEnd = previewPortStart // the owner's session has the only slot
	code, body, _ := rig.get(t, rig.page)
	if code != http.StatusServiceUnavailable || !strings.Contains(body, "no room for another session") || rig.joined() {
		t.Errorf("full box: %d %s", code, body)
	}
	if !noRoom() {
		t.Error("a full box says it has room")
	}
	if code, body := rig.post(t, "/api/session/"+rig.sess.UUID+"/join"); code != http.StatusServiceUnavailable || !strings.Contains(body, "no room for another session") || rig.joined() {
		t.Errorf("join a full box: %d %s", code, body)
	}
	previewPortEnd = previewPortStart + 1
	rig.open(t)
	sessionsMu.Lock()
	_, _, _, _, _, err := findAvailablePortQuintuple()
	sessionsMu.Unlock()
	if err == nil {
		t.Error("a new session could take the joined session's slot")
	}

	// A session of this box's own always wins over a joined one.
	local := newTestPortal(t, func(o *portalOptions) { o.listOwn = func(*portal) []portalSession { return nil } })
	joinTestPortal(t, local, rig.host.status().JoinLink, "Cat")
	eventually(t, "listed", func() bool { return teamList(local) == "Ann:demo" })
	if local.routeJoined(httptest.NewRecorder(), httptest.NewRequest("GET", rig.page, nil)) {
		t.Error("a local session was treated as a teammate's")
	}
	if off := newTestPortal(t, noLocalSessions); off.routeJoined(httptest.NewRecorder(), httptest.NewRequest("GET", rig.page, nil)) {
		t.Error("handled with no portal")
	}
}

func TestStripLoginCookie(t *testing.T) {
	h := http.Header{"Cookie": {authCookieName + `=x; a="q; r"; b=1`, authCookieName + "=y"}}
	stripLoginCookie(h)
	if got := h.Values("Cookie"); len(got) != 1 || got[0] != `a="q; r"; b=1` {
		t.Errorf("%q", got)
	}
}
