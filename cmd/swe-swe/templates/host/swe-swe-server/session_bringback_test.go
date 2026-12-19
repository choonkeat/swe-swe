package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Phase 3 "Bring back": the side session's agent calls the swe-swe MCP tool
// bring_back(summary). swe-swe collects what the card needs from the side
// chat and posts it into the ORIGIN chat's agent-chat (orchestrator
// post_card). The card is for the user; the origin's agent is not woken.

const sideFirstMessage = "Side question about another conversation.\n" +
	"Original chat log: agent-chats/2026-12/17-01-main.md (read it if you need more context)\n" +
	"Quote:\n> - **Retry** the request\n> - Show an error\n" +
	"Question: why backoff?"

type bringBackFixture struct {
	parent, child *Session
	cards         []map[string]any
	parentCalls   []string
	childCalls    []string
	postCardReply string
	reopenErr     error
}

func newBringBackFixture(t *testing.T) *bringBackFixture {
	t.Helper()
	orig := recordingsDir
	recordingsDir = t.TempDir()
	t.Cleanup(func() { recordingsDir = orig })

	work := t.TempDir()
	f := &bringBackFixture{postCardReply: `{"status":"card posted"}`}
	f.parent = &Session{UUID: "parent-uuid", Name: "main chat", AgentChatPort: 4100, Assistant: "claude"}
	f.child = &Session{
		UUID: "child-uuid", OriginUUID: "parent-uuid", AgentChatPort: 4200, Assistant: "claude",
		WorkDir: work, RecordingPrefix: "session-child-rec",
		Metadata: &RecordingMetadata{UUID: "child-rec", OriginUUID: "parent-uuid"},
	}
	swapSessions(t, map[string]*Session{"parent-uuid": f.parent, "child-uuid": f.child})

	history, _ := json.Marshal([]map[string]any{
		{"type": "userMessage", "seq": 1, "id": "u1", "text": sideFirstMessage},
		{"type": "userMessagesConsumed", "seq": 2, "ids": []string{"u1"}},
		{"type": "agentMessage", "seq": 3, "text": "Backoff spreads retries out."},
		{"type": "userMessage", "seq": 4, "id": "u2", "text": "Bring back: write a short summary"},
		{"type": "agentMessage", "seq": 5, "text": ""}, // empty bubbles are not messages
		{"type": "agentMessage", "seq": 6, "text": "Writing the summary."},
	})
	swapOrchestrator(t, func(port int, tool string, args any) (string, error) {
		switch port {
		case 4200:
			f.childCalls = append(f.childCalls, tool)
			switch tool {
			case "chatlog_reopen":
				return "chat log is not frozen; nothing to reopen", f.reopenErr
			case "chatlog_status":
				return `{"enabled":true,"exists":true,"path":"` + filepath.Join(work, "agent-chats/2026-12/17-02-why-backoff.md") + `"}`, nil
			case "get_chat_history":
				return string(history), nil
			}
		case 4100:
			f.parentCalls = append(f.parentCalls, tool)
			if tool == "post_card" {
				data, _ := json.Marshal(args)
				var m map[string]any
				json.Unmarshal(data, &m)
				f.cards = append(f.cards, m)
				return f.postCardReply, nil
			}
		}
		t.Errorf("unexpected orchestrator call port=%d tool=%s", port, tool)
		return "", nil
	})
	return f
}

