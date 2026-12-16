package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// Side conversations (tasks/2026-12-17-ask-aside-side-conversations.md).
//
// P1 "start with a first message": create a live chat session and deliver its
// first chat message, waking the agent. Callers: POST /api/session/{uuid}/aside
// (Ask aside) and MCP create_session's first_message (assistant-mode).
// P2 "origin link": the new session records OriginUUID = the chat it came from.

// spawnSession eagerly creates a live session and starts its PTY reader.
// A variable so tests can drive startSessionWithFirstMessage without an agent.
var spawnSession = func(p SessionParams) (*Session, error) {
	sess, _, err := getOrCreateSession(p, true)
	if err != nil {
		return nil, err
	}
	sess.startPTYReader()
	return sess, nil
}

// firstMessageResult is what P1 reports back. Delivered=false with Error set
// is the fallback: the session exists and can be opened, but its agent-chat
// never started listening, so the message is not in its chat.
type firstMessageResult struct {
	UUID      string `json:"uuid"`
	URL       string `json:"url"`
	Delivered bool   `json:"delivered"`
	Error     string `json:"error,omitempty"`
}

// sessionChatURL is the page URL of a live chat session. The session already
// exists, so assistant + session=chat is all the page needs (same shape the
// fork redirect uses).
func sessionChatURL(sess *Session) string {
	q := url.Values{}
	q.Set("assistant", sess.Assistant)
	q.Set("session", "chat")
	return "/session/" + sess.UUID + "?" + q.Encode()
}

// startSessionWithFirstMessage is P1. It creates the session, waits (inside
// pushChatMessage, retrying only "nothing listening yet") for its agent-chat,
// pushes text as an ordinary user message, and wakes the idle agent.
//
// The text is NOT stamped with a sender session: it is the user's own words
// (a quoted selection + question, or a request routed by the assistant), and a
// stamp would invite the new agent to reply to that session instead of the
// user. A spawn failure is an error; a delivery failure is not -- the session
// is up and the caller gets the URL plus Delivered=false.
func startSessionWithFirstMessage(p SessionParams, text string) (*Session, firstMessageResult, error) {
	sess, err := spawnSession(p)
	if err != nil {
		return nil, firstMessageResult{}, err
	}
	res := firstMessageResult{UUID: sess.UUID, URL: sessionChatURL(sess)}
	if sess.AgentChatPort == 0 {
		res.Error = "session has no agent chat"
		log.Printf("Session %s: first message not delivered: %s", sess.UUID, res.Error)
		return sess, res, nil
	}
	if _, err := pushChatMessage(sess.AgentChatPort, map[string]string{"text": text}); err != nil {
		res.Error = err.Error()
		log.Printf("Session %s: first message not delivered: %v", sess.UUID, err)
		return sess, res, nil
	}
	res.Delivered = true
	log.Printf("Session %s: first message delivered (origin %q)", sess.UUID, p.OriginUUID)
	// Even with a browser attached: the page only types its nudge for a
	// message typed IN the page, never for one the server pushed.
	wakeAgentForPushedChat(sess, true)
	return sess, res, nil
}

// buildAsideParams derives a side session from its parent: same assistant,
// working directory (hence same repo and branch), extra args and theme; git
// creds inherited; OriginUUID = parent. Never ParentUUID, which would make it a
// terminal child sharing the parent's ports.
func buildAsideParams(parent *Session, childUUID, name string) SessionParams {
	parent.mu.RLock()
	defer parent.mu.RUnlock()
	return SessionParams{
		UUID:             childUUID,
		Assistant:        parent.Assistant,
		Name:             name,
		WorkDir:          parent.WorkDir,
		SessionMode:      "chat",
		ExtraArgs:        parent.ExtraArgs,
		Theme:            parent.Theme,
		InheritCredsFrom: parent.UUID,
		OriginUUID:       parent.UUID,
	}
}

// asideMaxBytes caps the form body: a quote plus a question, not a file.
const asideMaxBytes = 256 << 10

// handleSessionAsideAPI handles POST /api/session/{parent-uuid}/aside with form
// fields text (required, the full first message) and name (optional). It
// blocks until the first message is delivered or delivery gives up, then
// answers {uuid, url, delivered, error?}. Owner-only, like /api/session/new.
func handleSessionAsideAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if requestCookieScope(r) != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	parentUUID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/aside")
	sessionsMu.RLock()
	parent, ok := sessions[parentUUID]
	sessionsMu.RUnlock()
	if parentUUID == "" || !ok || parent.isEnding() {
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, asideMaxBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	text := r.FormValue("text")
	if strings.TrimSpace(text) == "" {
		http.Error(w, "missing text", http.StatusBadRequest)
		return
	}
	p := buildAsideParams(parent, uuid.New().String(), r.FormValue("name"))
	_, res, err := startSessionWithFirstMessage(p, text)
	if err != nil {
		log.Printf("Session %s: aside session failed: %v", parentUUID, err)
		http.Error(w, fmt.Sprintf("failed to create session: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}
