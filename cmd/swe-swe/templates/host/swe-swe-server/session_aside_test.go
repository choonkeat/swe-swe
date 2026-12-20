package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// swapSpawnSession stubs the "create a live session" step of P1 so tests can
// drive startSessionWithFirstMessage without spawning a real agent.
func swapSpawnSession(t *testing.T, fn func(p SessionParams) (*Session, error)) {
	t.Helper()
	orig := spawnSession
	spawnSession = fn
	t.Cleanup(func() { spawnSession = orig })
}

// firstMessageFake wires a slow-ready agent-chat: send_chat_message is refused
// (nothing listening yet) refusals times, then accepted. It records every
// accepted payload so tests can assert exactly-once delivery.
type firstMessageFake struct {
	mu        sync.Mutex
	refusals  int
	pushes    []map[string]string
	pushCalls int
}

func (f *firstMessageFake) install(t *testing.T) {
	t.Helper()
	stubChatPush(t, func(string) (string, error) { return "", nil }) // shrink wait/retry vars
	chatNudgeDelay = 10 * time.Millisecond
	t.Cleanup(func() { chatNudgeDelay = 4 * time.Second })
	swapOrchestrator(t, func(_ int, tool string, args any) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch tool {
		case "send_chat_message":
			f.pushCalls++
			if f.pushCalls <= f.refusals {
				return "", errChatNotListening
			}
			f.pushes = append(f.pushes, args.(map[string]string))
			return "message pushed", nil
		case "agent_waiting":
			return `{"waiting":false}`, nil
		case "get_chat_history":
			return historyWithUnreadMessage, nil
		}
		return "", nil
	})
}

func TestBuildAsideParams(t *testing.T) {
	parent := &Session{
		UUID:      "parent-uuid",
		Assistant: "claude",
		WorkDir:   "/worktrees/feat-x",
		ExtraArgs: "--channels server:agent-chat",
		Theme:     "dark",
	}
	p := buildAsideParams(parent, "child-uuid", "side q")
	want := SessionParams{
		UUID:             "child-uuid",
		Assistant:        "claude",
		Name:             "side q",
		WorkDir:          "/worktrees/feat-x",
		SessionMode:      "chat",
		ExtraArgs:        "--channels server:agent-chat",
		Theme:            "dark",
		InheritCredsFrom: "parent-uuid",
		OriginUUID:       "parent-uuid",
	}
	if p != want {
		t.Errorf("buildAsideParams =\n %+v\nwant\n %+v", p, want)
	}
	// Must NOT be a terminal child: that would share the parent's ports.
	if p.ParentUUID != "" {
		t.Errorf("ParentUUID = %q, must stay empty for a side conversation", p.ParentUUID)
	}
}

// The core P1 promise: the first message arrives even though the new session's
// agent-chat takes a while to start listening, it arrives exactly once and
// unstamped (it is the user's words, not another session's), and the idle
// agent is woken even when a browser tab already attached to the session --
// the browser only types its nudge for messages typed IN the page.
func TestStartSessionWithFirstMessageDeliversAfterAgentChatReady(t *testing.T) {
	f := &firstMessageFake{refusals: 3}
	f.install(t)

	sess, collect := nudgeSession(t)
	sess.Assistant = "claude"
	sess.wsClients = map[*SafeConn]bool{nil: true} // a browser tab is attached
	var gotParams SessionParams
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		gotParams = p
		sess.UUID = p.UUID
		return sess, nil
	})

	text := "Side question about another conversation.\nQuestion: why?"
	got, res, err := startSessionWithFirstMessage(SessionParams{UUID: "child-1", Assistant: "claude", OriginUUID: "p"}, text)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got != sess || gotParams.UUID != "child-1" || gotParams.OriginUUID != "p" {
		t.Errorf("spawned with %+v, got sess %p want %p", gotParams, got, sess)
	}
	if !res.Delivered || res.Error != "" {
		t.Errorf("result = %+v, want delivered with no error", res)
	}
	if res.UUID != "child-1" || res.URL != "/session/child-1?assistant=claude&session=chat" {
		t.Errorf("result uuid/url = %q %q", res.UUID, res.URL)
	}
	if len(f.pushes) != 1 {
		t.Fatalf("pushes = %d, want exactly 1 (after %d refusals)", len(f.pushes), f.refusals)
	}
	if f.pushes[0]["text"] != text {
		t.Errorf("pushed text = %q, want %q", f.pushes[0]["text"], text)
	}
	if _, stamped := f.pushes[0]["from_session"]; stamped {
		t.Errorf("first message must arrive as the user's words, not stamped from a session: %v", f.pushes[0])
	}
	if typed := collect(); !strings.Contains(typed, chatNudgeText) {
		t.Errorf("idle agent was not woken although a browser was attached; typed %q", typed)
	}
}

