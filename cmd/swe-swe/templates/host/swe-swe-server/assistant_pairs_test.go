package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain keeps every test's saved files out of the real home directory: the
// homepage and End both touch the working-pairs file.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "swe-home-")
	if err != nil {
		panic(err)
	}
	sweHomeDir = home
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// workingPairs replaces the saved list for one test.
func workingPairs(t *testing.T, pairs ...assistantPair) {
	t.Helper()
	origStore, origHome := assistantPairs, sweHomeDir
	sweHomeDir = t.TempDir()
	assistantPairs = &assistantPairStore{loaded: true, pairs: pairs, read: map[string]int64{}}
	t.Cleanup(func() { assistantPairs, sweHomeDir = origStore, origHome })
}

// restarted forgets what is in memory, as a server restart does.
func restarted() { assistantPairs = &assistantPairStore{} }

func pairKeys(pairs []assistantPair) string {
	var keys []string
	for _, p := range pairs {
		keys = append(keys, p.Repo+"|"+p.Agent)
	}
	return strings.Join(keys, " ")
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(line)
}

func tempRecordings(t *testing.T) {
	t.Helper()
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })
}

func TestPairNeedsAReplyInAMainWorkspace(t *testing.T) {
	workspace, repo := homepageRepos(t)
	tempRecordings(t)
	workingPairs(t)
	onlyAssistants(t, "claude", "codex")
	logs := t.TempDir()
	chat := func(id, dir, agent string) *Session {
		return &Session{UUID: id, WorkDir: dir, Assistant: agent, SessionMode: "chat", AgentChatPort: 1, ChatLogPath: filepath.Join(logs, id)}
	}
	worktree := filepath.Join(filepath.Dir(repo), "worktrees", "x")
	homepageSessions(t, chat("main", workspace, "claude"), chat("tree", worktree, "claude"), chat("other", repo, "codex"))

	appendLine(t, filepath.Join(logs, "tree"), `{"type":"agentMessage","text":"hi"}`+"\n")
	appendLine(t, filepath.Join(logs, "main"), `{"type":"userMessage","text":"hi"}`+"\n"+`{"type":"agentProgress","text":"looking"}`+"\n"+`{"type":"agentMess`)
	if got := assistantPairs.usable(); len(got) != 0 {
		t.Fatalf("pairs = %+v, want none before a reply", got)
	}
	appendLine(t, filepath.Join(logs, "main"), `age","text":"done"}`+"\n")
	if got := pairKeys(assistantPairs.usable()); got != workspace+"|claude" {
		t.Fatalf("pairs = %q", got)
	}
	os.Chtimes(filepath.Join(logs, "main"), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	appendLine(t, filepath.Join(logs, "other"), `{"type":"verbalReply","text":"hi"}`+"\n")
	want := repo + "|codex " + workspace + "|claude"
	assistantPairs.noteLive()
	assistantPairs.mu.Lock()
	for i := range assistantPairs.pairs {
		if assistantPairs.pairs[i].Agent == "claude" {
			assistantPairs.pairs[i].LastReply = time.Now().Add(-time.Hour)
		}
	}
	assistantPairs.save()
	assistantPairs.mu.Unlock()

	// Saved: the sessions and their recordings may be long gone.
	homepageSessions(t)
	restarted()
	if got := pairKeys(assistantPairs.usable()); got != want {
		t.Errorf("after a restart = %q, want %q", got, want)
	}
	onlyAssistants(t, "claude")
	if got := pairKeys(assistantPairs.usable()); got != workspace+"|claude" {
		t.Errorf("with codex gone = %q", got)
	}
	onlyAssistants(t, "claude", "codex")
	os.RemoveAll(repo)
	if got := pairKeys(assistantPairs.usable()); got != workspace+"|claude" {
		t.Errorf("with the repo gone = %q", got)
	}
}

func TestPairsStartFromRecordings(t *testing.T) {
	workspace, repo := homepageRepos(t)
	tempRecordings(t)
	workingPairs(t)
	homepageSessions(t)
	onlyAssistants(t, "claude", "codex", "pi")
	rec := func(n int, dir, agent, event string) {
		id := strings.Repeat(string(rune('a'+n)), 8) + "-0000-4000-8000-000000000000"
		meta, _ := json.Marshal(RecordingMetadata{UUID: id, AgentBinary: agent, SessionMode: "chat", WorkDir: dir,
			StartedAt: time.Now().Add(-time.Duration(n) * time.Hour)})
		os.WriteFile(filepath.Join(recordingsDir, "session-"+id+".metadata.json"), meta, 0o644)
		appendLine(t, filepath.Join(recordingsDir, "session-"+id+"-"+id+".events.jsonl"), event+"\n")
	}
	rec(0, "", "pi", `{"type":"agentMessage"}`) // no folder recorded: the default workspace
	rec(1, repo, "claude", `{"type":"agentMessage"}`)
	rec(2, workspace, "codex", `{"type":"userMessage"}`)
	rec(3, "/worktrees/x", "claude", `{"type":"agentMessage"}`)
	for _, content := range []string{"", "not json"} {
		restarted()
		if content != "" {
			os.WriteFile(assistantPairsPath(), []byte(content), 0o644)
		}
		if got, want := pairKeys(assistantPairs.usable()), workspace+"|pi "+repo+"|claude"; got != want {
			t.Errorf("file %q: pairs = %q, want %q", content, got, want)
		}
	}
	// From then on the saved list counts, not the recordings.
	os.RemoveAll(recordingsDir)
	restarted()
	if got := assistantPairs.usable(); len(got) != 2 {
		t.Errorf("after the recordings expired = %+v", got)
	}
}

func TestPairsAPI(t *testing.T) {
	workspace, repo := homepageRepos(t)
	homepageSessions(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"}, assistantPair{Repo: repo, Agent: "claude", LastReply: time.Now()})
	var got struct{ Pairs []pairChoice }
	json.Unmarshal(homepageReq("GET", "/api/homepage/assistant/pairs", "").Body.Bytes(), &got)
	if len(got.Pairs) != 2 || got.Pairs[0].Repo != repo || got.Pairs[0].Branch != "main" || got.Pairs[0].AgentName != "claude" || got.Pairs[1].DirName == "" {
		t.Errorf("= %+v", got.Pairs)
	}
}

// preparing wires fake spawn, teardown and agent-chat. Teardowns are reported
// on the channel.
type preparing struct {
	mu      sync.Mutex
	spawned []SessionParams
	texts   []string
	fail    bool
	ended   chan string
}

func newPreparing(t *testing.T) *preparing {
	t.Helper()
	f := &preparing{ended: make(chan string, 10)}
	tempRecordings(t)
	stubChatPush(t, nil)
	origEnd, origDelay, origWait := endSessionTeardown, preparedCleanupDelay, preparedMaxWait
	preparedCleanupDelay = 0
	t.Cleanup(func() { endSessionTeardown, preparedCleanupDelay, preparedMaxWait = origEnd, origDelay, origWait })
	endSessionTeardown = func(id string) error {
		sessionsMu.Lock()
		delete(sessions, id)
		sessionsMu.Unlock()
		f.ended <- id
		return nil
	}
	orchestratorCall = func(_ int, tool string, args any) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if tool == "send_chat_message" {
			if f.fail {
				return "", errors.New("no answer")
			}
			switch m := args.(type) {
			case map[string]string:
				f.texts = append(f.texts, m["text"])
			case map[string]any:
				f.texts = append(f.texts, m["text"].(string))
			}
		}
		return `{"waiting":true}`, nil
	}
	swapSpawnSession(t, func(p SessionParams) (*Session, error) {
		f.spawned = append(f.spawned, p)
		s := assistantSession(p.UUID, p.Name)
		s.Assistant, s.WorkDir, s.HomepageAssistant = p.Assistant, p.WorkDir, p.HomepageAssistant
		sessionsMu.Lock()
		sessions[p.UUID] = s
		sessionsMu.Unlock()
		return s, nil
	})
	return f
}

func (f *preparing) waitEnded(t *testing.T) string {
	t.Helper()
	select {
	case id := <-f.ended:
		return id
	case <-time.After(5 * time.Second):
		t.Fatal("no session was closed")
		return ""
	}
}

func getAssistant(t *testing.T) (a homepageAssistant) {
	t.Helper()
	json.Unmarshal(homepageReq("GET", "/api/homepage/assistant", "").Body.Bytes(), &a)
	return a
}

func TestPreparedSessionGetsTheFirstMessage(t *testing.T) {
	workspace, _ := homepageRepos(t)
	homepageSessions(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"})
	f := newPreparing(t)
	pair := `"repo":"` + workspace + `","assistant":"claude"`

	for i := 0; i < 2; i++ { // the second letter, or a second tab
		if w := homepageReq("POST", "/api/homepage/assistant/prepare", "{"+pair+"}"); w.Code != 204 {
			t.Fatalf("prepare = %d %s", w.Code, w.Body)
		}
	}
	if len(f.spawned) != 1 || f.spawned[0].WorkDir != workspace || !f.spawned[0].HomepageAssistant {
		t.Fatalf("spawned %+v", f.spawned)
	}
	id := f.spawned[0].UUID
	if a := getAssistant(t); a.UUID != "" || !a.Prepared || a.Repo != workspace || a.Agent != "claude" || !a.Available {
		t.Errorf("prepared shows as %+v", a)
	}
	if !hiddenFromSessionList()[id] {
		t.Error("a quietly started session is a card")
	}
	f.fail = true
	if w := homepageReq("POST", "/api/homepage/assistant", `{"text":"hi",`+pair+`}`); w.Code != 502 {
		t.Errorf("undelivered = %d", w.Code)
	}
	f.fail = false
	for _, text := range []string{"hi", "more"} {
		if w := homepageReq("POST", "/api/homepage/assistant", `{"text":"`+text+`",`+pair+`}`); w.Code != 200 {
			t.Fatalf("send = %d %s", w.Code, w.Body)
		}
	}
	if len(f.spawned) != 1 || strings.Join(f.texts, "|") != "/swe-swe:assistant-mode hi|more" {
		t.Errorf("spawned %d, texts %q", len(f.spawned), f.texts)
	}
	if a := getAssistant(t); a.UUID != id || a.Prepared {
		t.Errorf("running shows as %+v", a)
	}
}

func TestPreparedSessionIsClosedUnused(t *testing.T) {
	workspace, repo := homepageRepos(t)
	homepageSessions(t)
	onlyAssistants(t, "claude")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"}, assistantPair{Repo: repo, Agent: "claude"})
	f := newPreparing(t)
	prepare := func(dir string) {
		if w := homepageReq("POST", "/api/homepage/assistant/prepare", `{"repo":"`+dir+`"}`); w.Code != 204 {
			t.Fatalf("prepare = %d %s", w.Code, w.Body)
		}
	}
	prepare(workspace)
	preparedMaxWait = 20 * time.Millisecond
	prepare(repo) // another choice: the first is closed, at once
	if id := f.waitEnded(t); id != f.spawned[0].UUID {
		t.Errorf("closed %s first", id)
	}
	if id := f.waitEnded(t); id != f.spawned[1].UUID { // nothing sent in time
		t.Errorf("closed %s second", id)
	}
	if a := getAssistant(t); a.Prepared || a.UUID != "" {
		t.Errorf("still shows %+v", a)
	}

	// One that was sent something is never closed by the clock.
	preparedMaxWait = 50 * time.Millisecond
	homepageReq("POST", "/api/homepage/assistant", `{"text":"hi"}`)
	time.Sleep(150 * time.Millisecond)
	if a := getAssistant(t); a.UUID == "" {
		t.Error("the assistant in use was closed")
	}
}

// The browser picks from the server's list; it never names a folder or an
// agent of its own.
func TestOnlyWorkingPairsStart(t *testing.T) {
	workspace, repo := homepageRepos(t)
	homepageSessions(t)
	onlyAssistants(t, "claude", "codex")
	workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"})
	f := newPreparing(t)
	for _, c := range [][2]string{{"/", ""}, {"/etc", "claude"}, {repo, "claude"}, {workspace, "codex"}, {workspace + "/", "claude"}, {"", "shell"}} {
		body, _ := json.Marshal(map[string]string{"text": "hi", "repo": c[0], "assistant": c[1]})
		for _, path := range []string{"/api/homepage/assistant", "/api/homepage/assistant/prepare"} {
			if w := homepageReq("POST", path, string(body)); w.Code != 400 {
				t.Errorf("%s %v = %d, want 400", path, c, w.Code)
			}
		}
	}
	if len(f.spawned) != 0 {
		t.Errorf("started %+v", f.spawned)
	}
}

func TestEndedAssistantIsRetired(t *testing.T) {
	for _, how := range []string{"commit", ""} {
		workspace, _ := homepageRepos(t)
		onlyAssistants(t, "claude")
		workingPairs(t, assistantPair{Repo: workspace, Agent: "claude"})
		newPreparing(t)
		release := make(chan bool)
		endSessionTeardown = func(string) error { <-release; return nil }
		old := assistantSession("old", "Assistant a/b@main")
		old.HomepageAssistant = true
		homepageSessions(t, old)
		if !hiddenFromSessionList()["old"] {
			t.Fatal("the assistant is a card")
		}
		w := httptest.NewRecorder()
		handleSessionEndAPI(w, httptest.NewRequest("POST", "/api/session/old/end?chatlog="+how, nil))
		if w.Code != 202 {
			t.Fatalf("end %q = %d %s", how, w.Code, w.Body)
		}
		if findAssistantSession() != nil || hiddenFromSessionList()["old"] {
			t.Errorf("end %q: still the assistant", how)
		}
		// assistant-mode's setup looks for names starting with "Assistant".
		renameSession(old, "Assistant a/b@main")
		if old.Name != "Retired Assistant a/b@main" {
			t.Errorf("end %q: name = %q", how, old.Name)
		}
		homepageReq("POST", "/api/homepage/assistant", `{"text":"hi"}`)
		if s := findAssistantSession(); s == nil || s.UUID == "old" {
			t.Errorf("end %q: no new assistant beside the retired one", how)
		}
		close(release)
	}
}

// Without a working pair there is no Assistant box to find it in.
func TestAssistantStaysACardWithoutABox(t *testing.T) {
	homepageRepos(t)
	onlyAssistants(t, "claude")
	workingPairs(t)
	homepageSessions(t, assistantSession("a1", "Assistant"))
	if hiddenFromSessionList()["a1"] {
		t.Error("hidden with nowhere to show it")
	}
}
