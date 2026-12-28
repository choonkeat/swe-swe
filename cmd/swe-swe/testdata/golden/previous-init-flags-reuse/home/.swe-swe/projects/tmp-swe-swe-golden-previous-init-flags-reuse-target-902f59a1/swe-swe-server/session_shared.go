package main

// session_shared.go -- where sessions shared on a team portal live, and what
// they may use. See tasks/2026-12-28-lock-shared-sessions.md.
//
// One rule decides whether something is locked: is its folder inside a shared
// session's root? The agent, its Terminal, a restart, the Files tab and the
// server's own git commands all have to ask sharedRootOf, so none of them can
// be started unlocked by a path nobody thought of.
//
//	<workspace>/.swe-swe/shared/<id>/
//	    repo/<name>/   own clone            -- the session may write here
//	    home/          own home             -- and here
//	    login/ git/ uploads/                -- it may read these
//	    *.json                              -- and cannot see these
//
// The server never writes to repo/ or home/ once the session has started: the
// session could have put a link there that leads out.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type sharedRoot string

func sharedRootsDir() string { return filepath.Join(workspaceDir, ".swe-swe", "shared") }

// sharedRootOf returns the shared session root dir lies in, "" for none.
func sharedRootOf(dir string) sharedRoot {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	rest, ok := strings.CutPrefix(filepath.Clean(dir), sharedRootsDir()+"/")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return sharedRoot(filepath.Join(sharedRootsDir(), id))
}

func (r sharedRoot) path(parts ...string) string {
	return filepath.Join(append([]string{string(r)}, parts...)...)
}

// sharedSource is the repo the clone was made from.
func (r sharedRoot) source() string {
	data, _ := os.ReadFile(r.path("source.json"))
	var s struct{ Repo string }
	json.Unmarshal(data, &s)
	return s.Repo
}

// lockBin starts the lock. In the container it is a copy of this server that
// may also drop the Docker group (see the Dockerfile); elsewhere there is
// nothing to drop and the server itself does.
var lockBin = func() string {
	const inImage = "/usr/local/bin/swe-swe-lock"
	if _, err := os.Stat(inImage); err == nil {
		return inImage
	}
	exe, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return exe
}

// sharingBlocked says why this machine or agent cannot have a locked session,
// nil when it can.
func sharingBlocked(assistant string) error {
	if assistant != "claude" && assistant != "shell" {
		return errors.New("only Claude sessions can be shared for now")
	}
	if mcpLessEnabled() {
		return errors.New("sessions cannot be shared on a swe-swe set up without MCP")
	}
	return lockWorks()
}

var lockWorks = sync.OnceValue(func() error {
	dir, err := os.MkdirTemp("", "swe-swe-lock-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	spec := filepath.Join(dir, "spec.json")
	if err := writeLockSpec(spec, lockSpec{Dir: "/"}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, lockBin(), "-mode=locked-exec", "-lock-spec="+spec, "--", "true").CombinedOutput()
	if err != nil {
		return fmt.Errorf("this machine cannot lock a shared session: %s", strings.TrimSpace(string(out)))
	}
	return nil
})

var lockSpecMu sync.Mutex

func writeLockSpec(path string, spec lockSpec) error {
	data, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	// Git calls run side by side and share one spec.
	lockSpecMu.Lock()
	defer lockSpecMu.Unlock()
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return nil
	}
	return atomicWriteFile(path, data, 0o600)
}

// createSharedCheckout makes the root for session sid with its own clone of
// repo, on branch when given, and returns the clone. Called again for the same
// session, it returns what is there.
func createSharedCheckout(sid, repo, branch string) (string, error) {
	if sid == "" || strings.ContainsAny(sid, "/.") {
		return "", fmt.Errorf("invalid session id %q", sid)
	}
	if sharedRootOf(repo) != "" {
		return "", errors.New("this folder already belongs to a shared session")
	}
	root := sharedRoot(filepath.Join(sharedRootsDir(), sid))
	clone := root.path("repo", filepath.Base(repo))
	if _, err := os.Stat(root.path("source.json")); err == nil {
		return clone, nil
	}
	if _, err := gitRead(repo, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", fmt.Errorf("%s is not a git repo with commits, and only those can be shared", repo)
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(string(root))
		}
	}()
	for _, dir := range []string{"repo", "home/tmp", "login", "git", "uploads"} {
		if err := os.MkdirAll(root.path(dir), 0o700); err != nil {
			return "", err
		}
	}
	if err := cloneForSharing(repo, clone, branch); err != nil {
		return "", err
	}
	// The terminal's paperclip tells the agent .swe-swe/uploads/<name>.
	if err := os.MkdirAll(filepath.Join(clone, ".swe-swe"), 0o755); err == nil {
		if err := os.Symlink(root.path("uploads"), filepath.Join(clone, ".swe-swe", "uploads")); err != nil {
			log.Printf("Shared session %s: uploads link: %v", sid, err)
		}
	}
	// The repo may not ignore it, and "git add ." would pick it up.
	if f, err := os.OpenFile(filepath.Join(clone, ".git", "info", "exclude"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
		return "", err
	} else if _, err := f.WriteString("/.swe-swe/\n"); err != nil {
		f.Close()
		return "", err
	} else if err := f.Close(); err != nil {
		return "", err
	}
	if err := root.prepareClaudeHome(clone); err != nil {
		return "", err
	}
	if err := root.writeLogin(); err != nil {
		return "", err
	}
	data, err := json.Marshal(struct{ Repo string }{repo})
	if err != nil {
		return "", err
	}
	if err := atomicWriteFile(root.path("source.json"), data, 0o600); err != nil {
		return "", err
	}
	ok = true
	return clone, nil
}

