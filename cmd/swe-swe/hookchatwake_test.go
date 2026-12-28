package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// runChatWake runs the shipped helper below processes named as in a real
// session (the script finds its Claude by walking up process names) against a
// server that gives the answers in turn, repeating the last.
func runChatWake(t *testing.T, event string, claudes int, answers []int, env ...string) (code int, stderr string, polls []url.Values) {
	t.Helper()
	for _, tool := range []string{"curl", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed; the helper no-ops without it", tool)
		}
	}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/api/session/sess-1/chat-wake" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		n := len(polls)
		if n >= len(answers) {
			n = len(answers) - 1
		}
		polls = append(polls, r.URL.Query())
		w.WriteHeader(answers[n])
	}))
	defer srv.Close()

	dir := t.TempDir()
	sh, err := os.ReadFile("/bin/sh")
	if err != nil {
		t.Skipf("cannot read /bin/sh: %v", err)
	}
	for _, name := range []string{"claude", "swe-swe-server"} {
		if err := os.WriteFile(filepath.Join(dir, name), sh, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs(filepath.Join("hook-scripts", "swe-swe-chat-wake.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// "; exit $?" keeps each shell alive as a parent instead of exec'ing.
	line := script + "; exit $?"
	for i := 0; i < claudes; i++ {
		line = fmt.Sprintf("%s/claude -c '%s'; exit $?", dir, strings.ReplaceAll(line, "'", `'\''`))
	}
	cmd := exec.Command(filepath.Join(dir, "swe-swe-server"), "-c", line)
	cmd.Stdin = strings.NewReader(`{"session_id":"x","hook_event_name":"` + event + `"}`)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	cmd.Env = append(filterEnv(os.Environ(), "SWE_MCP_DIR", "AGENT_CHAT_DISABLE", "SWE_LOCKED_PID", "CLAUDE_PID"),
		"AGENT_CHAT_PORT=4000", "SESSION_UUID=sess-1", "MCP_AUTH_KEY=k", "SWE_SERVER_PORT="+port,
		"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/x.sock")
	cmd.Env = append(cmd.Env, env...)
	var errOut strings.Builder
	cmd.Stderr = &errOut
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running helper: %v", err)
	}
	return code, errOut.String(), polls
}

func TestChatWakeHookWakesOnlyWhenTold(t *testing.T) {
	code, stderr, polls := runChatWake(t, "Stop", 1, []int{204, 204, 200})
	if code != 2 || !strings.Contains(stderr, "check_messages") {
		t.Fatalf("code = %d, stderr = %q; want 2 and the check_messages notice", code, stderr)
	}
	if len(polls) != 3 {
		t.Fatalf("polls = %d, want 3", len(polls))
	}
	for i, q := range polls {
		if q.Get("key") != "k" || q.Get("id") == "" || q.Get("id") != polls[0].Get("id") {
			t.Errorf("poll %d: %v", i, q)
		}
		if (q.Get("new") == "1") != (i == 0) {
			t.Errorf("poll %d: new=%q, only the first poll is new", i, q.Get("new"))
		}
	}
}

func TestChatWakeHookIsASpareAfterAToolCall(t *testing.T) {
	for event, want := range map[string]string{"PostToolUse": "1", "Stop": "", "SessionStart": ""} {
		_, _, polls := runChatWake(t, event, 1, []int{200})
		if len(polls) != 1 || polls[0].Get("new") != "1" || polls[0].Get("spare") != want {
			t.Errorf("%s: polls %v, want spare=%q", event, polls, want)
		}
	}
}

func TestChatWakeHookLeavesQuietly(t *testing.T) {
	for _, status := range []int{401, 404, 409} {
		if code, stderr, polls := runChatWake(t, "Stop", 1, []int{status}); code != 0 || stderr != "" || len(polls) != 1 {
			t.Errorf("status %d: code %d, stderr %q, %d polls; want a silent exit 0 after 1", status, code, stderr, len(polls))
		}
	}
}

// Sessions it must stay out of: no poll at all, so the server keeps typing.
func TestChatWakeHookExemptions(t *testing.T) {
	tests := []struct {
		name    string
		claudes int
		env     string
	}{
		{"terminal session", 1, "AGENT_CHAT_DISABLE=1"},
		{"no chat", 1, "AGENT_CHAT_PORT="},
		{"not a swe-swe session", 1, "SESSION_UUID="},
		{"Claude too old for asyncRewake", 1, "CLAUDE_CODE_MESSAGING_SOCKET="},
		{"a second Claude started by the agent", 2, "X=1"},
		{"no Claude at all", 0, "X=1"},
	}
	for _, tt := range tests {
		if code, _, polls := runChatWake(t, "Stop", tt.claudes, []int{200}, tt.env); code != 0 || len(polls) != 0 {
			t.Errorf("%s: code %d after %d polls, want 0 after none", tt.name, code, len(polls))
		}
	}
}

// A locked session cannot list processes (session_lock.go), so no Claude is
// visible to the helper there and it goes by the two pids instead.
func TestChatWakeHookInALockedSession(t *testing.T) {
	agent := fmt.Sprintf("SWE_LOCKED_PID=%d", os.Getpid())
	if code, _, polls := runChatWake(t, "Stop", 0, []int{200}, agent, fmt.Sprintf("CLAUDE_PID=%d", os.Getpid())); code != 2 || len(polls) != 1 {
		t.Errorf("the session's agent: code %d after %d polls, want 2 after 1", code, len(polls))
	}
	if code, _, polls := runChatWake(t, "Stop", 0, []int{200}, agent, "CLAUDE_PID=1"); code != 0 || len(polls) != 0 {
		t.Errorf("a second Claude: code %d after %d polls, want 0 after none", code, len(polls))
	}
}

// Container and dockerless wire the helper separately; they must agree.
func TestChatWakeWiringMatchesEntrypoint(t *testing.T) {
	src, err := assets.ReadFile("templates/host/entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(src), "<< 'SETTINGSEOF'\n")
	fragment, _, ok := strings.Cut(rest, "SETTINGSEOF")
	if !ok {
		t.Fatal("no settings fragment in entrypoint.sh")
	}
	var container map[string]map[string][]any
	if err := json.Unmarshal([]byte(fragment), &container); err != nil {
		t.Fatalf("entrypoint settings: %v", err)
	}

	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	for i := 0; i < 2; i++ { // a second run must not duplicate
		if err := writeDockerlessHooksTo(settings, dir); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	b = []byte(strings.ReplaceAll(string(b), filepath.Join(dir, "hooks"), "/home/app/.claude/hooks"))
	var host map[string]map[string][]any
	if err := json.Unmarshal(b, &host); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"SessionStart", "PostToolUse", "Stop"} {
		c, _ := json.Marshal(container["hooks"][event])
		h, _ := json.Marshal(host["hooks"][event])
		if string(c) != string(h) {
			t.Errorf("%s differs\ncontainer: %s\nhost:      %s", event, c, h)
		}
		if n := strings.Count(string(h), "swe-swe-chat-wake.sh"); n != 1 {
			t.Errorf("%s runs the helper %d times, want 1", event, n)
		}
	}
	if _, err := removeSweSweClaudeSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("swe-swe's own hooks were not all removed (stat err %v)", err)
	}
}