// Fallback: agent-chat never comes up. The session still exists (the user can
// open it and see what happened), the caller learns the message was not
// delivered and why, and nothing is typed into the terminal.
func TestStartSessionWithFirstMessageReportsUndelivered(t *testing.T) {
	f := &firstMessageFake{refusals: 1 << 30}
	f.install(t)

	sess, collect := nudgeSession(t)
	sess.Assistant = "claude"
	swapSpawnSession(t, func(p SessionParams) (*Session, error) { sess.UUID = p.UUID; return sess, nil })

	got, res, err := startSessionWithFirstMessage(SessionParams{UUID: "child-2", Assistant: "claude"}, "hello")
	if err != nil || got != sess {
		t.Fatalf("session must still be returned: sess=%v err=%v", got, err)
	}
	if res.Delivered || res.Error == "" {
		t.Errorf("result = %+v, want undelivered with an error", res)
	}
	if res.URL == "" {
		t.Errorf("url must still be returned so the user can open the session")
	}
	if typed := collect(); typed != "" {
		t.Errorf("nothing should be typed when delivery failed, got %q", typed)
	}
}

func TestStartSessionWithFirstMessageSpawnError(t *testing.T) {
	swapSpawnSession(t, func(SessionParams) (*Session, error) { return nil, errSessionGone })
	if _, _, err := startSessionWithFirstMessage(SessionParams{UUID: "x"}, "hi"); err == nil {
		t.Fatal("want spawn error surfaced")
	}
}

func postAside(t *testing.T, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	return rr
}

