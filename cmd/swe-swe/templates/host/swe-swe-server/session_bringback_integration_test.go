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

// TestSideLogsAgainstRealAgentChat: phase 4 with real agent-chat binaries
// (needs the orchestrator chatlog_close / chatlog_reopen tools). Committing
// the original chat freezes the brought-back side log; bringing the side
// chat back again re-opens it with what was said meanwhile.
func TestSideLogsAgainstRealAgentChat(t *testing.T) {
	bin := os.Getenv("AGENT_CHAT_BIN")
	if bin == "" {
		t.Skip("AGENT_CHAT_BIN not set")
	}
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })

	work := t.TempDir()
	parentPort := startRealAgentChat(t, bin, t.TempDir(), "")
	childPort := startRealAgentChat(t, bin, work, "agent-chats")
	parent := &Session{UUID: "parent-int", AgentChatPort: parentPort, Assistant: "claude", WorkDir: work}
	child := &Session{
		UUID: "child-int", Name: "side question", OriginUUID: "parent-int", AgentChatPort: childPort, Assistant: "claude",
		WorkDir: work, RecordingPrefix: "session-child-int",
		Metadata: &RecordingMetadata{UUID: "child-int", OriginUUID: "parent-int"},
	}
	swapSessions(t, map[string]*Session{"parent-int": parent, "child-int": child})

	status := func() chatLogInfo {
		out, err := callAgentChatOrchestrator(childPort, "chatlog_status", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		var info chatLogInfo
		json.Unmarshal([]byte(out), &info)
		return info
	}

	if _, err := pushChatMessage(childPort, map[string]string{"text": sideFirstMessage}); err != nil {
		t.Fatal(err)
	}
	if _, err := bringBackTool("child-int", "First summary."); err != nil {
		t.Fatalf("bring_back: %v", err)
	}

	res, err := closeSideLogs("parent-int")
	if err != nil {
		t.Fatalf("close_side_logs: %v", err)
	}
	t.Logf("close_side_logs: %+v", res)
	info := status()
	if !info.Stopped || !info.Titled || !strings.HasSuffix(info.Path, "-side-question.md") {
		t.Fatalf("side log after close = %+v, want frozen and named after the session", info)
	}
	rel := relativeTo(work, info.Path)
	found := false
	for _, p := range res.Paths {
		found = found || p == rel
	}
	if !found {
		t.Errorf("paths %v missing %s", res.Paths, rel)
	}
	frozen, _ := os.ReadFile(info.Path)

	if _, err := pushChatMessage(childPort, map[string]string{"text": "said after the freeze"}); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(info.Path); string(now) != string(frozen) {
		t.Error("frozen side log changed")
	}

	if _, err := bringBackTool("child-int", "Second summary."); err != nil {
		t.Fatalf("second bring_back: %v", err)
	}
	info = status()
	data, _ := os.ReadFile(info.Path)
	if info.Stopped || !strings.Contains(string(data), "said after the freeze") {
		t.Errorf("side log not re-opened with backfill: stopped=%v\n%s", info.Stopped, data)
	}
	if child.Metadata.BroughtBackLog != info.Path {
		t.Errorf("brought_back_log = %q, want %q", child.Metadata.BroughtBackLog, info.Path)
	}
}
