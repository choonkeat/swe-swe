package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestBringBackAgainstRealAgentChat drives the swe-swe -> agent-chat hop with
// real agent-chat binaries: a side chat (with a chat-log export) and its
// origin chat. Skipped unless AGENT_CHAT_BIN points at an agent-chat build
// that has the post_card orchestrator tool (0.23+), e.g.
//
//	AGENT_CHAT_BIN=/repos/agent-chat/workspace/npm-platforms/linux-x64/bin/agent-chat
func TestBringBackAgainstRealAgentChat(t *testing.T) {
	bin := os.Getenv("AGENT_CHAT_BIN")
	if bin == "" {
		t.Skip("AGENT_CHAT_BIN not set")
	}
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })

	childDir := t.TempDir()
	parentPort := startRealAgentChat(t, bin, t.TempDir(), "")
	childPort := startRealAgentChat(t, bin, childDir, "agent-chats")

	parent := &Session{UUID: "parent-int", Name: "origin chat", AgentChatPort: parentPort, Assistant: "claude"}
	child := &Session{
		UUID: "child-int", OriginUUID: "parent-int", AgentChatPort: childPort, Assistant: "claude",
		WorkDir: childDir, RecordingPrefix: "session-child-int",
		Metadata: &RecordingMetadata{UUID: "child-int"},
	}
	swapSessions(t, map[string]*Session{"parent-int": parent, "child-int": child})

	if _, err := pushChatMessage(childPort, map[string]string{"text": sideFirstMessage}); err != nil {
		t.Fatalf("push first message: %v", err)
	}
	out, err := bringBackTool("child-int", "It spreads retries out.")
	if err != nil {
		t.Fatalf("bring_back: %v", err)
	}
	t.Logf("bring_back: %s", out)

	hist, err := callAgentChatOrchestrator(parentPort, "get_chat_history", map[string]int64{"cursor": 0})
	if err != nil {
		t.Fatal(err)
	}
	var events []struct {
		Type string         `json:"type"`
		Card map[string]any `json:"card"`
	}
	if err := json.Unmarshal([]byte(hist), &events); err != nil {
		t.Fatalf("history: %v (%s)", err, hist)
	}
	var card map[string]any
	for _, e := range events {
		if e.Type == "card" {
			card = e.Card
		}
		if e.Type == "userMessage" {
			t.Errorf("the origin chat got a user message; a card must not reach its agent: %s", hist)
		}
	}
	if card == nil {
		t.Fatalf("no card in the origin chat: %s", hist)
	}
	t.Logf("card: %v", card)
	if card["summary"] != "It spreads retries out." || card["quote"] != "> - **Retry** the request\n> - Show an error" ||
		card["child_url"] != "/session/child-int?assistant=claude&session=chat" || card["message_count"] != float64(1) {
		t.Errorf("card = %v", card)
	}
	if lp, _ := card["log_path"].(string); !strings.HasPrefix(lp, "agent-chats/") || !strings.HasSuffix(lp, ".md") {
		t.Errorf("log_path = %q, want agent-chats/...md relative to the side chat's dir", lp)
	}
}

func startRealAgentChat(t *testing.T, bin, dir, exportDir string) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cmd := exec.Command(bin, "-no-stdio-mcp")
	cmd.Dir = dir
	env := []string{}
	for _, kv := range os.Environ() {
		// SESSION_UUID would name the test's chat log after whatever
		// session runs the test.
		if !strings.HasPrefix(kv, "AGENT_CHAT_") && !strings.HasPrefix(kv, "SESSION_UUID=") {
			env = append(env, kv)
		}
	}
	env = append(env, "AGENT_CHAT_PORT="+strconv.Itoa(port))
	if exportDir != "" {
		env = append(env, "AGENT_CHAT_EXPORT_DIR="+exportDir)
	}
	cmd.Env = env
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start agent-chat: %v", err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		err := cmd.Wait()
		t.Logf("agent-chat pid %d on :%d exited: %v", cmd.Process.Pid, port, err)
	})
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "Agent Chat UI:") {
				close(ready)
				for sc.Scan() {
				}
				return
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatalf("agent-chat on :%d did not start", port)
	}
	return port
}
