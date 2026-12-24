package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// homepageSessions replaces the live-session table for one test.
func homepageSessions(t *testing.T, list ...*Session) {
	t.Helper()
	sessionsMu.Lock()
	orig := sessions
	sessions = map[string]*Session{}
	for _, s := range list {
		sessions[s.UUID] = s
	}
	sessionsMu.Unlock()
	t.Cleanup(func() {
		sessionsMu.Lock()
		sessions = orig
		sessionsMu.Unlock()
	})
}

func assistantSession(uuid, name string) *Session {
	return &Session{UUID: uuid, Name: name, Assistant: "claude", SessionMode: "chat", AgentChatPort: 4001, CreatedAt: time.Now()}
}

func onlyAssistants(t *testing.T, binaries ...string) {
	t.Helper()
	orig := availableAssistants
	availableAssistants = []AssistantConfig{{Binary: "shell"}}
	for _, b := range binaries {
		availableAssistants = append(availableAssistants, AssistantConfig{Name: b, Binary: b, Homepage: true})
	}
	t.Cleanup(func() { availableAssistants = orig })
}

func homepageReq(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	handleHomepageAssistantAPI(w, r)
	return w
}

func TestFindAssistantSession(t *testing.T) {
	ending := assistantSession("ending", "Assistant a/b@main")
	ending.ending = true
	child := assistantSession("child", "Assistant (Terminal)")
	child.ParentUUID = "x"
	terminal := assistantSession("term", "Assistant term")
	terminal.SessionMode = "terminal"
	homepageSessions(t, ending, child, terminal, assistantSession("other", "My Assistant work"))
	if s := findAssistantSession(); s != nil {
		t.Fatalf("found %s, want none", s.UUID)
	}

	// Agents rename their session; the homepage's own must not get lost by it.
	renamed := assistantSession("renamed", "Login page fix")
	renamed.HomepageAssistant = true
	homepageSessions(t, renamed)
	if s := findAssistantSession(); s == nil || s.UUID != "renamed" {
		t.Fatalf("found %+v, want the homepage's renamed session", s)
	}

	older, newer := assistantSession("older", "Assistant"), assistantSession("newer", "Assistant a/b@main")
	older.CreatedAt = newer.CreatedAt.Add(-time.Hour)
	homepageSessions(t, older, newer)
	if s := findAssistantSession(); s == nil || s.UUID != "newer" {
		t.Fatalf("found %+v, want the newest", s)
	}
}

func TestHomepageAssistantGetStartsNothing(t *testing.T) {
	workingPairs(t)
	homepageSessions(t)
	swapSpawnSession(t, func(SessionParams) (*Session, error) {
		t.Error("GET created a session")
		return nil, errors.New("no")
	})
	orig := starterCommand
	starterCommand = func() *exec.Cmd { t.Error("GET started the starter"); return exec.Command("false") }
	t.Cleanup(func() { starterCommand = orig })

	if w := homepageReq("GET", "/api/homepage/assistant", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Errorf("= %d %q", w.Code, w.Body)
	}
	homepageSessions(t, assistantSession("a1", "Assistant"))
	w := homepageReq("GET", "/api/homepage/assistant", "")
	var got homepageAssistant
	json.Unmarshal(w.Body.Bytes(), &got)
	if got.UUID != "a1" || got.ChatPath != "/proxy/a1/agentchat/" || got.URL != "/session/a1?assistant=claude&session=chat" {
		t.Errorf("= %+v", got)
	}
}

