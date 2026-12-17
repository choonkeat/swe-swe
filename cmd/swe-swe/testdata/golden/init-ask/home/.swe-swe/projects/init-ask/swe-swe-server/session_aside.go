package main

import (
	"encoding/json"
	"fmt"
	"html/template"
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

// handleSessionAsideAPI handles /api/session/{parent-uuid}/aside.
//
// POST, form fields text (required, the full first message) and name
// (optional): blocks until the first message is delivered or delivery gives
// up, then answers {uuid, url, delivered, error?}.
//
// GET: serves the launch page and nothing else (no side effects). agent-chat's
// Ask aside opens <this path>#text=... in a new tab; the page's script
// (static/modules/aside-launch.js) POSTs the fragment here from the same
// origin and then replaces itself with the new session.
//
// Both are owner-only, like /api/session/new.
func handleSessionAsideAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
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
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := asideLaunchPage.Execute(w, map[string]string{"PostURL": "/api/session/" + parentUUID + "/aside"}); err != nil {
			log.Printf("Session %s: aside launch page: %v", parentUUID, err)
		}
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

// createSessionArgs are the MCP create_session arguments.
type createSessionArgs struct {
	Assistant    string `json:"assistant" jsonschema:"Agent binary name (e.g. claude, gemini)"`
	Name         string `json:"name,omitempty" jsonschema:"Session display name"`
	Branch       string `json:"branch,omitempty" jsonschema:"Git branch to create worktree for"`
	RepoPath     string `json:"repo_path" jsonschema:"required,Repository path for worktree creation"`
	ExtraArgs    string `json:"extra_args,omitempty" jsonschema:"Extra CLI flags appended to the agent command, e.g. --channels server:agent-chat"`
	FirstMessage string `json:"first_message,omitempty" jsonschema:"Optional first chat message for the new session, delivered as the user's own words once its agent-chat is up (waits up to ~60s). Makes your session its origin."`
}

// createSessionTool backs MCP create_session. callerUUID is the calling
// session, from its per-session MCP auth key: without a trusted caller we
// cannot safely inherit credentials, so it is required. With FirstMessage it
// is P1 with the caller as origin; without, it behaves exactly as before.
func createSessionTool(callerUUID string, args createSessionArgs) (string, error) {
	if args.Assistant == "" {
		return "", fmt.Errorf("assistant is required")
	}
	if args.RepoPath == "" {
		return "", fmt.Errorf("repo_path is required")
	}
	if callerUUID == "" {
		return "", fmt.Errorf("unauthenticated: missing calling session identity")
	}
	// An explicit, authenticated creation action: it mints the UUID and
	// creates eagerly. The browser later attaches via the WS live path.
	p := SessionParams{
		UUID:             uuid.New().String(),
		Assistant:        args.Assistant,
		Name:             args.Name,
		Branch:           args.Branch,
		RepoPath:         args.RepoPath,
		SessionMode:      "chat",
		ExtraArgs:        args.ExtraArgs,
		InheritCredsFrom: callerUUID,
	}
	info := map[string]any{}
	var sess *Session
	if strings.TrimSpace(args.FirstMessage) == "" {
		var err error
		if sess, err = spawnSession(p); err != nil {
			return "", fmt.Errorf("failed to create session: %w", err)
		}
	} else {
		p.OriginUUID = callerUUID
		var res firstMessageResult
		var err error
		if sess, res, err = startSessionWithFirstMessage(p, args.FirstMessage); err != nil {
			return "", fmt.Errorf("failed to create session: %w", err)
		}
		info["url"] = res.URL
		info["delivered"] = res.Delivered
		info["originUUID"] = callerUUID
		if res.Error != "" {
			info["error"] = res.Error
		}
	}
	info["uuid"] = sess.UUID
	info["name"] = sess.Name
	info["assistant"] = sess.Assistant
	info["workDir"] = sess.WorkDir
	data, _ := json.Marshal(info)
	return string(data), nil
}

// asideLaunchPage is the GET page behind an Ask aside link. The POST target
// rides in a data attribute (attribute-escaped by html/template); the script
// itself is static.
var asideLaunchPage = template.Must(template.New("aside-launch").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Ask aside - swe-swe</title>
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<style>
body { font-family: system-ui, sans-serif; max-width: 40rem; margin: 3rem auto; padding: 0 1rem; color: #222; }
@media (prefers-color-scheme: dark) { body { background: #1e1e1e; color: #ddd; } textarea { background: #2a2a2a; color: #ddd; } }
textarea { width: 100%; min-height: 10rem; font: inherit; }
.error { color: #c0392b; }
</style>
</head>
<body>
<main id="aside" data-post="{{.PostURL}}">
<p id="aside-status">Starting a side conversation...</p>
</main>
<script type="module">
import { launchAside } from '/modules/aside-launch.js';
const main = document.getElementById('aside');
function el(tag, text, cls) { const e = document.createElement(tag); if (text) e.textContent = text; if (cls) e.className = cls; return e; }
function show(state) {
  main.replaceChildren();
  if (state.kind === 'starting') { main.append(el('p', 'Starting a side conversation...')); return; }
  if (state.kind === 'missing') { main.append(el('p', 'This Ask aside link has no message in it. Close this tab and use Ask aside again.')); return; }
  if (state.kind === 'undelivered') {
    main.append(el('p', 'The side conversation started, but its chat did not accept the message yet.', 'error'));
    if (state.error) main.append(el('p', state.error, 'error'));
    const p = el('p', 'Copy your message, then ');
    const a = el('a', 'open the side conversation'); a.href = state.url; p.append(a, document.createTextNode(' and paste it into the chat.'));
    main.append(p);
  } else {
    main.append(el('p', 'Could not start the side conversation.', 'error'), el('p', state.error || '', 'error'), el('p', 'Your message, so it is not lost:'));
  }
  const t = el('textarea'); t.value = state.text || ''; t.readOnly = true; main.append(t); t.select();
}
launchAside({
  hash: location.hash,
  postUrl: main.dataset.post,
  fetch: (u, o) => fetch(u, o),
  replace: (u) => location.replace(u),
  show,
  clearFragment: () => history.replaceState(null, '', location.pathname),
});
</script>
</body>
</html>
`))