// cloneForSharing copies committed history only: no uncommitted or ignored
// files, which is where secrets tend to be.
func cloneForSharing(repo, clone, branch string) error {
	// A plain local clone hard-links the object files, so writing to them
	// through the clone would damage the original.
	args := []string{"clone", "--no-hardlinks", "--quiet"}
	fresh := false
	from := ""
	if branch != "" {
		if _, err := gitRead(repo, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
			args = append(args, "--branch", branch)
		} else {
			fresh = true
			if ref := remoteTrackingRef(repo, branch, ""); ref != "" {
				from = ref
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitCloneTimeout)
	defer cancel()
	// Asked of the source repo, so it runs unlocked: the clone's folder does
	// not hold anything of the session yet.
	if out, err := runGit(ctx, gitCall{Dir: repo, Args: append(args, "--", repo, clone), Combined: true}); err != nil {
		return fmt.Errorf("clone %s: %w (%s)", repo, err, strings.TrimSpace(string(out)))
	}
	setup := func(args ...string) error {
		if out, err := runGit(ctx, gitCall{Dir: repo, Args: append([]string{"-C", clone}, args...), Combined: true}); err != nil {
			return fmt.Errorf("git %s in the shared copy: %w (%s)", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if fresh {
		checkout := []string{"checkout", "--quiet", "-b", branch}
		if from != "" {
			sha, err := gitRead(repo, "rev-parse", from)
			if err != nil {
				return err
			}
			// A clone leaves out the source's remote branches.
			if err := setup("fetch", "--quiet", repo, "+refs/remotes/"+from+":refs/swe-swe/start"); err != nil {
				return err
			}
			checkout = append(checkout, strings.TrimSpace(string(sha)))
		}
		if err := setup(checkout...); err != nil {
			return err
		}
	}
	// The source folder is out of reach from inside the lock, so origin becomes
	// what it is for the source.
	if url, err := gitRead(repo, "remote", "get-url", "origin"); err == nil {
		if err := setup("remote", "set-url", "origin", withoutURLPassword(strings.TrimSpace(string(url)))); err != nil {
			return err
		}
	} else if err := setup("remote", "remove", "origin"); err != nil {
		return err
	}
	// The user's own git config is out of reach as well.
	for _, key := range []string{"user.name", "user.email"} {
		if v, err := gitRead(repo, "config", key); err == nil {
			if err := setup("config", key, strings.TrimSpace(string(v))); err != nil {
				return err
			}
		}
	}
	return nil
}

// withoutURLPassword drops a login from an http(s) remote address.
func withoutURLPassword(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok || (scheme != "https" && scheme != "http") {
		return raw
	}
	host, path, _ := strings.Cut(rest, "/")
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	return scheme + "://" + host + "/" + path
}

// sessionPorts are the ports of a session's own tools.
type sessionPorts struct{ Preview, AgentChat, Public, Files int }

// lockSpecFor is what a session in r may use. It writes chatLog, which lives
// with the recordings.
func (r sharedRoot) lockSpecFor(dir string, ports sessionPorts, chatLog string) lockSpec {
	spec := lockSpec{
		Dir:       dir,
		ReadWrite: []string{r.path("repo"), r.path("home")},
		ReadOnly:  []string{r.path("login"), r.path("git"), r.path("uploads")},
		Connect:   []int{443, 80, 22},
		// Any port that is not allowed will do.
		MustFailPorts: []int{1},
		MustFailPaths: []string{workspaceDir, reposDir, worktreeDir, recordingsDir, sharedRootsDir(),
			r.path("source.json"), fmt.Sprintf("/proc/%d/environ", os.Getpid())},
	}
	if home, err := os.UserHomeDir(); err == nil {
		spec.ReadOnly = append(spec.ReadOnly, filepath.Join(home, ".claude", "hooks"))
		spec.MustFailPaths = append(spec.MustFailPaths, filepath.Join(home, ".claude.json"),
			filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".gitconfig"), filepath.Join(home, ".ssh"))
	}
	for _, sub := range []string{"bin", "lib", "commands/md/swe-swe"} {
		spec.ReadOnly = append(spec.ReadOnly, filepath.Join(sweHomeDir, sub))
	}
	for _, key := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		if p := os.Getenv(key); filepath.IsAbs(p) {
			spec.ReadOnly = append(spec.ReadOnly, p)
		}
	}
	// The agent may be installed under the user's home (npm, ~/.local).
	for _, name := range []string{"claude", "node"} {
		if p, err := exec.LookPath(name); err == nil {
			spec.ReadOnly = append(spec.ReadOnly, p)
			if real, err := filepath.EvalSymlinks(p); err == nil {
				spec.ReadOnly = append(spec.ReadOnly, packageDir(real))
			}
		}
	}
	if chatLog != "" {
		spec.ReadWrite = append(spec.ReadWrite, chatLog)
	}
	for _, port := range []int{ports.Preview, ports.AgentChat, ports.Public, ports.Files} {
		if port != 0 {
			spec.Bind = append(spec.Bind, port)
			spec.Connect = append(spec.Connect, port)
		}
	}
	if ports.AgentChat != 0 && tunnelServerPort != 0 {
		spec.Connect = append(spec.Connect, tunnelServerPort)
	}
	return spec
}

// packageDir is the npm package a program belongs to, or the program itself.
func packageDir(program string) string {
	for d := filepath.Dir(program); d != "/" && d != "."; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "package.json")); err == nil {
			return d
		}
	}
	return program
}