// Two tabs pressing Send together must end up in ONE assistant, both messages
// delivered: the first starts it, the second goes into its chat.
func TestHomepageAssistantConcurrentSendsShareOneSession(t *testing.T) {
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspaceDir, Agent: "claude"})
	homepageSessions(t)
	var mu sync.Mutex
	var texts []string
	stubChatPush(t, func(string) (string, error) { return "", nil })
	swapOrchestrator(t, func(_ int, tool string, args any) (string, error) {
		if tool == "send_chat_message" {
			mu.Lock()
			defer mu.Unlock()
			texts = append(texts, args.(map[string]string)["text"])
		}
		if tool == "agent_waiting" {
			return `{"waiting":true}`, nil
		}
		return "", nil
	})
	spawns := 0
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		spawns++
		if p.SessionMode != "chat" || p.Assistant != "claude" || p.Name != "Assistant" || !p.HomepageAssistant || p.OriginUUID != "" {
			t.Errorf("params = %+v", p)
		}
		s := assistantSession(p.UUID, p.Name)
		sessionsMu.Lock()
		sessions[p.UUID] = s
		sessionsMu.Unlock()
		return s, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := homepageReq("POST", "/api/homepage/assistant", `{"text":"fix login"}`); w.Code != 200 {
				t.Errorf("= %d %s", w.Code, w.Body)
			}
		}()
	}
	wg.Wait()
	if spawns != 1 {
		t.Errorf("spawned %d sessions, want 1", spawns)
	}
	if len(texts) != 2 || texts[0] != "/swe-swe:assistant-mode fix login" || texts[1] != "fix login" {
		t.Errorf("texts = %q", texts)
	}
}

func TestHomepageAssistantForwardsFiles(t *testing.T) {
	homepageSessions(t, assistantSession("a1", "Assistant"))
	var calls []map[string]any
	refuse := false
	stubChatPush(t, func(string) (string, error) { return "", nil })
	swapOrchestrator(t, func(_ int, tool string, args any) (string, error) {
		if tool != "send_chat_message" {
			return `{"waiting":true}`, nil
		}
		m, ok := args.(map[string]any)
		if !ok {
			m = map[string]any{"text": args.(map[string]string)["text"]}
		}
		calls = append(calls, m)
		if refuse && m["files"] != nil {
			return "", errors.New(`unexpected additional properties ["files"]`)
		}
		return "", nil
	})
	body := `{"text":"see","files":[{"path":"/tmp/agent-chat-uploads-1/0123abcd-a.png","type":"image/png"}]}`
	if w := homepageReq("POST", "/api/homepage/assistant", body); w.Code != 200 {
		t.Fatalf("= %d %s", w.Code, w.Body)
	}
	if len(calls) != 1 || calls[0]["text"] != "see" || len(calls[0]["files"].([]chatFile)) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	// An agent-chat without the argument still gets the path, in the text.
	calls, refuse = nil, true
	homepageReq("POST", "/api/homepage/assistant", body)
	if len(calls) != 2 || !strings.Contains(calls[1]["text"].(string), "0123abcd-a.png") {
		t.Fatalf("fallback calls = %+v", calls)
	}
}

func TestHomepageAssistantRejects(t *testing.T) {
	onlyAssistants(t)
	workingPairs(t, assistantPair{Repo: workspaceDir, Agent: "claude"})
	homepageSessions(t)
	if w := homepageReq("POST", "/api/homepage/assistant", `{"text":" "}`); w.Code != 400 {
		t.Errorf("empty message = %d", w.Code)
	}
	if w := homepageReq("POST", "/api/homepage/assistant", `{"text":"hi"}`); w.Code != 400 {
		t.Errorf("no agent installed = %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/api/homepage/assistant", strings.NewReader(`{"text":"hi"}`))
	r.Header.Set("Content-Type", "text/plain") // what a cross-site form can send
	w := httptest.NewRecorder()
	handleHomepageAssistantAPI(w, r)
	if w.Code != 415 {
		t.Errorf("text/plain = %d", w.Code)
	}
	for _, p := range []string{"/api/homepage/assistant", "/api/homepage/assistant/input", "/api/homepage/assistant/complete", "/proxy/starter/agentchat/"} {
		if scopedPathAllowed("guest-session", p) {
			t.Errorf("shared-session guest may reach %s", p)
		}
	}
}

func TestAssistantFirstMessage(t *testing.T) {
	orig := sweHomeDir
	sweHomeDir = t.TempDir()
	t.Cleanup(func() { sweHomeDir = orig })
	if got := assistantFirstMessage("opencode", "hi"); got != "/swe-swe:assistant-mode hi" {
		t.Errorf("without the file = %q", got)
	}
	dir := filepath.Join(sweHomeDir, "commands", "md", "swe-swe")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "assistant-mode.md"), []byte("x"), 0o644)
	if got := assistantFirstMessage("opencode", "hi"); !strings.Contains(got, dir+"/assistant-mode.md") {
		t.Errorf("opencode is not told where the instructions are: %q", got)
	}
	if got := assistantFirstMessage("claude", "hi"); got != "/swe-swe:assistant-mode hi" {
		t.Errorf("claude = %q", got)
	}
}

