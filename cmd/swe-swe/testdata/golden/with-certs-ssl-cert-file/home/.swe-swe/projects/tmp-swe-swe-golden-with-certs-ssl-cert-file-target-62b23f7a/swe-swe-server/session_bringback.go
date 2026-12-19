package main

import (
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
)

// Bring back (P3 of tasks/2026-12-17-ask-aside-side-conversations.md).
//
// A side session (OriginUUID set by Ask aside / create_session first_message)
// reports back to the chat it came from. Its agent writes a short summary and
// calls the MCP tool bring_back; this posts a card into the ORIGIN's
// agent-chat (orchestrator post_card). The card is for the user, who edits and
// sends the drafted summary themselves -- so the origin's agent is NOT woken.

// asideQuoteMax caps a quote taken from a first message that has no Quote:
// section (create_session first_message carries a plain request).
const asideQuoteMax = 400

// asideQuoteOf extracts the quoted selection from an Ask aside first message
// (the lines between "Quote:" and "Question:"), or falls back to the first
// message itself, shortened.
func asideQuoteOf(first string) string {
	if i := strings.Index(first, "\nQuote:\n"); i >= 0 {
		rest := first[i+len("\nQuote:\n"):]
		if j := strings.Index(rest, "\nQuestion:"); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimSpace(rest)
	}
	first = strings.TrimSpace(first)
	if len(first) > asideQuoteMax {
		first = first[:asideQuoteMax] + "..."
	}
	return first
}

// sideChatStats reads the side chat's history: the first user message's
// quote and how many non-empty messages (user + agent) it has.
func sideChatStats(sess *Session) (quote string, count int) {
	out, err := orchestratorCall(sess.AgentChatPort, "get_chat_history", map[string]int64{"cursor": 0})
	if err != nil {
		log.Printf("Session %s: bring back: history unavailable: %v", sess.UUID, err)
		return "", 0
	}
	var events []bubbleEvent
	if err := json.Unmarshal([]byte(out), &events); err != nil {
		log.Printf("Session %s: bring back: history unparseable: %v", sess.UUID, err)
		return "", 0
	}
	for _, ev := range events {
		switch ev.Type {
		case "userMessage", "agentMessage", "verbalReply":
			if strings.TrimSpace(ev.Text) == "" {
				continue
			}
			if ev.Type == "userMessage" && quote == "" && count == 0 {
				quote = asideQuoteOf(ev.Text)
			}
			count++
		}
	}
	return quote, count
}

// sideChatLogAbs is the side chat's md log, absolute. It asks chatlog_status
// directly rather than via sessionChatLog, which also walks git history to
// answer "committed?" -- not needed here.
func sideChatLogAbs(sess *Session) string {
	var info chatLogInfo
	if out, err := orchestratorCall(sess.AgentChatPort, "chatlog_status", map[string]any{}); err == nil {
		json.Unmarshal([]byte(out), &info)
	} else {
		log.Printf("Session %s: bring back: chatlog_status unavailable: %v", sess.UUID, err)
	}
	return info.Path
}

// relativeTo returns path relative to dir when it lies inside dir.
func relativeTo(dir, path string) string {
	if path == "" || dir == "" || !filepath.IsAbs(path) {
		return path
	}
	if rel, err := filepath.Rel(dir, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}

// bringBackTool backs the bring_back MCP tool. callerUUID is the side
// session, from its per-session MCP auth key.
func bringBackTool(callerUUID, summary string) (string, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", fmt.Errorf("summary is required")
	}
	sessionsMu.RLock()
	sess := sessions[callerUUID]
	sessionsMu.RUnlock()
	if callerUUID == "" || sess == nil {
		return "", fmt.Errorf("calling session not found")
	}
	if sess.OriginUUID == "" {
		return "", fmt.Errorf("this session was not started from another chat (no origin), so there is nowhere to bring it back to; show the summary to the user instead")
	}
	sessionsMu.RLock()
	origin := sessions[sess.OriginUUID]
	sessionsMu.RUnlock()
	if origin == nil || origin.isEnding() || origin.AgentChatPort == 0 {
		return "", fmt.Errorf("the original chat (%s) has ended or has no agent chat; show the summary to the user instead so they can paste it where they need it", sessionAddress(sess.OriginUUID))
	}

	// A side log frozen by an earlier commit of the original chat is
	// re-opened (backfilled) so it carries this bring back's messages. Older
	// agent-chats lack the tool; the card goes regardless.
	if out, err := orchestratorCall(sess.AgentChatPort, "chatlog_reopen", map[string]any{}); err != nil {
		log.Printf("Session %s: bring back: chatlog_reopen: %v", sess.UUID, err)
	} else if strings.HasPrefix(out, "chat log reopened") {
		log.Printf("Session %s: bring back: %s", sess.UUID, out)
	}

	quote, count := sideChatStats(sess)
	logAbs := sideChatLogAbs(sess)
	card := map[string]any{
		"kind":          "bringBack",
		"child_session": sess.UUID,
		"child_url":     sessionChatURL(sess),
		"log_path":      relativeTo(sess.WorkDir, logAbs),
		"quote":         quote,
		"message_count": count,
		"summary":       summary,
	}
	out, err := orchestratorCall(origin.AgentChatPort, "post_card", card)
	if err == nil && strings.HasPrefix(out, "error:") {
		err = fmt.Errorf("%s", strings.TrimSpace(strings.TrimPrefix(out, "error:")))
	}
	if err != nil {
		return "", fmt.Errorf("could not post the card to the original chat (%v); show the summary to the user instead", err)
	}

	now := time.Now()
	sess.mu.Lock()
	if sess.Metadata != nil {
		sess.Metadata.BroughtBackAt = &now
		if logAbs != "" {
			sess.Metadata.BroughtBackLog = logAbs
		}
	}
	sess.mu.Unlock()
	if err := sess.saveMetadata(); err != nil {
		log.Printf("Session %s: bring back: save metadata: %v", sess.UUID, err)
	}
	log.Printf("Session %s: brought back to %s (%d messages)", sess.UUID, origin.UUID, count)

	name := origin.Name
	if name == "" {
		name = sessionAddress(origin.UUID)
	}
	return fmt.Sprintf("Card posted in the original chat (%s). The user will see your summary there, drafted in their text box to edit and send.", name), nil
}