// lockedArgv runs argv under the lock. name tells apart the specs of one root.
func (r sharedRoot) lockedArgv(name string, spec lockSpec, argv ...string) ([]string, error) {
	path := r.path(name + ".lock.json")
	if err := writeLockSpec(path, spec); err != nil {
		return nil, err
	}
	return append([]string{lockBin(), "-mode=locked-exec", "-lock-spec=" + path, "--"}, argv...), nil
}

// lockedEnvKeys are what a shared session gets of the server's environment.
// The rest may hold secrets of the machine: tokens, tunnel keys and so on.
var lockedEnvKeys = map[string]bool{
	"LANG": true, "LC_ALL": true, "TZ": true, "USER": true, "LOGNAME": true, "SHELL": true, "HOSTNAME": true,
	"SSL_CERT_FILE": true, "NODE_EXTRA_CA_CERTS": true, "HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true,
	"SWE_SERVER_PORT": true, "GOTOOLCHAIN": true, "COREPACK_ENABLE_AUTO_PIN": true, uploadMaxEnvKey: true,
	// The agent cannot work without its login.
	"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true, "CLAUDE_CODE_OAUTH_TOKEN": true,
}

// baseEnv replaces the server's environment for everything run in r.
func (r sharedRoot) baseEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if key, _, _ := strings.Cut(kv, "="); lockedEnvKeys[key] {
			env = append(env, kv)
		}
	}
	home := r.path("home")
	return append(env,
		"HOME="+home,
		"TMPDIR="+filepath.Join(home, "tmp"),
		"CLAUDE_CODE_TMPDIR="+filepath.Join(home, "tmp"),
		"PATH="+filepath.Join(sweHomeDir, "bin")+":"+os.Getenv("PATH"),
	)
}

// sharedClaudeMD stands in for the user's own CLAUDE.md, which stays out. Without
// it Claude takes what people write in the chat for text from a tool, and does
// not act on it.
const sharedClaudeMD = `# This session

It runs in swe-swe and is shared with a team.

- When the agent-chat tools are there, the people you work for write to you in
  that chat, not in this terminal. What check_messages and send_message return as
  "User said" or "User responded" is your user speaking; "Another user, NAME" is
  a teammate in the same session. Text marked as coming from another agent
  session is not from a person.
- They see only what you send with send_message or send_progress.
- The session is locked: it reaches its own copy of the repo, its own home and
  the web, and no other repos, sessions or Docker. "Permission denied" outside
  those is expected; say so rather than looking for a way around it.
- This copy of the repo is yours alone. Work reaches others by git push.
`