// The homepage has no terminal, so the server types what the session page would.
func TestHomepageAssistantInput(t *testing.T) {
	origGap := homepageKeyGap
	homepageKeyGap = time.Millisecond
	chatNudgeDelay = 10 * time.Millisecond
	t.Cleanup(func() { homepageKeyGap, chatNudgeDelay = origGap, 4*time.Second })
	for _, c := range []struct{ body, want string }{
		{`{"uuid":"U","action":"interrupt","text":"check_messages"}`, "\x1bcheck_messages\r"},
		{`{"uuid":"U","action":"clear"}`, "/clear\r"},
		{`{"uuid":"U","action":"permission","text":"1"}`, "1\r"},
	} {
		sess, collect := nudgeSession(t)
		sess.Name, sess.SessionMode = "Assistant", "chat"
		homepageSessions(t, sess)
		sessionsMu.Lock()
		sessions = map[string]*Session{"U": sess}
		sessionsMu.Unlock()
		if w := homepageReq("POST", "/api/homepage/assistant/input", c.body); w.Code != 204 {
			t.Errorf("%s = %d %s", c.body, w.Code, w.Body)
		}
		if got := collect(); got != c.want {
			t.Errorf("%s typed %q, want %q", c.body, got, c.want)
		}
	}
	homepageSessions(t, &Session{UUID: "work", Name: "Fix login", SessionMode: "chat", AgentChatPort: 1})
	if w := homepageReq("POST", "/api/homepage/assistant/input", `{"uuid":"work","action":"clear"}`); w.Code != 404 {
		t.Errorf("typing into a non-assistant session = %d, want 404", w.Code)
	}
}

func TestStarterEnvKeepsNothingOfASession(t *testing.T) {
	t.Setenv("AGENT_CHAT_EXPORT_DIR", "agent-chats")
	t.Setenv("AGENT_CHAT_EVENT_LOG", "/tmp/x.jsonl")
	t.Setenv("AGENT_CHAT_DISABLE", "1")
	t.Setenv("SESSION_UUID", "s")
	t.Setenv("SWE_TUNNEL_IDENTITY_KEY", "secret")
	env := strings.Join(starterEnv(4567), "\n") + "\n"
	for _, bad := range []string{"AGENT_CHAT_EXPORT_DIR=", "AGENT_CHAT_EVENT_LOG=", "AGENT_CHAT_DISABLE=", "\nSESSION_UUID=", "SWE_TUNNEL_IDENTITY_KEY="} {
		if strings.Contains("\n"+env, bad) {
			t.Errorf("env still has %s", bad)
		}
	}
	if !strings.Contains(env, "AGENT_CHAT_PORT=4567\n") {
		t.Error("no AGENT_CHAT_PORT")
	}
}

