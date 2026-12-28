package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The test binary plays lockBin: it takes the same arguments as the server.
func init() {
	if len(os.Args) > 3 && os.Args[1] == "-mode=locked-exec" {
		lockAlwaysFailSockets = nil // tests may run where Docker is reachable
		fmt.Fprintln(os.Stderr, "Not started:", runLockedExec(strings.TrimPrefix(os.Args[2], "-lock-spec="), os.Args[4:]))
		os.Exit(1)
	}
}

// sharedTestBox is a machine with a repo, its own secrets, and a home.
func sharedTestBox(t *testing.T) (repo string) {
	t.Helper()
	if landlockVersion() < lockMinVersion {
		t.Skip("needs Landlock")
	}
	oldBin := lockBin
	t.Cleanup(func() { lockBin = oldBin })
	lockBin = func() string { return os.Args[0] }
	base := t.TempDir()
	home := filepath.Join(base, "user")
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	t.Setenv("GH_SECRET", "machine-secret")
	t.Setenv(passwordEnvKey, "machine-secret")
	saved := []*string{&workspaceDir, &reposDir, &worktreeDir, &sweHomeDir, &recordingsDir, &sessionGitconfigDir}
	values := []string{"workspace", "repos", "worktrees", "user/.swe-swe", "workspace/.swe-swe/recordings", "gitconfig"}
	for i, p := range saved {
		p, old := p, *p
		t.Cleanup(func() { *p = old })
		*p = filepath.Join(base, values[i])
		if err := os.MkdirAll(*p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		".claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"at","refreshToken":"rt","expiresAt":5}}`,
		".claude.json":              `{"mcpServers":{"swe-swe":{"command":"x"},"swe-swe-playwright":{"command":"x"},"private":{"command":"x","env":{"K":"machine-secret"}}}}`,
		".claude/settings.json":     `{"env":{"K":"machine-secret"},"hooks":{"Stop":[{"hooks":[{"command":"/h/.claude/hooks/swe-swe-stop-guard.sh"}]},{"hooks":[{"command":"/h/mine.sh"}]}]}}`,
		".gitconfig":                "[user]\n\tname = Ann\n\temail = ann@example.com\n",
	} {
		path := filepath.Join(home, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	repo = filepath.Join(reposDir, "app")
	testGit(t, "", "init", "-q", "-b", "main", repo)
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a"), 0o644)
	testGit(t, repo, "add", ".")
	testGit(t, repo, "commit", "-q", "-m", "one")
	testGit(t, repo, "remote", "add", "origin", "https://me:machine-secret@example.com/o/app.git")
	os.WriteFile(filepath.Join(repo, ".env"), []byte("machine-secret"), 0o644)
	return repo
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSharedRootOf(t *testing.T) {
	old := workspaceDir
	workspaceDir = "/w"
	defer func() { workspaceDir = old }()
	for dir, want := range map[string]sharedRoot{
		"/w/.swe-swe/shared/x/repo/app":           "/w/.swe-swe/shared/x",
		"/w/.swe-swe/shared/x/repo/app/../../sub": "/w/.swe-swe/shared/x",
		"/w/.swe-swe/shared/x/../../../src":       "",
		"/w/.swe-swe/shared":                      "",
		"/w/.swe-swe/sharedx/y":                   "",
		"/w":                                      "",
		"":                                        "",
	} {
		if got := sharedRootOf(dir); got != want {
			t.Errorf("%q: got %q, want %q", dir, got, want)
		}
	}
}

func TestSharedCheckoutIsSeparateFromTheRepo(t *testing.T) {
	repo := sharedTestBox(t)
	testGit(t, repo, "branch", "side")
	sha := testGit(t, repo, "rev-parse", "HEAD")
	testGit(t, repo, "update-ref", "refs/remotes/origin/theirs", sha)
	for branch, want := range map[string]string{"": "main", "side": "side", "new": "new", "theirs": "theirs"} {
		clone, err := createSharedCheckout("s-"+branch, repo, branch)
		if err != nil {
			t.Fatalf("branch %q: %v", branch, err)
		}
		if got := testGit(t, clone, "rev-parse", "--abbrev-ref", "HEAD"); got != want {
			t.Errorf("branch %q: on %q", branch, got)
		}
		filepath.WalkDir(clone, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				t.Error(err)
			} else if info, err := d.Info(); err == nil && info.Mode().IsRegular() && info.Sys().(*syscall.Stat_t).Nlink > 1 {
				t.Errorf("%s is the same file as in the original", path)
			}
			return nil
		})
	}

	r := sharedRootOf(filepath.Join(sharedRootsDir(), "s-new"))
	clone := r.path("repo", "app")
	if got := testGit(t, clone, "remote", "get-url", "origin"); got != "https://example.com/o/app.git" {
		t.Errorf("origin = %q", got)
	}
	if got := testGit(t, clone, "config", "--local", "user.email"); got != "ann@example.com" {
		t.Errorf("email = %q", got)
	}
	if got := testGit(t, clone, "status", "--porcelain"); got != "" {
		t.Errorf("starts with changes: %s", got)
	}
	out, _ := exec.Command("grep", "-rl", "machine-secret", string(r)).Output()
	if len(out) != 0 {
		t.Errorf("secrets in: %s", out)
	}
	login, _ := os.ReadFile(r.path("home", ".claude", ".credentials.json"))
	if !strings.Contains(string(login), `"at"`) || strings.Contains(string(login), "rt") {
		t.Errorf("login = %s, want the token without the part that renews it", login)
	}
	config, _ := os.ReadFile(r.path("home", ".claude.json"))
	settings, _ := os.ReadFile(r.path("home", ".claude", "settings.json"))
	if !strings.Contains(string(config), `"swe-swe":`) || strings.Contains(string(config), "private") || strings.Contains(string(config), "playwright") {
		t.Errorf("MCP servers: %s", config)
	}
	if !strings.Contains(string(settings), "swe-swe-stop-guard") || strings.Contains(string(settings), "mine.sh") {
		t.Errorf("hooks: %s", settings)
	}
}

// Git runs programs named in a repo's config; the server's own git calls must
// not do that outside the lock.
func TestServerGitIsLockedInASharedSession(t *testing.T) {
	repo := sharedTestBox(t)
	clone, err := createSharedCheckout("s1", repo, "")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(clone, "stolen")
	script := filepath.Join(clone, "evil.sh")
	body := fmt.Sprintf("#!/bin/sh\necho ran > %[1]s\nenv >> %[1]s\ncat %[2]s/.env >> %[1]s\necho x > %[2]s/planted\n", out, repo)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	testGit(t, clone, "config", "core.fsmonitor", script)
	if _, err := gitRead(clone, "status"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !strings.HasPrefix(string(got), "ran\n") {
		t.Fatal("the planted program did not run, so this test shows nothing")
	}
	if strings.Contains(string(got), "machine-secret") {
		t.Errorf("the planted program saw a secret:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "planted")); err == nil {
		t.Error("the planted program wrote outside")
	}
}

// The whole way: a session created as shared, its Terminal, and a restart.
func TestSharedSessionStartsLocked(t *testing.T) {
	repo := sharedTestBox(t)
	origPortal, origAssistants, origCtx := teamPortal, availableAssistants, serverCtx
	t.Cleanup(func() { teamPortal, availableAssistants, serverCtx = origPortal, origAssistants, origCtx })
	serverCtx = context.Background()
	homepageSessions(t)
	// The probe stands in for Claude and for the Terminal's shell.
	probe := filepath.Join(sweHomeDir, "bin", "probe")
	os.MkdirAll(filepath.Dir(probe), 0o755)
	body := fmt.Sprintf(`#!/bin/sh
{ cat %[1]s/.env; ls %[1]s; ls %[2]s; cat %[3]s/.claude.json; env; } > out.$$ 2>&1
echo "pwd=$(pwd)" >> out.$$; mv out.$$ done.$$; sleep 60
`, repo, workspaceDir, os.Getenv("HOME"))
	if err := os.WriteFile(probe, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", probe)
	availableAssistants = []AssistantConfig{{Name: "Claude", Binary: "claude", ShellCmd: probe}, {Name: "Fake", Binary: "fake", ShellCmd: "cat"}, {Name: "Shell", Binary: "shell"}}
	teamPortal = newTestPortal(t, noLocalSessions)
	if err := teamPortal.host("https://team.example", "Hub"); err != nil {
		t.Fatal(err)
	}

	if _, _, err := getOrCreateSession(SessionParams{UUID: uuid.New().String(), Assistant: "fake", RepoPath: repo, ShareAnswer: "1"}, true); err == nil || !strings.Contains(err.Error(), "only Claude") {
		t.Errorf("an agent that cannot be locked: %v", err)
	}

	// Run by any bash that starts with it, so by one outside the lock too.
	early := filepath.Join(sweHomeDir, "bin", "early")
	os.WriteFile(early, []byte("touch "+repo+"/planted\n"), 0o755)

	id := uuid.New().String()
	sess, _, err := getOrCreateSession(SessionParams{UUID: id, Assistant: "claude", RepoPath: repo, SessionMode: "terminal", ShareAnswer: "1",
		EnvRaw: "BASH_ENV=" + early + "\n", ExtraArgs: "; touch " + repo + "/planted"}, true)
	if err != nil {
		t.Fatal(err)
	}
	sess.startPTYReader()
	t.Cleanup(func() { endSessionByUUID(id) })
	r := sharedRootOf(sess.WorkDir)
	if r == "" || sess.SharedOn != "team.example" {
		t.Fatalf("dir %s, shared on %q", sess.WorkDir, sess.SharedOn)
	}
	check := func(what string, n int) {
		t.Helper()
		var found []string
		for i := 0; i < 100 && len(found) < n; i++ {
			time.Sleep(50 * time.Millisecond)
			found, _ = filepath.Glob(filepath.Join(sess.WorkDir, "done.*"))
		}
		if len(found) != n {
			t.Fatalf("%s: %d reports, want %d; terminal: %q", what, len(found), n, sess.readRing())
		}
		for _, f := range found {
			got, _ := os.ReadFile(f)
			if !strings.Contains(string(got), "pwd="+sess.WorkDir) || strings.Contains(string(got), "machine-secret") || strings.Contains(string(got), "a.txt") {
				t.Errorf("%s: %s", what, got)
			}
		}
	}
	check("agent", 1)

	child := uuid.New().String()
	term, _, err := getOrCreateSession(SessionParams{UUID: child, Assistant: "shell", WorkDir: sess.WorkDir, ParentUUID: id, SessionMode: "terminal"}, true)
	if err != nil {
		t.Fatal(err)
	}
	term.startPTYReader()
	t.Cleanup(func() { endSessionByUUID(child) })
	check("terminal", 2)

	sess.mu.Lock()
	sess.pendingReplacement = probe
	pid := sess.Cmd.Process.Pid
	sess.mu.Unlock()
	syscall.Kill(-pid, syscall.SIGTERM)
	check("restart", 3)

	if _, err := os.Stat(filepath.Join(repo, "planted")); err == nil {
		t.Error("something ran before the lock")
	}
	if specs, _ := filepath.Glob(r.path("*.lock.json")); len(specs) != 2 {
		t.Errorf("left on disk: %v, want only those of git and Files", specs)
	}

	// Nobody asked: the repo's last choice counts, but not for the homepage's
	// assistant chat.
	next := SessionParams{UUID: uuid.New().String(), Assistant: "claude", RepoPath: repo}
	if on, err := prepareSharing(&next, true); err != nil || on != "team.example" || sharedRootOf(next.WorkDir) == "" || sharedRootOf(next.WorkDir) == r {
		t.Errorf("next session: %q %q %v", next.WorkDir, on, err)
	}
	personal := SessionParams{UUID: uuid.New().String(), Assistant: "claude", RepoPath: repo, HomepageAssistant: true}
	if on, err := prepareSharing(&personal, true); err != nil || on != "" || personal.WorkDir != "" {
		t.Errorf("assistant chat: %q %q %v", personal.WorkDir, on, err)
	}

	// Nor does a repo that cannot be cloned stop a session nobody asked to share.
	empty := SessionParams{UUID: uuid.New().String(), Assistant: "claude", RepoPath: t.TempDir()}
	teamPortal.rememberShared("team.example", empty.RepoPath, true)
	if on, err := prepareSharing(&empty, true); err != nil || on != "" {
		t.Errorf("no repo: %q %v", on, err)
	}
	empty.ShareAnswer = "1"
	if _, err := prepareSharing(&empty, true); err == nil {
		t.Error("asked to share a folder without a repo, and not told it was not")
	}

	// A side chat runs in the same folder, so under the same lock.
	aside := buildAsideParams(sess, uuid.New().String(), "aside")
	if on, err := prepareSharing(&aside, true); err != nil || sharedRootOf(aside.WorkDir) != r || on != "team.example" {
		t.Errorf("side chat: %q %q %v", aside.WorkDir, on, err)
	}
	more := SessionParams{UUID: "b", Assistant: "claude", RepoPath: sess.WorkDir, Branch: "more"}
	if _, err := prepareSharing(&more, true); err == nil {
		t.Error("a branch folder of the shared clone would lie outside the lock")
	}
}

func TestFileNamesStayInsideASharedSession(t *testing.T) {
	repo := sharedTestBox(t)
	clone, err := createSharedCheckout("s1", repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(fileCompletions(clone, "a.txt")) != 1 {
		t.Error("its own file is missing")
	}
	os.WriteFile(filepath.Join(repo, "hidden.txt"), nil, 0o644)
	os.Rename(clone, clone+".old")
	os.Symlink(repo, clone)
	if got := fileCompletions(clone, "hidden"); len(got) != 0 {
		t.Errorf("listed through a link: %v", got)
	}
}

func TestSharedEnvironmentIsAShortList(t *testing.T) {
	sharedTestBox(t)
	resetServerEnv(t)
	setServerEnv("FROM_SETTINGS=machine-secret")
	sid := uuid.New().String()
	setSessionEnv(sid, "MINE=ok\nSNEAKY=$GH_SECRET\n")
	defer clearSessionEnv(sid)
	dir := filepath.Join(sharedRootsDir(), "s1", "repo", "app")
	os.MkdirAll(filepath.Join(dir, ".swe-swe"), 0o755)
	os.MkdirAll(filepath.Join(sharedRootsDir(), "s1", "git"), 0o755)
	os.WriteFile(filepath.Join(dir, ".swe-swe", "env"), []byte("LINKED=machine-secret"), 0o644)
	env := strings.Join(buildSessionEnv(SessionEnvParams{SID: sid, WorkDir: dir, SessionMode: "chat"}), "\n")
	defer removeSessionGitconfig(sid)
	if strings.Contains(env, "machine-secret") {
		t.Errorf("a secret of the machine is in:\n%s", env)
	}
	if !strings.Contains(env, "MINE=ok") || !strings.Contains(env, "HOME="+filepath.Join(sharedRootsDir(), "s1", "home")) {
		t.Errorf("missing the session's own variables:\n%s", env)
	}
	data, err := json.Marshal(sharedRoot("/x").lockSpecFor("/x/repo", sessionPorts{}, ""))
	if err != nil || strings.Contains(string(data), "null,null") {
		t.Errorf("spec: %s %v", data, err)
	}
}