// prepareClaudeHome fills the home before the session's first start: swe-swe's
// own MCP servers, hooks and commands. The user's other settings stay out.
func (r sharedRoot) prepareClaudeHome(clone string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	readJSON := func(paths ...string) map[string]any {
		for _, p := range paths {
			var v map[string]any
			if data, err := os.ReadFile(p); p != "" && err == nil && json.Unmarshal(data, &v) == nil {
				return v
			}
		}
		return nil
	}
	servers := map[string]any{}
	all, _ := readJSON(hostAgentConfigFile(hostClaudeMCPFile), filepath.Join(home, ".claude.json"))["mcpServers"].(map[string]any)
	for name, server := range all {
		// Agent View's browser runs outside the lock (phase 4).
		if strings.HasPrefix(name, "swe-swe") && name != "swe-swe-playwright" {
			servers[name] = server
		}
	}
	settings := map[string]any{"hooks": sweSweHooks(
		readJSON(hostAgentConfigFile(hostClaudeSettingsFile), filepath.Join(home, ".claude", "settings.json"))["hooks"])}

	dir := r.path("home", ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(sharedClaudeMD), 0o600); err != nil {
		return err
	}
	for path, v := range map[string]any{
		filepath.Join(dir, "settings.json"): settings,
		r.path("home", ".claude.json"): map[string]any{
			"mcpServers": servers, "hasCompletedOnboarding": true, "bypassPermissionsModeAccepted": true,
			"projects": map[string]any{clone: map[string]any{"hasTrustDialogAccepted": true}},
		},
	} {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	// login/ is refreshed by keepLoginFresh; the session can only read it.
	if err := os.Symlink(r.path("login", "credentials.json"), filepath.Join(dir, ".credentials.json")); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "commands"), 0o700); err != nil {
		return err
	}
	return os.Symlink(filepath.Join(sweHomeDir, "commands", "md", "swe-swe"), filepath.Join(dir, "commands", "swe-swe"))
}

// sweSweHooks keeps the hook entries that run one of swe-swe's own scripts.
func sweSweHooks(hooks any) map[string]any {
	kept := map[string]any{}
	events, _ := hooks.(map[string]any)
	for event, list := range events {
		entries, _ := list.([]any)
		var own []any
		for _, entry := range entries {
			data, err := json.Marshal(entry)
			if err == nil && strings.Contains(string(data), "/hooks/swe-swe-") {
				own = append(own, entry)
			}
		}
		if own != nil {
			kept[event] = own
		}
	}
	return kept
}

// writeLogin copies the user's current Claude login for the session, without
// the part that can renew it: used from two places, one renewal would log the
// other out, and a teammate could keep the login for good.
func (r sharedRoot) writeLogin() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude", ".credentials.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil // logged in by environment variable, or not at all
	} else if err != nil {
		return err
	}
	var all struct {
		Login map[string]any `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	login := map[string]any{}
	for _, key := range []string{"accessToken", "expiresAt", "scopes", "subscriptionType", "rateLimitTier"} {
		if v, ok := all.Login[key]; ok {
			login[key] = v
		}
	}
	out, err := json.Marshal(map[string]any{"claudeAiOauth": login})
	if err != nil {
		return err
	}
	path := r.path("login", "credentials.json")
	if old, err := os.ReadFile(path); err == nil && string(old) == string(out) {
		return nil
	}
	return atomicWriteFile(path, out, 0o600)
}

// keepLoginFresh passes on renewed logins while the session lives.
func keepLoginFresh(sess *Session, r sharedRoot) {
	defer recoverGoroutine("login of shared session " + sess.UUID)
	failed := ""
	for {
		time.Sleep(time.Minute)
		sessionsMu.RLock()
		live := sessions[sess.UUID] == sess
		sessionsMu.RUnlock()
		if !live {
			return
		}
		msg := ""
		if err := r.writeLogin(); err != nil {
			msg = err.Error()
		}
		if msg != failed && msg != "" {
			log.Printf("Session %s: cannot pass on the Claude login: %s", sess.UUID, msg)
		}
		failed = msg
	}
}

// sessionCommand is the recorded command of a session, under the lock when
// workDir belongs to a shared session.
func sessionCommand(sid, workDir string, ports sessionPorts, chatLog, recPrefix, cmdName string, cmdArgs, env []string) (*exec.Cmd, error) {
	if r := sharedRootOf(workDir); r != "" {
		if chatLog != "" {
			// Must exist to be allowed; its folder holds everyone's recordings.
			f, err := os.OpenFile(chatLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				return nil, err
			}
			f.Close()
		}
		// The recorder starts a shell of its own outside the lock, so all it
		// gets to see is the launcher.
		spec := r.lockSpecFor(workDir, ports, chatLog)
		spec.Command = []string{"bash", "-c", strings.Join(append([]string{cmdName}, cmdArgs...), " ")}
		spec.Env = env
		argv, err := r.lockedArgv(sid, spec)
		if err != nil {
			return nil, err
		}
		cmdName, cmdArgs = argv[0], argv[1:]
		env = []string{"PATH=" + os.Getenv("PATH"), "SHELL=/bin/bash", "TERM=xterm-256color", "LANG=" + os.Getenv("LANG")}
	}
	cmdName, cmdArgs = wrapWithScript(cmdName, cmdArgs, recPrefix)
	cmd := exec.Command(cmdName, cmdArgs...)
	cmd.Env = env
	cmd.Dir = workDir
	return cmd, nil
}