func TestStarterIsSharedRestartedAndStopped(t *testing.T) {
	homepageSessions(t)
	starts := 0
	orig := starterCommand
	starterCommand = func() *exec.Cmd { starts++; return exec.Command("sleep", "60") }
	t.Cleanup(func() { homepageStarter.stop(); starterCommand = orig })

	if w := homepageReq("POST", "/api/homepage/assistant/starter", "{}"); !strings.Contains(w.Body.String(), `"/proxy/starter/agentchat/"`) {
		t.Fatalf("= %d %s", w.Code, w.Body)
	}
	homepageReq("POST", "/api/homepage/assistant/starter", "{}")
	if starts != 1 {
		t.Fatalf("started %d times, want one shared process", starts)
	}
	homepageStarter.stop()
	if homepageStarter.target() != nil {
		t.Error("still routed after stop")
	}
	homepageReq("POST", "/api/homepage/assistant/starter", "{}")
	if starts != 2 {
		t.Errorf("not started again after a stop (%d)", starts)
	}
	// With an assistant running there is nothing to start.
	homepageStarter.stop()
	homepageSessions(t, assistantSession("a1", "Assistant"))
	if w := homepageReq("POST", "/api/homepage/assistant/starter", "{}"); !strings.Contains(w.Body.String(), "/proxy/a1/") || starts != 2 {
		t.Errorf("= %s, starts %d", w.Body, starts)
	}
}

// Nobody is asked whether to share the homepage's assistant chat, so it starts
// private even where the repo's last choice was to share.
func TestHomepageAssistantStartsPrivate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", "/usr/bin:/bin") // no md-serve
	origPortal, origAssistants, origRecordings, origCtx := teamPortal, availableAssistants, recordingsDir, serverCtx
	t.Cleanup(func() {
		teamPortal, availableAssistants, recordingsDir, serverCtx = origPortal, origAssistants, origRecordings, origCtx
	})
	availableAssistants = []AssistantConfig{{Name: "Fake", Binary: "fake", ShellCmd: "cat"}}
	recordingsDir = t.TempDir()
	if serverCtx == nil {
		serverCtx = context.Background()
	}
	homepageSessions(t)
	teamPortal = newTestPortal(t, noLocalSessions)
	if err := teamPortal.host("https://team.example", "Hub"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	teamPortal.rememberShared("team.example", dir, true)

	for _, tc := range []struct {
		assistant bool
		want      string
	}{{false, "team.example"}, {true, ""}} {
		id := uuid.New().String()
		sess, _, err := getOrCreateSession(SessionParams{UUID: id, Assistant: "fake", WorkDir: dir, SessionMode: "terminal", HomepageAssistant: tc.assistant}, true)
		if err != nil {
			t.Fatal(err)
		}
		sess.startPTYReader()
		t.Cleanup(func() { endSessionByUUID(id) })
		if sess.SharedOn != tc.want {
			t.Errorf("homepage assistant = %v: shared on %q, want %q", tc.assistant, sess.SharedOn, tc.want)
		}
	}
	if !teamPortal.defaultShared(dir) {
		t.Error("the assistant chat changed the repo's choice")
	}
}

