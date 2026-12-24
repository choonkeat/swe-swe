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
// The homepage shows the assistant session's own agent-chat in a frame. Before
// the first message, the frame shows the "starter": an agent-chat with no
// agent, whose text box hands that message to the homepage, which posts it
// here. A session is started quietly when the user begins to write (prepare),
// so the agent is ready by then. The draft never leaves the starter until Send.

const (
	// assistantNamePrefix is how an assistant session is recognized. Same rule
	// as slash-commands/swe-swe/assistant-mode.md, setup step 1.
	assistantNamePrefix = "Assistant"
	assistantModePrompt = "/swe-swe:assistant-mode"
	// retiredNamePrefix goes in front of an ended assistant's name, so neither
	// that rule nor ours finds it while it is still committing its chat log.
	retiredNamePrefix = "Retired "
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
	Repo     string `json:"repo,omitempty"`
	Agent    string `json:"agent,omitempty"`
	// Prepared: a session was started quietly and has not been sent anything.
	Prepared bool `json:"prepared,omitempty"`
	// Available: a working pair exists, so the homepage offers the Assistant.
	Available bool `json:"available,omitempty"`
}

func describeAssistant(sess *Session) homepageAssistant {
	return homepageAssistant{UUID: sess.UUID, URL: sessionChatURL(sess), ChatPath: "/proxy/" + sess.UUID + "/agentchat/",
		Repo: sess.WorkDir, Agent: sess.Assistant}
}

func isAssistantSession(s *Session) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ParentUUID == "" && s.SessionMode == "chat" && s.AgentChatPort != 0 &&
		!s.ending && !s.retired && s.preparedTimer == nil && (s.HomepageAssistant || strings.HasPrefix(s.Name, assistantNamePrefix))
}