func TestHandleSessionAsideAPI(t *testing.T) {
	f := &firstMessageFake{}
	f.install(t)
	registerTestSession(t, "parent-a", &Session{Assistant: "claude", WorkDir: "/workspace", Theme: "light"})

	child, _ := nudgeSession(t)
	var gotParams SessionParams
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		gotParams = p
		child.UUID, child.Assistant = p.UUID, p.Assistant
		return child, nil
	})

	rr := postAside(t, "/api/session/parent-a/aside", url.Values{"text": {"the question"}}, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body)
	}
	var body struct {
		UUID      string `json:"uuid"`
		URL       string `json:"url"`
		Delivered bool   `json:"delivered"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("json: %v (%s)", err, rr.Body)
	}
	if body.UUID == "" || body.UUID == "parent-a" || body.URL != "/session/"+body.UUID+"?assistant=claude&session=chat" || !body.Delivered {
		t.Errorf("body = %+v", body)
	}
	if gotParams.OriginUUID != "parent-a" || gotParams.InheritCredsFrom != "parent-a" || gotParams.WorkDir != "/workspace" || gotParams.SessionMode != "chat" {
		t.Errorf("child params = %+v", gotParams)
	}
	if len(f.pushes) != 1 || f.pushes[0]["text"] != "the question" {
		t.Errorf("pushes = %v", f.pushes)
	}
}

func TestHandleSessionAsideAPIRejects(t *testing.T) {
	t.Setenv("SWE_SWE_PASSWORD", "master")
	registerTestSession(t, "parent-b", &Session{Assistant: "claude"})
	swapSpawnSession(t, func(SessionParams) (*Session, error) {
		t.Error("must not spawn")
		return nil, errSessionGone
	})

	// Only POST creates (GET serves the side-effect-free launch page, see
	// TestHandleSessionAsideAPIGetServesLaunchPage); anything else is refused.
	req := httptest.NewRequest(http.MethodDelete, "/api/session/parent-b/aside", nil)
	rr := httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE status = %d, want 405", rr.Code)
	}
	// A shared-session guest may not spawn sessions, same as /api/session/new.
	guest := &http.Cookie{Name: authCookieName, Value: authSignScopedCookie("master", "parent-b")}
	if rr := postAside(t, "/api/session/parent-b/aside", url.Values{"text": {"q"}}, guest); rr.Code != http.StatusForbidden {
		t.Errorf("scoped guest status = %d, want 403", rr.Code)
	}
	if rr := postAside(t, "/api/session/nope/aside", url.Values{"text": {"q"}}, nil); rr.Code != http.StatusNotFound {
		t.Errorf("unknown parent status = %d, want 404", rr.Code)
	}
	if rr := postAside(t, "/api/session/parent-b/aside", url.Values{"text": {"  "}}, nil); rr.Code != http.StatusBadRequest {
		t.Errorf("blank text status = %d, want 400", rr.Code)
	}
}

// The guest policy is also enforced centrally in authMiddleware.
func TestScopedGuestCannotReachAside(t *testing.T) {
	if scopedPathAllowed("guest-uuid", "/api/session/guest-uuid/aside") {
		t.Error("a shared-session guest must not be able to spawn a side session from their own session")
	}
}

// MCP create_session with first_message is P1 for agents (assistant-mode):
// the caller becomes the origin, and the message is delivered.
func TestCreateSessionToolFirstMessage(t *testing.T) {
	f := &firstMessageFake{refusals: 1}
	f.install(t)
	child, _ := nudgeSession(t)
	var gotParams SessionParams
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		gotParams = p
		child.UUID, child.Assistant, child.Name, child.WorkDir = p.UUID, p.Assistant, p.Name, "/repos/x/workspace"
		return child, nil
	})

	out, err := createSessionTool("caller-uuid", createSessionArgs{
		Assistant: "claude", Name: "triage: fix login", RepoPath: "/repos/x/workspace",
		FirstMessage: "please fix login",
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if gotParams.OriginUUID != "caller-uuid" || gotParams.InheritCredsFrom != "caller-uuid" ||
		gotParams.RepoPath != "/repos/x/workspace" || gotParams.SessionMode != "chat" || gotParams.ParentUUID != "" {
		t.Errorf("params = %+v", gotParams)
	}
	var info map[string]any
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("json: %v (%s)", err, out)
	}
	if info["uuid"] != gotParams.UUID || info["url"] != "/session/"+gotParams.UUID+"?assistant=claude&session=chat" ||
		info["delivered"] != true || info["originUUID"] != "caller-uuid" {
		t.Errorf("output = %s", out)
	}
	if len(f.pushes) != 1 || f.pushes[0]["text"] != "please fix login" {
		t.Errorf("pushes = %v", f.pushes)
	}
}

// Without first_message nothing changes: no origin link, no push.
func TestCreateSessionToolWithoutFirstMessage(t *testing.T) {
	f := &firstMessageFake{}
	f.install(t)
	child, _ := nudgeSession(t)
	var gotParams SessionParams
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		gotParams = p
		child.UUID, child.Assistant = p.UUID, p.Assistant
		return child, nil
	})
	out, err := createSessionTool("caller-uuid", createSessionArgs{Assistant: "claude", RepoPath: "/workspace"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if gotParams.OriginUUID != "" || gotParams.InheritCredsFrom != "caller-uuid" {
		t.Errorf("params = %+v", gotParams)
	}
	if f.pushCalls != 0 {
		t.Errorf("push calls = %d, want 0", f.pushCalls)
	}
	if strings.Contains(out, "delivered") || strings.Contains(out, "originUUID") {
		t.Errorf("plain create_session output must not grow first-message fields: %s", out)
	}
}

func TestCreateSessionToolRequiresCaller(t *testing.T) {
	swapSpawnSession(t, func(SessionParams) (*Session, error) { t.Error("must not spawn"); return nil, errSessionGone })
	if _, err := createSessionTool("", createSessionArgs{Assistant: "claude", RepoPath: "/workspace"}); err == nil {
		t.Error("want unauthenticated error")
	}
}

// Phase 2: the Ask aside link is a plain GET (opened in a new tab from the
// agent-chat iframe). GET must have NO side effects -- it only serves the
// launch page, whose script POSTs the #fragment text back to this same path.
func TestHandleSessionAsideAPIGetServesLaunchPage(t *testing.T) {
	registerTestSession(t, "parent-g", &Session{Assistant: "claude", WorkDir: "/repos/themed"})
	swapSpawnSession(t, func(SessionParams) (*Session, error) {
		t.Error("GET must not spawn a session")
		return nil, errSessionGone
	})
	req := httptest.NewRequest(http.MethodGet, "/api/session/parent-g/aside", nil)
	rr := httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	body := rr.Body.String()
	for _, want := range []string{"/modules/aside-launch.js", "launchAside", "/api/session/parent-g/aside",
		// Themed like the rest of the app, with the parent chat's color.
		"/styles/theme.css", `data-parent="parent-g"`, `data-where-key="/repos/themed"`} {
		if !strings.Contains(body, want) {
			t.Errorf("launch page missing %q:\n%s", want, body)
		}
	}
}

// The launch page embeds the parent uuid into a script; a hostile path must
// not be able to break out of it.
func TestHandleSessionAsideAPIGetEscapesUUID(t *testing.T) {
	bad := `x"</script><script>alert(1)</script>`
	registerTestSession(t, bad, &Session{Assistant: "claude"})
	req := httptest.NewRequest(http.MethodGet, "/api/session/"+url.PathEscape(bad)+"/aside", nil)
	req.URL.Path = "/api/session/" + bad + "/aside"
	rr := httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if strings.Contains(rr.Body.String(), "<script>alert(1)") {
		t.Errorf("uuid not escaped in launch page:\n%s", rr.Body.String())
	}
}

func TestHandleSessionAsideAPIGetRejects(t *testing.T) {
	t.Setenv("SWE_SWE_PASSWORD", "master")
	registerTestSession(t, "parent-h", &Session{Assistant: "claude"})
	guest := &http.Cookie{Name: authCookieName, Value: authSignScopedCookie("master", "parent-h")}
	req := httptest.NewRequest(http.MethodGet, "/api/session/parent-h/aside", nil)
	req.AddCookie(guest)
	rr := httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("guest GET status = %d, want 403", rr.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/session/nope/aside", nil)
	rr = httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Errorf("unknown parent GET status = %d, want 404", rr.Code)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/session/parent-h/aside", nil)
	rr = httptest.NewRecorder()
	handleSessionAsideAPI(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT status = %d, want 405", rr.Code)
	}
}
