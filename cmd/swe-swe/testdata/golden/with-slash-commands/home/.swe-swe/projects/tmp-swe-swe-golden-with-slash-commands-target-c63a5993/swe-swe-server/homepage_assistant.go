package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// Homepage assistant chat (tasks/2026-12-24-homepage-assistant-chat.md).
//
// The homepage shows the assistant session's own agent-chat in a frame. While
// no assistant runs, the frame shows the "starter": an agent-chat with no
// agent, whose text box hands the first message to the homepage. The homepage
// posts it here and only then is a session created.

const (
	// assistantNamePrefix is how an assistant session is recognized. Same rule
	// as slash-commands/swe-swe/assistant-mode.md, setup step 1.
	assistantNamePrefix = "Assistant"
	assistantModePrompt = "/swe-swe:assistant-mode"
	// starterProxyID stands where /proxy/{uuid}/ has a session. Not a uuid, so
	// it can never name one, and a shared-session guest is refused it.
	starterProxyID   = "starter"
	homepageMaxBytes = 256 << 10
)

// homepageAssistant is what the homepage needs to show a chat. UUID is empty
// for the starter; the zero value means nothing is running.
type homepageAssistant struct {
	UUID     string `json:"uuid,omitempty"`
	URL      string `json:"url,omitempty"`
	ChatPath string `json:"chatPath,omitempty"`
}

func describeAssistant(sess *Session) homepageAssistant {
	return homepageAssistant{UUID: sess.UUID, URL: sessionChatURL(sess), ChatPath: "/proxy/" + sess.UUID + "/agentchat/"}
}

func isAssistantSession(s *Session) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ParentUUID == "" && s.SessionMode == "chat" && s.AgentChatPort != 0 &&
		!s.ending && (s.HomepageAssistant || strings.HasPrefix(s.Name, assistantNamePrefix))
}

// findAssistantSession returns the newest live assistant session, or nil.
func findAssistantSession() *Session {
	// Copied first: a session's own lock is never taken under sessionsMu here.
	sessionsMu.RLock()
	all := make([]*Session, 0, len(sessions))
	for _, s := range sessions {
		all = append(all, s)
	}
	sessionsMu.RUnlock()
	var found *Session
	for _, s := range all {
		if isAssistantSession(s) && (found == nil || s.CreatedAt.After(found.CreatedAt)) {
			found = s
		}
	}
	return found
}

// pickHomepageAssistant chooses the agent for a new assistant session: the one
// asked for, else claude, else the first installed. "" when none is installed.
func pickHomepageAssistant(asked string) string {
	first, claude := "", ""
	for _, a := range availableAssistants {
		if !a.Homepage {
			continue
		}
		if asked != "" && a.Binary == asked {
			return asked
		}
		if first == "" {
			first = a.Binary
		}
		if a.Binary == "claude" {
			claude = a.Binary
		}
	}
	if claude != "" {
		return claude
	}
	return first
}

// assistantFirstMessage asks a new session to become the assistant. Claude runs
// a slash command named in a chat message; other agents only see text, so they
// also get the file the command comes from.
func assistantFirstMessage(agent, text string) string {
	msg := strings.TrimSpace(assistantModePrompt + " " + text)
	if agent == "claude" {
		return msg
	}
	file := filepath.Join(sweHomeDir, "commands", "md", "swe-swe", "assistant-mode.md")
	if _, err := os.Stat(file); err != nil {
		return msg
	}
	return msg + "\n\n(Read and follow " + file + " first; the text above is its $ARGUMENTS.)"
}

// homepageSendMu makes "find the assistant or create it" one step, so two tabs
// sending together share one assistant.
var homepageSendMu sync.Mutex

type homepageSendRequest struct {
	Text      string     `json:"text"`
	Files     []chatFile `json:"files"`
	Assistant string     `json:"assistant"`
	Repo      string     `json:"repo"` // only for a new session; "" = default workspace
}

// homepageRepoDir is the folder a new assistant session starts in. asked must
// be exactly a path the server lists itself (GET /api/repos).
func homepageRepoDir(asked string) (string, bool) {
	if asked == "" || asked == workspaceDir {
		return workspaceDir, true
	}
	for _, r := range localRepos() {
		if r.Path == asked {
			return asked, true
		}
	}
	return "", false
}