// isPreparedAssistant: started quietly, nothing sent yet, still good.
func isPreparedAssistant(s *Session) bool {
	if s.reapable() {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.preparedTimer != nil && !s.ending
}

// findAssistantSession returns the newest live assistant session, or nil.
func findAssistantSession() *Session { return newestSession(isAssistantSession) }

func findPreparedAssistant() *Session { return newestSession(isPreparedAssistant) }

// allSessions copies the live sessions: a session's own lock is never taken
// under sessionsMu here.
func allSessions() []*Session {
	sessionsMu.RLock()
	defer sessionsMu.RUnlock()
	all := make([]*Session, 0, len(sessions))
	for _, s := range sessions {
		all = append(all, s)
	}
	return all
}

func newestSession(match func(*Session) bool) *Session {
	var found *Session
	for _, s := range allSessions() {
		if match(s) && (found == nil || s.CreatedAt.After(found.CreatedAt)) {
			found = s
		}
	}
	return found
}

// hiddenFromSessionList is the sessions the homepage shows in the Assistant box
// and so not as cards. Without a working pair there is no box, so an assistant
// started by hand stays a card. Any other one, such as a retired one, is a card.
func hiddenFromSessionList() map[string]bool {
	hidden := map[string]bool{}
	for _, s := range allSessions() {
		s.mu.RLock()
		if s.preparedTimer != nil {
			hidden[s.UUID] = true // also while it is being closed
		}
		s.mu.RUnlock()
	}
	if s := findAssistantSession(); s != nil && len(assistantPairs.usable()) > 0 {
		hidden[s.UUID] = true
	}
	return hidden
}

// retireAssistant is called when an assistant is ended, or asked to commit its
// log and then end. The homepage can start a new one at once; this one becomes
// an ordinary card until it is gone.
func retireAssistant(sess *Session) {
	sess.mu.Lock()
	was := sess.ParentUUID == "" && sess.SessionMode == "chat" && !sess.retired && sess.preparedTimer == nil &&
		(sess.HomepageAssistant || strings.HasPrefix(sess.Name, assistantNamePrefix))
	name := sess.Name
	if was {
		sess.retired = true
	}
	sess.mu.Unlock()
	if !was {
		return
	}
	if err := renameSession(sess, name); err != nil { // adds the prefix
		log.Printf("Session %s: could not rename the retired assistant: %v", sess.UUID, err)
	}
}

// preparedMaxWait is how long a quietly started session waits for its first
// message. A variable so tests do not sleep.
var preparedMaxWait = 10 * time.Minute

// prepareAssistant returns the quietly started session for this pair, starting
// it if needed. One for another pair is closed. Callers hold homepageSendMu.
func prepareAssistant(p assistantPair, theme string) (*Session, error) {
	if sess := findPreparedAssistant(); sess != nil {
		if sess.WorkDir == p.Repo && sess.Assistant == p.Agent {
			return sess, nil
		}
		closePreparedAssistant(sess, "another repo or agent was chosen")
	}
	sess, err := spawnSession(SessionParams{
		UUID:        uuid.New().String(),
		Assistant:   p.Agent,
		Name:        assistantNamePrefix, // the agent adds the repo and branch
		WorkDir:     p.Repo,
		SessionMode: "chat",
		Theme:       theme,

		HomepageAssistant: true,
	})
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	sess.preparedTimer = time.AfterFunc(preparedMaxWait, func() {
		homepageSendMu.Lock() // not while its first message is on the way
		defer homepageSendMu.Unlock()
		if isPreparedAssistant(sess) {
			closePreparedAssistant(sess, "nothing was sent")
		}
	})
	sess.mu.Unlock()
	return sess, nil
}

// closePreparedAssistant ends a session nobody has used, and leaves neither a
// recording nor a chat log behind.
func closePreparedAssistant(sess *Session, why string) {
	log.Printf("Session %s: closing the unused assistant: %s", sess.UUID, why)
	if err := markSessionEnding(sess.UUID); err != nil {
		log.Printf("Session %s: unused assistant already ending: %v", sess.UUID, err)
		return
	}
	go func() {
		defer recoverGoroutine("close unused assistant " + sess.UUID)
		if err := discardSessionChatLog(sess); err != nil {
			log.Printf("Session %s: no chat log to discard: %v", sess.UUID, err)
		}
		if err := endSessionTeardown(sess.UUID); err != nil {
			log.Printf("Session %s: unused assistant teardown failed: %v", sess.UUID, err)
			return
		}
		if sess.RecordingUUID != "" {
			time.Sleep(preparedCleanupDelay)
			deleteRecordingFiles(sess.RecordingUUID)
		}
	}()
}

// preparedCleanupDelay lets the compression that teardown queues finish first;
// it would otherwise write its .gz after the files are deleted.
var preparedCleanupDelay = 2 * time.Second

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
	Repo      string     `json:"repo"`
}

// pickAssistantPair finds the working pair asked for; an empty repo or agent
// means any, most recent first. The browser cannot name anything else.
func pickAssistantPair(repo, agent string) (assistantPair, bool) {
	for _, p := range assistantPairs.usable() {
		if (repo == "" || p.Repo == repo) && (agent == "" || p.Agent == agent) {
			return p, true
		}
	}
	return assistantPair{}, false
}

func homepageTheme(r *http.Request) string {
	if c, err := r.Cookie("swe-swe-theme"); err == nil && (c.Value == "light" || c.Value == "dark") {
		return c.Value
	}
	return ""
}

const pairGoneText = "that repo and agent cannot be used here; pick another"