func TestBringBackPostsCardToOrigin(t *testing.T) {
	f := newBringBackFixture(t)
	out, err := bringBackTool("child-uuid", "  Backoff avoids hammering.\nFixed delay is fine once.  ")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "main chat") {
		t.Errorf("result should name the original chat: %q", out)
	}
	if len(f.cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(f.cards))
	}
	c := f.cards[0]
	want := map[string]any{
		"kind":          "bringBack",
		"child_session": "child-uuid",
		"child_url":     "/session/child-uuid?assistant=claude&session=chat",
		"log_path":      "agent-chats/2026-12/17-02-why-backoff.md",
		"quote":         "> - **Retry** the request\n> - Show an error",
		"message_count": float64(4),
		"summary":       "Backoff avoids hammering.\nFixed delay is fine once.",
	}
	for k, v := range want {
		if c[k] != v {
			t.Errorf("card[%s] = %#v, want %#v", k, c[k], v)
		}
	}
	// For the user only: nothing else is asked of the origin (no wake-up).
	if len(f.parentCalls) != 1 {
		t.Errorf("origin calls = %v, want only post_card", f.parentCalls)
	}
	// Recorded, for Phase 4's Discard warning.
	if f.child.Metadata.BroughtBackAt == nil {
		t.Fatal("child not marked as brought back")
	}
	// Phase 4: a side log frozen by an earlier commit of the original chat
	// is re-opened first, so this bring back's messages reach it; and the
	// log's absolute path is recorded for close_side_logs after the side
	// session ends.
	if len(f.childCalls) == 0 || f.childCalls[0] != "chatlog_reopen" {
		t.Errorf("child calls = %v, want chatlog_reopen first", f.childCalls)
	}
	if want := filepath.Join(f.child.WorkDir, "agent-chats/2026-12/17-02-why-backoff.md"); f.child.Metadata.BroughtBackLog != want {
		t.Errorf("brought_back_log = %q, want %q", f.child.Metadata.BroughtBackLog, want)
	}
	data, err := os.ReadFile(filepath.Join(recordingsDir, "session-child-rec.metadata.json"))
	if err != nil || !strings.Contains(string(data), `"brought_back_at"`) {
		t.Errorf("brought_back_at not persisted (err=%v): %s", err, data)
	}
}

func TestBringBackQuoteFallsBackToFirstMessage(t *testing.T) {
	if got := asideQuoteOf("just a plain first message"); got != "just a plain first message" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("x", 600)
	if got := asideQuoteOf(long); len(got) > 403 || !strings.HasSuffix(got, "...") {
		t.Errorf("long first message not shortened: %d chars", len(got))
	}
	if got := asideQuoteOf(sideFirstMessage); got != "> - **Retry** the request\n> - Show an error" {
		t.Errorf("quote = %q", got)
	}
}

func TestBringBackErrors(t *testing.T) {
	f := newBringBackFixture(t)
	if _, err := bringBackTool("child-uuid", "  "); err == nil {
		t.Error("blank summary: want error")
	}
	if _, err := bringBackTool("", "s"); err == nil {
		t.Error("unknown caller: want error")
	}
	if _, err := bringBackTool("parent-uuid", "s"); err == nil || !strings.Contains(err.Error(), "show the summary to the user") {
		t.Errorf("not a side session: want a hand-it-to-the-user error, got %v", err)
	}
	// The origin chat has ended.
	sessionsMu.Lock()
	delete(sessions, "parent-uuid")
	sessionsMu.Unlock()
	if _, err := bringBackTool("child-uuid", "s"); err == nil || !strings.Contains(err.Error(), "show the summary to the user") {
		t.Errorf("origin gone: want a hand-it-to-the-user error, got %v", err)
	}
	if len(f.cards) != 0 || f.child.Metadata.BroughtBackAt != nil {
		t.Errorf("failed bring backs must post nothing and mark nothing")
	}
}

// An agent-chat that rejects the card (tool error text) is a failure, and the
// side session is not marked as brought back.
func TestBringBackPostCardRejected(t *testing.T) {
	f := newBringBackFixture(t)
	f.postCardReply = "error: summary is required"
	if _, err := bringBackTool("child-uuid", "s"); err == nil || !strings.Contains(err.Error(), "summary is required") {
		t.Errorf("want the agent-chat error surfaced, got %v", err)
	}
	if f.child.Metadata.BroughtBackAt != nil {
		t.Error("must not mark a side session whose card was rejected")
	}
}

// An agent-chat without chatlog_reopen (released before phase 4) must not
// stop a bring back: the card still goes.
func TestBringBackWithoutReopenSupport(t *testing.T) {
	f := newBringBackFixture(t)
	f.reopenErr = errors.New(`RPC error: unknown tool "chatlog_reopen"`)
	if _, err := bringBackTool("child-uuid", "s"); err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(f.cards) != 1 {
		t.Errorf("cards = %d, want 1", len(f.cards))
	}
}