// homepageRepos lays out a default workspace and one external repo, with a
// worktree beside it.
func homepageRepos(t *testing.T) (workspace, repo string) {
	t.Helper()
	repo = newRepoPrepareTestRepo(t, false)
	workspace = t.TempDir()
	orig := workspaceDir
	workspaceDir = workspace
	t.Cleanup(func() { workspaceDir = orig })
	if err := os.MkdirAll(filepath.Join(filepath.Dir(repo), "worktrees", "x", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return workspace, repo
}

// The running assistant keeps its repo; a page that still has another one
// picked (or a deleted one) can go on talking to it.
func TestHomepageAssistantRunningIgnoresRepo(t *testing.T) {
	homepageRepos(t)
	homepageSessions(t, assistantSession("a1", "Assistant"))
	stubChatPush(t, func(string) (string, error) { return "", nil })
	swapOrchestrator(t, func(int, string, any) (string, error) { return `{"waiting":true}`, nil })
	if w := homepageReq("POST", "/api/homepage/assistant", `{"text":"hi","repo":"/gone"}`); w.Code != 200 {
		t.Errorf("= %d %s", w.Code, w.Body)
	}
}

func TestReposAPIReportsCheckedOutBranch(t *testing.T) {
	workspace, repo := homepageRepos(t)
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := gitWrite(dir, args...); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	get := func() (string, string) {
		w := httptest.NewRecorder()
		handleReposAPI(w, httptest.NewRequest("GET", "/api/repos", nil))
		var got struct {
			WorkspaceBranch string     `json:"workspaceBranch"`
			Repos           []RepoInfo `json:"repos"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Repos) != 1 {
			t.Fatalf("repos = %s (%v)", w.Body, err)
		}
		return got.WorkspaceBranch, got.Repos[0].Branch
	}
	if ws, r := get(); ws != "" || r != "main" {
		t.Errorf("= %q %q, want no branch outside git, and main", ws, r)
	}
	git(workspace, "init", "-q", "-b", "trunk") // no commit yet
	git(repo, "checkout", "-q", "-b", "fix/login")
	if ws, r := get(); ws != "trunk" || r != "fix/login" {
		t.Errorf("= %q %q", ws, r)
	}
	git(repo, "checkout", "-q", "--detach")
	if _, r := get(); r != "detached HEAD" {
		t.Errorf("detached = %q", r)
	}
}

// "/" before a session exists: the same list a session of that pair gives, and
// nothing is started for it.
func TestHomepageCommandsMatchASession(t *testing.T) {
	workspace, repo := homepageRepos(t)
	t.Setenv("HOME", t.TempDir())
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("---\ndescription: d\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(workspace, ".claude", "commands", "in-workspace.md"))
	write(filepath.Join(workspace, ".opencode", "command", "for-opencode.md"))
	write(filepath.Join(repo, ".claude", "commands", "in-repo.md"))
	write(filepath.Join(os.Getenv("HOME"), ".claude", "commands", "swe-swe", "setup.md"))
	onlyAssistants(t, "claude", "opencode")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"}, assistantPair{Repo: workspace, Agent: "opencode"}, assistantPair{Repo: repo, Agent: "claude"})
	orig := starterCommand
	starterCommand = func() *exec.Cmd { t.Error("started the starter"); return exec.Command("false") }
	t.Cleanup(func() { starterCommand = orig })

	for _, c := range []struct{ repo, agent, want string }{
		{workspace, "claude", "in-workspace,swe-swe:setup"},
		{workspace, "opencode", "for-opencode"},
		{repo, "claude", "in-repo,swe-swe:setup"},
	} {
		homepageSessions(t)
		body, _ := json.Marshal(map[string]string{"repo": c.repo, "assistant": c.agent, "trigger": "/"})
		w := homepageReq("POST", "/api/homepage/assistant/complete", string(body))
		var got autocompleteResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || strings.Join(itemVs(got.Results), ",") != c.want {
			t.Errorf("%s %s = %d %s, want %s", c.repo, c.agent, w.Code, w.Body, c.want)
		}
		if len(allSessions()) != 0 {
			t.Error("listing commands started a session")
		}

		sess := assistantSession("s1", "Work")
		sess.WorkDir, sess.Assistant = c.repo, c.agent
		homepageSessions(t, sess)
		registerTestSessionKey(t, "s1", testAPIKey)
		r := httptest.NewRequest("POST", "/api/autocomplete/s1?key="+testAPIKey, strings.NewReader(`{"query":""}`))
		inSession := httptest.NewRecorder()
		handleAutocompleteAPI(inSession, r)
		if inSession.Body.String() != w.Body.String() {
			t.Errorf("%s %s: a session lists %s, the homepage %s", c.repo, c.agent, inSession.Body, w.Body)
		}
	}
	if w := homepageReq("POST", "/api/homepage/assistant/complete", `{"repo":"/etc","assistant":"claude","trigger":"@"}`); w.Code != 400 {
		t.Errorf("a folder that is not offered = %d", w.Code)
	}
}