// handleHomepageAssistantAPI serves /api/homepage/assistant and below. All of
// it is owner-only (see scopedPathAllowed).
//
//	GET  /api/homepage/assistant          the running or prepared assistant, if any
//	GET  /api/homepage/assistant/pairs    the repo + agent pairs to choose from
//	POST /api/homepage/assistant/prepare  start a session before the first message
//	POST /api/homepage/assistant          send a message, creating it if needed
//	POST /api/homepage/assistant/starter  make sure the starter runs
//	POST /api/homepage/assistant/input    type into the assistant's terminal
//	POST /api/homepage/assistant/complete the "/" or "@" list for a repo + agent pair
func handleHomepageAssistantAPI(w http.ResponseWriter, r *http.Request) {
	if requestCookieScope(r) != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/homepage/assistant")
	if r.Method == http.MethodGet && sub == "" {
		info := homepageAssistant{}
		if sess := findAssistantSession(); sess != nil {
			info = describeAssistant(sess)
		} else if sess := findPreparedAssistant(); sess != nil {
			info = homepageAssistant{Prepared: true, Repo: sess.WorkDir, Agent: sess.Assistant}
		}
		info.Available = len(assistantPairs.usable()) > 0
		writeHomepageJSON(w, info)
		return
	}
	if r.Method == http.MethodGet && sub == "/pairs" {
		writeHomepageJSON(w, map[string]any{"pairs": assistantPairChoices()})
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
	case "/prepare":
		handleHomepagePrepare(w, r)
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
	case "/complete":
		handleHomepageComplete(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeHomepageJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// handleHomepagePrepare starts the session the first message will go to, while
// the user is still writing it. With an assistant already running it does
// nothing: that one gets the message.
func handleHomepagePrepare(w http.ResponseWriter, r *http.Request) {
	var req homepageSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	homepageSendMu.Lock()
	defer homepageSendMu.Unlock()
	if findAssistantSession() == nil {
		pair, ok := pickAssistantPair(req.Repo, req.Assistant)
		if !ok {
			http.Error(w, pairGoneText, http.StatusBadRequest)
			return
		}
		if _, err := prepareAssistant(pair, homepageTheme(r)); err != nil {
			log.Printf("Homepage assistant session failed: %v", err)
			http.Error(w, "could not start the assistant: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHomepageComplete answers "/" (commands) and "@" (files) in the starter,
// which has no session to ask about. It lists what a session of this pair has in
// its repo, and starts nothing.
func handleHomepageComplete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo      string `json:"repo"`
		Assistant string `json:"assistant"`
		Trigger   string `json:"trigger"`
		Query     string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	pair, ok := pickAssistantPair(req.Repo, req.Assistant)
	if !ok {
		http.Error(w, pairGoneText, http.StatusBadRequest)
		return
	}
	if req.Trigger == "@" {
		writeHomepageJSON(w, autocompleteResponse{Results: fileCompletions(pair.Repo, req.Query)})
		return
	}
	if req.Trigger != "/" {
		http.Error(w, "unknown trigger", http.StatusBadRequest)
		return
	}
	var format SlashCommandFormat
	for _, a := range availableAssistants {
		if a.Binary == pair.Agent {
			format = a.SlashCmdFormat
		}
	}
	writeHomepageJSON(w, autocompleteResponse{Results: commandCompletions(pair.Agent, format, pair.Repo, req.Query)})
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
	text := req.Text
	if sess == nil {
		pair, ok := pickAssistantPair(req.Repo, req.Assistant)
		if !ok {
			http.Error(w, pairGoneText, http.StatusBadRequest)
			return
		}
		var err error
		if sess, err = prepareAssistant(pair, homepageTheme(r)); err != nil {
			log.Printf("Homepage assistant session failed: %v", err)
			http.Error(w, "could not start the assistant: "+err.Error(), http.StatusInternalServerError)
			return
		}
		text = assistantFirstMessage(pair.Agent, req.Text)
	}
	if _, err := pushChatMessageWithFiles(sess.AgentChatPort, text, req.Files); err != nil {
		// A new session stays prepared, so sending again repeats this step.
		log.Printf("Session %s: homepage message not delivered: %v", sess.UUID, err)
		http.Error(w, "the assistant's chat did not answer: "+err.Error(), http.StatusBadGateway)
		return
	}
	sess.mu.Lock()
	if sess.preparedTimer != nil {
		sess.preparedTimer.Stop()
		sess.preparedTimer = nil
	}
	sess.mu.Unlock()
	wakeAgentForPushedChat(sess, true)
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