// handleHomepageAssistantAPI serves /api/homepage/assistant and below. All of
// it is owner-only (see scopedPathAllowed).
//
//	GET  /api/homepage/assistant          the running assistant, or {}
//	POST /api/homepage/assistant          send a message, creating it if needed
//	POST /api/homepage/assistant/starter  make sure the starter runs
//	POST /api/homepage/assistant/input    type into the assistant's terminal
func handleHomepageAssistantAPI(w http.ResponseWriter, r *http.Request) {
	if requestCookieScope(r) != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/homepage/assistant")
	if r.Method == http.MethodGet && sub == "" {
		if sess := findAssistantSession(); sess != nil {
			writeHomepageJSON(w, describeAssistant(sess))
			return
		}
		writeHomepageJSON(w, homepageAssistant{})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	// A page on another site can post a form with the login cookie, but not
	// JSON without asking first.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, homepageMaxBytes)
	switch sub {
	case "":
		handleHomepageSend(w, r)
	case "/starter":
		if sess := findAssistantSession(); sess != nil {
			writeHomepageJSON(w, describeAssistant(sess))
			return
		}
		if err := homepageStarter.ensure(); err != nil {
			log.Printf("Homepage starter: %v", err)
			http.Error(w, "could not start the chat box: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeHomepageJSON(w, homepageAssistant{ChatPath: "/proxy/" + starterProxyID + "/agentchat/"})
	case "/input":
		handleHomepageInput(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeHomepageJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func handleHomepageSend(w http.ResponseWriter, r *http.Request) {
	var req homepageSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" && len(req.Files) == 0 {
		http.Error(w, "missing text", http.StatusBadRequest)
		return
	}
	homepageSendMu.Lock()
	defer homepageSendMu.Unlock()

	sess := findAssistantSession()
	if sess != nil {
		if _, err := pushChatMessageWithFiles(sess.AgentChatPort, req.Text, req.Files); err != nil {
			log.Printf("Session %s: homepage message not delivered: %v", sess.UUID, err)
			http.Error(w, "the assistant's chat did not answer: "+err.Error(), http.StatusBadGateway)
			return
		}
		wakeAgentForPushedChat(sess, true)
	} else {
		agent := pickHomepageAssistant(req.Assistant)
		if agent == "" {
			http.Error(w, "no agent is installed", http.StatusServiceUnavailable)
			return
		}
		workDir, ok := homepageRepoDir(req.Repo)
		if !ok {
			http.Error(w, "that repo is no longer on this machine; pick another", http.StatusBadRequest)
			return
		}
		theme := ""
		if c, err := r.Cookie("swe-swe-theme"); err == nil && (c.Value == "light" || c.Value == "dark") {
			theme = c.Value
		}
		var res firstMessageResult
		var err error
		sess, res, err = startSessionWithFirstMessage(SessionParams{
			UUID:        uuid.New().String(),
			Assistant:   agent,
			Name:        assistantNamePrefix, // the agent adds the repo and branch
			WorkDir:     workDir,
			SessionMode: "chat",
			Theme:       theme,

			HomepageAssistant: true,
		}, assistantFirstMessage(agent, req.Text), req.Files...)
		if err != nil {
			log.Printf("Homepage assistant session failed: %v", err)
			http.Error(w, "could not start the assistant: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if !res.Delivered {
			// The session is up, so sending again goes into it.
			http.Error(w, "the assistant started but its chat did not answer: "+res.Error, http.StatusBadGateway)
			return
		}
	}
	// Its files have been taken over by the assistant's own chat.
	homepageStarter.stop()
	writeHomepageJSON(w, describeAssistant(sess))
}

// homepageKeyGap separates keys the agent's terminal must read one by one; the
// same 300ms terminal-ui.js uses.
var homepageKeyGap = 300 * time.Millisecond

// handleHomepageInput does what a session page does for the chat in its frame:
// it types into the agent's terminal. The homepage has no terminal connection.
// Only an assistant session can be typed into from here.
func handleHomepageInput(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UUID   string `json:"uuid"`
		Action string `json:"action"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	sessionsMu.RLock()
	sess := sessions[req.UUID]
	sessionsMu.RUnlock()
	if sess == nil || !isAssistantSession(sess) {
		http.Error(w, "assistant not found", http.StatusNotFound)
		return
	}
	var keys []string
	switch req.Action {
	case "nudge":
		wakeAgentForPushedChat(sess, true) // types only if nobody is reading
	case "interrupt":
		// One Esc, never two: see 'agent-chat-interrupt' in terminal-ui.js.
		text := req.Text
		if text == "" {
			text = chatNudgeText
		}
		keys = []string{"\x1b", text, "\r"}
	case "clear":
		keys = []string{"/clear", "\r"}
	case "permission":
		keys = []string{req.Text, "\r"}
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	for i, k := range keys {
		if i > 0 {
			time.Sleep(homepageKeyGap)
		}
		if err := sess.WriteInput([]byte(k)); err != nil {
			log.Printf("Session %s: homepage input failed: %v", sess.UUID, err)
			http.Error(w, "could not type into the assistant: "+err.Error(), http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// chatFile is a file already uploaded to an agent-chat on this machine.
type chatFile struct {
	Path string `json:"path"`
	Type string `json:"type,omitempty"`
}

// pushChatMessageWithFiles is pushChatMessage with attachments. An agent-chat
// too old for the files argument gets their paths in the text, which the agent
// can still read.
func pushChatMessageWithFiles(port int, text string, files []chatFile) (string, error) {
	if len(files) == 0 {
		return pushChatMessage(port, map[string]string{"text": text})
	}
	out, err := pushChatMessage(port, map[string]any{"text": text, "files": files})
	if err != nil && strings.Contains(err.Error(), "unexpected additional properties") {
		for i, f := range files {
			if i == 0 {
				text += "\n\nAttached files:"
			}
			text += "\n  " + f.Path
		}
		return pushChatMessage(port, map[string]string{"text": text})
	}
	return out, err
}

// starterProcess is the one agent-less agent-chat behind the homepage box.
type starterProcess struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	port int
}

var homepageStarter = &starterProcess{}

// starterCommand is a variable so tests do not download agent-chat.
var starterCommand = func() *exec.Cmd {
	return exec.Command("sh", "-c", `exec swe-npx -y @choonkeat/agent-chat -no-stdio-mcp --theme-cookie swe-swe-theme --welcome-replies ""`)
}

// starterEnv is the server's env without anything that belongs to a session:
// the starter must not write a chat log or an event log.
func starterEnv(port int) []string {
	env := filterEnv(os.Environ(), "PORT", "PATH", "SESSION_UUID", "MCP_AUTH_KEY", "AGENT_CHAT_PORT", "AGENT_CHAT_DISABLE",
		"AGENT_CHAT_EVENT_LOG", "AGENT_CHAT_EXPORT_DIR", chatUploadMaxEnvKey, "SWE_SWE_PASSWORD", "SWE_TUNNEL_IDENTITY_KEY")
	return append(env,
		fmt.Sprintf("AGENT_CHAT_PORT=%d", port),
		chatUploadMaxEnvKey+"="+os.Getenv(uploadMaxEnvKey),
		"PATH="+filepath.Join(sweHomeDir, "bin")+":"+os.Getenv("PATH"))
}

func unusedPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// ensure starts the process unless it is already running.
func (s *starterProcess) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd != nil {
		return nil
	}
	port, err := unusedPort()
	if err != nil {
		return err
	}
	cmd := starterCommand()
	cmd.Env = starterEnv(port)
	cmd.Dir = workspaceDir
	if _, err := os.Stat(cmd.Dir); errors.Is(err, os.ErrNotExist) {
		cmd.Dir = ""
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = os.Stderr
	// Own process group, so stopping it also stops what swe-npx runs.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	trackPid(pid)
	log.Printf("Homepage starter: started (pid %d, port %d)", pid, port)
	s.cmd, s.port = cmd, port
	go func() {
		err := cmd.Wait()
		log.Printf("Homepage starter (pid %d) exited: %v", pid, err)
		untrackPid(pid)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cmd == cmd {
			s.cmd, s.port = nil, 0
		}
	}()
	return nil
}

func (s *starterProcess) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		return
	}
	killProxyGroup(s.cmd)
	s.cmd, s.port = nil, 0
}

// target is where the running starter listens, or nil.
func (s *starterProcess) target() *url.URL {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		return nil
	}
	return &url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", s.port)}
}

// handleStarterProxy serves /proxy/starter/agentchat/.
func handleStarterProxy(w http.ResponseWriter, r *http.Request) {
	const prefix = "/proxy/" + starterProxyID + "/agentchat"
	target := homepageStarter.target()
	if target == nil || !strings.HasPrefix(r.URL.Path, prefix+"/") {
		http.NotFound(w, r)
		return
	}
	http.StripPrefix(prefix, agentChatProxyHandler(target)).ServeHTTP(&sameOriginFrameWriter{ResponseWriter: w}, r)
}
