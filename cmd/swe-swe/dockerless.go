package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// dockerlessMarkerFile names the sentinel inside the metadata dir that marks a
// project as host-native. `swe-swe up` reads it to decide between exec-ing the
// dumped swe-swe-server and shelling out to docker compose.
const dockerlessMarkerFile = "mode"

// writeDockerlessMarker records that the project at sweDir is dockerless.
func writeDockerlessMarker(sweDir string) error {
	if err := os.MkdirAll(sweDir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sweDir, dockerlessMarkerFile), []byte("dockerless\n"), 0644)
}

// clearDockerlessMarker removes the dockerless mode marker so `swe-swe up`
// goes back to docker compose. A docker-mode init must call this: the marker
// is checked before anything else, so leaving it behind after a
// dockerless -> docker re-init locks the project out of compose mode.
// Missing file is fine (already cleared).
func clearDockerlessMarker(sweDir string) error {
	err := os.Remove(filepath.Join(sweDir, dockerlessMarkerFile))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// isDockerlessProject reports whether sweDir holds a dockerless mode marker.
// Missing dir/file or any read error reports false (treat as compose mode).
func isDockerlessProject(sweDir string) bool {
	data, err := os.ReadFile(filepath.Join(sweDir, dockerlessMarkerFile))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(data)) == "dockerless"
}

// dockerlessGOOSGuard reports whether a dockerless init is allowed for the
// given GOOS. The embedded payload binaries are static-Linux only (Phase 1),
// and the server still relies on two Linux-only couplings -- the abstract
// unix socket `@swe-swe-broker` and util-linux `script -T/-I/-O` recording
// flags -- so dumping them on macOS/Windows would produce a broken setup.
// Mac-native dockerless (darwin binaries + portable couplings) is Phase 6.
func dockerlessGOOSGuard(goos string) error {
	switch goos {
	case "linux":
		return nil
	case "darwin":
		// macOS is supported but the runtime ports are still in progress
		// (Phase 6): the per-session credential broker and PTY recording are
		// Linux-specific and degrade on darwin -- see dockerlessDarwinWarning.
		return nil
	default:
		return fmt.Errorf("swe-swe init --dockerless supports Linux and macOS hosts (this is a %s build); use Docker mode here", goos)
	}
}

// dockerlessDarwinWarning is printed on a macOS dockerless init so the user
// knows which subsystems are not yet ported (Phase 6).
const dockerlessDarwinWarning = "Note: macOS dockerless is experimental. The per-session git credential " +
	"broker and PTY session recording are not yet ported to macOS and will be " +
	"inactive; all six tabs otherwise work. Track: tasks/2026-06-27-dockerless-single-binary.md (Phase 6)."

// executeDockerlessInit performs a host-native (no-Docker) init: it dumps the
// embedded binaries into the metadata dir, writes the mode marker + project
// records that `swe-swe list`/`up` rely on, and prints next steps. It does NOT
// generate a Dockerfile or compose file. The GOOS guard in handleInit has
// already rejected non-Linux callers before we get here.
func executeDockerlessInit(absPath, sweDir string, config InitConfig) {
	if err := os.MkdirAll(sweDir, 0755); err != nil {
		log.Fatalf("Failed to create metadata directory: %v", err)
	}
	config.HostUID = os.Getuid()
	config.HostGID = os.Getgid()

	// Dump the prebuilt host-native binaries (server + helpers) into the
	// metadata dir's bin/, which `swe-swe up` puts on PATH and exec's.
	binDir := filepath.Join(sweDir, "bin")
	if err := extractDockerlessBinaries(binDir, runtime.GOOS, runtime.GOARCH); err != nil {
		log.Fatalf("Failed to extract dockerless binaries: %v", err)
	}
	fmt.Printf("Extracted %d host-native binaries to %s\n", len(dockerlessBinaries), binDir)
	if runtime.GOOS == "darwin" {
		fmt.Println(dockerlessDarwinWarning)
	}

	// Emit the swe-swe-open shim + xdg-open/open/... symlinks into bin/ so the
	// agent's URL-open habits route into the Preview pane (entrypoint.sh does
	// this in the container).
	if err := writeDockerlessOpenShim(binDir); err != nil {
		log.Fatalf("Failed to write swe-swe-open shim: %v", err)
	}

	// Agent config (MCP servers + Claude hook guards) goes into
	// sweDir/agent-config, never into the project: the server passes it to
	// each agent at launch, so new projects, clones and worktrees are covered
	// too (see host_agent_config.go). `swe-swe up` rebuilds it every boot.
	if err := setUpHostAgentConfig(sweDir, absPath, config.Agents, config.WithoutMCP); err != nil {
		log.Fatalf("Failed to set up agent config: %v", err)
	}
	if config.WithoutMCP {
		fmt.Println("MCP-less mode: no agent MCP config; the agent reaches tools through the `mcp` CLI")
	} else if unsupported := agentsWithoutHostMCPConfig(config.Agents); len(unsupported) > 0 {
		fmt.Printf("No host-side MCP config for %s (no per-launch config option); it reaches tools through the `mcp` CLI if you re-init with --without-mcp\n", strings.Join(unsupported, ", "))
	}
	fmt.Printf("Wrote agent config (MCP servers, Claude hook guards) to %s\n", hostAgentConfigDir(sweDir))

	// The container gets the bundled /swe-swe: commands from the docker init
	// path, which seeds the mounted home. A dockerless agent runs as the host
	// user, so seed the host user's own home; without this no /swe-swe:
	// command existed at all.
	if dir, err := installDockerlessSlashCommands(config.Agents); err != nil {
		log.Fatalf("Failed to install bundled slash commands: %v", err)
	} else {
		fmt.Printf("Installed bundled /swe-swe: commands into %s\n", dir)
	}

	if err := writeDockerlessMarker(sweDir); err != nil {
		log.Fatalf("Failed to write dockerless marker: %v", err)
	}

	// Record the project path (used by `swe-swe list`) and save config so
	// `swe-swe up` can detect the CLI-vs-config version skew.
	if err := os.WriteFile(filepath.Join(sweDir, ".path"), []byte(absPath), 0644); err != nil {
		log.Fatalf("Failed to write path file: %v", err)
	}
	if err := saveInitConfig(sweDir, config); err != nil {
		log.Fatalf("Failed to save init config: %v", err)
	}

	fmt.Printf("\nInitialized dockerless swe-swe project at %s\n", absPath)
	fmt.Printf("View all projects: swe-swe list\n")
	fmt.Printf("Next: cd %s && swe-swe up\n", absPath)
}

// installDockerlessSlashCommands seeds the bundled slash commands into the
// host user's home (the agent's real $HOME in dockerless mode) and returns
// the canonical store it wrote. Only the chosen agents' command dirs are
// touched, since this is the user's real home. Agent dirs that already hold
// user-owned files are preserved by ensureRelativeSymlink.
func installDockerlessSlashCommands(agents []string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding home directory: %w", err)
	}
	if agents == nil {
		agents = []string{}
	}
	if err := installBundledSlashCommandsFor(home, agents); err != nil {
		return "", err
	}
	return filepath.Join(home, ".swe-swe", "commands"), nil
}

// dockerlessServerInvocation builds the command to run the dumped server for a
// dockerless project: the server binary path, its args (project as working
// dir, loopback bind on the chosen port), and the environment with the dumped
// bin/ prepended to PATH so the git credential/signing helpers resolve.
// mcpLess exports SWE_MCP_LESS=1 so the server runs the mcp-cli-proxy fleet
// per session (the `mcp` + `mcp-cli-proxy` binaries resolve via that same
// PATH entry). Pure
// for testability; the actual exec lives in handleDockerlessCommand.
// mcpApps (init --with-mcp-apps) exports SWE_MCP_APPS=1 so each proxy runs
// with --advertise-ui; it only means something alongside mcpLess, so it is
// dropped otherwise.
func dockerlessServerInvocation(sweDir, absPath, port string, baseEnv []string, tunnel tunnelConfig, mcpLess bool, singlePort bool, mcpApps bool) (bin string, args, env []string) {
	binDir := filepath.Join(sweDir, "bin")
	bin = filepath.Join(binDir, "swe-swe-server")
	// Host-native paths: the project is the workspace; the dumped sweDir is
	// the .swe-swe home (sweDir/bin holds the helpers + swe-swe-open shim);
	// worktrees/repos live under sweDir. Loopback bind = no LAN exposure
	// (also exactly what tunnel mode wants: the tunnel client dials loopback).
	args = []string{
		"-working-directory", absPath,
		"-workspace", absPath,
		"-swe-home", sweDir,
		"-worktrees", filepath.Join(sweDir, "worktrees"),
		"-repos", filepath.Join(sweDir, "repos"),
		"-bind", "127.0.0.1:" + port,
	}
	// Single-port mode: there is no compose file here to bake the setting
	// into, so `swe-swe up` carries what `swe-swe init --single-port` recorded.
	// The server then binds no per-session proxy listener and serves every
	// pane from this one, which is the whole of the mode on a host-native box
	// (nothing was publishing ports in the first place).
	if singlePort {
		args = append(args, "-single-port")
	}
	// Tunnel mode (no Docker): point the server at the embedded tunnel client
	// dumped into bin/ and pass through the saved tunnel config.
	if tunnel.serverURL != "" {
		args = append(args,
			"-tunnel-server-url", tunnel.serverURL,
			"-tunnel-bin", filepath.Join(binDir, "swe-swe-tunnel"),
		)
		if tunnel.clientCert != "" {
			args = append(args, "-tunnel-client-cert", tunnel.clientCert)
		}
		// NOTE: --tunnel-local-ports is deliberately NOT forwarded. It is a
		// compose-level concept (publish the container's listeners on the
		// host loopback); swe-swe-server has no such flag, and passing it
		// made the server exit 2 with a usage dump on every dockerless
		// tunnel boot. Dockerless already binds the host loopback directly,
		// so local access needs no extra wiring.
	}

	env = make([]string, 0, len(baseEnv)+2)
	pathSet := false
	for _, e := range baseEnv {
		if strings.HasPrefix(e, "PATH=") {
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+strings.TrimPrefix(e, "PATH="))
			pathSet = true
			continue
		}
		env = append(env, e)
	}
	if !pathSet {
		env = append(env, "PATH="+binDir)
	}
	// The swe-swe-open shim (and other per-session wiring) reads
	// SWE_SERVER_PORT; the server passes it through to sessions. In the
	// container the entrypoint exports it; here `swe-swe up` does.
	env = append(env, "SWE_SERVER_PORT="+port)
	// SWE_RUNTIME=host tells the server its agent wiring is project-scoped
	// (.mcp.json etc., never ~/.claude.json), so every workspace it prepares
	// (new project, clone) needs that wiring copied in from this one.
	env = append(env, "SWE_RUNTIME=host")
	if mcpLess {
		env = append(env, "SWE_MCP_LESS=1")
		if mcpApps {
			env = append(env, "SWE_MCP_APPS=1")
		}
	}
	return bin, args, env
}

// dockerlessOpenShimNames are the browser-launcher command names symlinked to
// swe-swe-open so an agent's `xdg-open`/`open`/etc. route URLs to the Preview
// pane (mirrors entrypoint.sh).
var dockerlessOpenShimNames = []string{"xdg-open", "open", "x-www-browser", "www-browser", "sensible-browser"}

// dockerlessOpenShim is the swe-swe-open script: it POSTs the URL to the
// per-session preview reverse-proxy so links open in the Preview pane. It
// reads SWE_SERVER_PORT/SESSION_UUID/MCP_AUTH_KEY from the session env the
// server sets. Identical in spirit to the entrypoint.sh heredoc.
const dockerlessOpenShim = `#!/bin/sh
URL="${1:-}"
[ -z "$URL" ] && exit 0
# Mirror the browser UI: localhost URLs and bare paths load in the Preview
# pane; any other URL raises the link banner (it cannot render in an iframe).
case "$URL" in
    *://localhost|*://localhost[:/?#]*|*://127.0.0.1|*://127.0.0.1[:/?#]*) DEST="Preview" ;;
    *://*) DEST="Link banner" ;;
    *) DEST="Preview" ;;
esac
if curl -sf --max-time 5 "http://localhost:$SWE_SERVER_PORT/proxy/${SESSION_UUID}/preview/__agent-reverse-proxy-debug__/open?url=$(printf '%s' "$URL" | jq -sRr @uri)&key=$MCP_AUTH_KEY" >/dev/null 2>&1; then
    echo "-> $DEST: $URL" >&2
else
    echo "swe-swe-open: could not reach swe-swe server; open this URL yourself: $URL" >&2
    exit 1
fi
`

// writeDockerlessOpenShim writes swe-swe-open (0755) into binDir and creates
// the xdg-open/open/... symlinks pointing at it. Existing symlinks are
// replaced so re-init is idempotent.
func writeDockerlessOpenShim(binDir string) error {
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", binDir, err)
	}
	shim := filepath.Join(binDir, "swe-swe-open")
	if err := os.WriteFile(shim, []byte(dockerlessOpenShim), 0755); err != nil {
		return fmt.Errorf("write swe-swe-open: %w", err)
	}
	if err := os.Chmod(shim, 0755); err != nil {
		return fmt.Errorf("chmod swe-swe-open: %w", err)
	}
	for _, name := range dockerlessOpenShimNames {
		link := filepath.Join(binDir, name)
		_ = os.Remove(link)
		if err := os.Symlink("swe-swe-open", link); err != nil {
			return fmt.Errorf("symlink %s: %w", name, err)
		}
	}
	return nil
}

// tunnelConfig carries the dockerless tunnel settings from init.json through
// to the server flags. Zero value (empty serverURL) = tunnel disabled.
// TunnelLocalPorts from init.json is intentionally absent: it only affects
// compose port publishing, never server flags (see dockerlessServerInvocation).
type tunnelConfig struct {
	serverURL  string
	clientCert string
}

// loadDockerlessTunnelConfig reads the saved tunnel settings for a dockerless
// project. Missing/unreadable config = tunnel disabled (zero value).
func loadDockerlessTunnelConfig(sweDir string) tunnelConfig {
	cfg, err := loadInitConfig(sweDir)
	if err != nil {
		return tunnelConfig{}
	}
	return tunnelConfig{
		serverURL:  cfg.TunnelServerURL,
		clientCert: cfg.TunnelClientCert,
	}
}

// loadDockerlessMCPLess reports whether the dockerless project was initialized
// with --without-mcp. Missing/unreadable config = native MCP (false).
// loadDockerlessSinglePort reads back what `swe-swe init --single-port`
// recorded, so `swe-swe up` -- a separate process -- passes it on.
func loadDockerlessSinglePort(sweDir string) bool {
	cfg, err := loadInitConfig(sweDir)
	if err != nil {
		return false
	}
	return cfg.SinglePort
}

// loadDockerlessMCPApps reads back `swe-swe init --with-mcp-apps`. Missing or
// unreadable config = off.
func loadDockerlessMCPApps(sweDir string) bool {
	cfg, err := loadInitConfig(sweDir)
	if err != nil {
		return false
	}
	return cfg.WithMCPApps
}

func loadDockerlessMCPLess(sweDir string) bool {
	cfg, err := loadInitConfig(sweDir)
	if err != nil {
		return false
	}
	return cfg.WithoutMCP
}

// handleDockerlessCommand is the dockerless counterpart to the docker-compose
// passthrough: it runs the dumped server directly instead of `docker compose`.
// Supports `up [--open]` (foreground) and `down`.
func handleDockerlessCommand(command, sweDir, absPath string, args []string) {
	open := false
	var rest []string
	for _, a := range args {
		if a == "--open" {
			open = true
			continue
		}
		rest = append(rest, a)
	}

	switch command {
	case "up":
		port := dockerlessPort(os.Getenv)
		tunnel := loadDockerlessTunnelConfig(sweDir)
		mcpLess := loadDockerlessMCPLess(sweDir)
		mcpApps := loadDockerlessMCPApps(sweDir)
		singlePort := loadDockerlessSinglePort(sweDir)
		bin, sargs, env := dockerlessServerInvocation(sweDir, absPath, port, os.Environ(), tunnel, mcpLess, singlePort, mcpApps)
		if tunnel.serverURL != "" {
			fmt.Printf("Tunnel mode: connecting via %s\n", tunnel.serverURL)
		}
		if mcpLess {
			fmt.Println("MCP-less mode: agents reach tools through the `mcp` CLI (server-launched proxy fleet)")
			if mcpApps {
				fmt.Println("MCP Apps: proxies tell MCP servers they can show pages (--with-mcp-apps)")
			}
		}
		if singlePort {
			fmt.Println("Single-port mode: every pane is served from this one listener; no per-session proxy ports are opened")
		}
		// Run the server this swe-swe carries, not whichever one init
		// dumped back when the project was set up.
		if n, err := refreshDockerlessBinaries(filepath.Dir(bin), runtime.GOOS, runtime.GOARCH); err != nil {
			log.Printf("Warning: could not update the host-native binaries in %s: %v", filepath.Dir(bin), err)
		} else if n > 0 {
			fmt.Printf("Updated %d host-native binaries in %s to this swe-swe's versions\n", n, filepath.Dir(bin))
		}
		// Rebuild the agent config every boot: it follows this swe-swe's MCP
		// server list, and moves an older init's project files out of the
		// project (see host_agent_config.go).
		if cfg, err := loadInitConfig(sweDir); err != nil {
			log.Printf("Warning: could not read init config; agent config not refreshed: %v", err)
		} else {
			if err := setUpHostAgentConfig(sweDir, absPath, cfg.Agents, cfg.WithoutMCP); err != nil {
				log.Printf("Warning: %v", err)
			}
			// Re-seed every boot so an upgraded swe-swe's commands reach the
			// agent, matching the container, which re-seeds on every init.
			if _, err := installDockerlessSlashCommands(cfg.Agents); err != nil {
				log.Printf("Warning: could not refresh bundled /swe-swe: commands: %v", err)
			}
		}
		// Re-seed every boot so an upgraded swe-swe's commands reach the
		// agent, matching the container, which re-seeds on every init.
		if _, err := os.Stat(bin); err != nil {
			log.Fatalf("dockerless server not found at %s -- re-run `swe-swe init --dockerless`: %v", bin, err)
		}
		sargs = append(sargs, rest...)
		url := fmt.Sprintf("http://127.0.0.1:%s/", port)
		fmt.Printf("Starting dockerless swe-swe at %s (Ctrl-C to stop)\n", url)
		if open {
			go openBrowserWhenReady(url, net.JoinHostPort("127.0.0.1", port))
		}
		cmd := exec.Command(bin, sargs...)
		cmd.Env = env
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				os.Exit(ee.ExitCode())
			}
			log.Fatalf("swe-swe-server: %v", err)
		}
	case "down":
		fmt.Println("Dockerless swe-swe runs in the foreground; stop it with Ctrl-C in the terminal running `swe-swe up`.")
	case "build", "pull":
		// Dockerless has no images to build or pull -- the server binary is
		// dumped at init time. Treat these as successful no-ops so deploy/boot
		// loops written for docker mode (which do `build` then `up`) don't
		// abort here before reaching `up`.
		fmt.Printf("`swe-swe %s` is a no-op in dockerless mode (nothing to build/pull; run `swe-swe up`).\n", command)
	default:
		log.Fatalf("`swe-swe %s` is not supported in dockerless mode (use: `swe-swe up [--open]` or `swe-swe down`)", command)
	}
}

// openBrowserWhenReady waits for the server to accept connections on addr, then
// best-effort opens the URL in the host browser. Errors are non-fatal.
func openBrowserWhenReady(url, addr string) {
	for i := 0; i < 100; i++ {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			_ = exec.Command("xdg-open", url).Start()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// dockerlessPort returns the port the dockerless server should bind, honoring
// SWE_PORT/PORT from the environment and defaulting to 1977.
func dockerlessPort(getenv func(string) string) string {
	for _, k := range []string{"SWE_PORT", "PORT"} {
		if v := getenv(k); v != "" {
			return v
		}
	}
	return "1977"
}

// writeDockerlessHooks installs the Claude hook guards that the container
// entrypoint writes into ~/.claude on every boot. On a host we must NOT touch
// the user's global ~/.claude/settings.json -- the guards would leak into
// their unrelated claude sessions -- so the scripts go into the swe-swe
// metadata dir and the wiring into the PROJECT's .claude/settings.local.json
// (machine-local by convention, so the absolute script paths never get
// committed). Merge is idempotent: prior swe-swe entries are dropped and
// re-appended; every other key and hook entry is preserved. The guard scripts
// self-exempt sessions without an agent-chat channel, so host TUI runs are
// unaffected even though the hooks are installed.
// artifactGuardMatcher is every tool that publishes to claude.ai: the built-in
// Artifact tool (plus ArtifactComments/ArtifactData) and the claude.ai Docs
// MCP connector, whose tools are named mcp__claude_ai_Claude_Docs__<verb>.
// Keep in sync with the matcher in templates/host/entrypoint.sh.
const artifactGuardMatcher = "Artifact|mcp__claude_ai_Claude_Docs__.*"

// The chat wake helper (hook-scripts/swe-swe-chat-wake.sh) runs in the
// background after each of these events, for up to chatWakeTimeout seconds: 14
// days. Claude Code keeps hook time limits in milliseconds in a 32-bit timer,
// so about 24 days is the most it can count.
// Keep in sync with templates/host/entrypoint.sh.
const (
	chatWakeTimeout     = 1209600
	chatWakeToolMatcher = "mcp__swe-swe-agent-chat__check_messages"
)

func writeDockerlessHooks(projectDir, sweDir string) error {
	return writeDockerlessHooksTo(filepath.Join(projectDir, ".claude", "settings.local.json"), sweDir)
}

// writeDockerlessHooksTo writes the guard scripts into sweDir/hooks and merges
// their wiring into the Claude settings file at settingsPath.
func writeDockerlessHooksTo(settingsPath, sweDir string) error {
	hooksDir := filepath.Join(sweDir, "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return fmt.Errorf("hooks dir: %w", err)
	}
	stopPath := filepath.Join(hooksDir, "swe-swe-stop-guard.sh")
	askPath := filepath.Join(hooksDir, "swe-swe-ask-guard.sh")
	artifactPath := filepath.Join(hooksDir, "swe-swe-artifact-guard.sh")
	schedulePath := filepath.Join(hooksDir, "swe-swe-schedule-guard.sh")
	wakePath := filepath.Join(hooksDir, "swe-swe-chat-wake.sh")
	if err := os.WriteFile(stopPath, []byte(stopGuardScript), 0o755); err != nil {
		return fmt.Errorf("write stop guard: %w", err)
	}
	if err := os.WriteFile(askPath, []byte(askGuardScript), 0o755); err != nil {
		return fmt.Errorf("write ask guard: %w", err)
	}
	if err := os.WriteFile(artifactPath, []byte(artifactGuardScript), 0o755); err != nil {
		return fmt.Errorf("write artifact guard: %w", err)
	}
	if err := os.WriteFile(schedulePath, []byte(scheduleGuardScript), 0o755); err != nil {
		return fmt.Errorf("write schedule guard: %w", err)
	}
	if err := os.WriteFile(wakePath, []byte(chatWakeScript), 0o755); err != nil {
		return fmt.Errorf("write chat wake: %w", err)
	}

	root := map[string]any{}
	if b, err := os.ReadFile(settingsPath); err == nil {
		// Invalid JSON starts fresh, mirroring the entrypoint's jq fallback.
		if json.Unmarshal(b, &root) != nil {
			root = map[string]any{}
		}
	}
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	cmdEntry := func(matcher, cmd string) map[string]any {
		e := map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": cmd}},
		}
		if matcher != "" {
			e["matcher"] = matcher
		}
		return e
	}
	// Drop any prior swe-swe guard entries so re-init never duplicates.
	keep := func(list []any, ours func(map[string]any) bool) []any {
		var out []any
		for _, item := range list {
			if m, ok := item.(map[string]any); ok && ours(m) {
				continue
			}
			out = append(out, item)
		}
		return out
	}
	pre, _ := hooks["PreToolUse"].([]any)
	pre = keep(pre, func(m map[string]any) bool {
		return m["matcher"] == "AskUserQuestion" || m["matcher"] == "Artifact" ||
			m["matcher"] == artifactGuardMatcher ||
			strings.Contains(fmt.Sprint(m["hooks"]), "swe-swe-artifact-guard") ||
			strings.Contains(fmt.Sprint(m["hooks"]), "swe-swe-schedule-guard")
	})
	hooks["PreToolUse"] = append(pre, cmdEntry("AskUserQuestion", askPath), cmdEntry(artifactGuardMatcher, artifactPath),
		cmdEntry("CronCreate", schedulePath))
	stop, _ := hooks["Stop"].([]any)
	stop = keep(stop, func(m map[string]any) bool {
		return strings.Contains(fmt.Sprint(m["hooks"]), "swe-swe-stop-guard")
	})
	hooks["Stop"] = append(stop, cmdEntry("", stopPath))
	for _, on := range []struct{ event, matcher string }{
		{"SessionStart", ""}, {"PostToolUse", chatWakeToolMatcher}, {"Stop", ""},
	} {
		list, _ := hooks[on.event].([]any)
		list = keep(list, func(m map[string]any) bool {
			return strings.Contains(fmt.Sprint(m["hooks"]), "swe-swe-chat-wake")
		})
		entry := cmdEntry(on.matcher, wakePath)
		cmd := entry["hooks"].([]any)[0].(map[string]any)
		cmd["asyncRewake"] = true
		cmd["timeout"] = chatWakeTimeout
		hooks[on.event] = append(list, entry)
	}
	root["hooks"] = hooks

	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		return fmt.Errorf("settings dir: %w", err)
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings.local.json: %w", err)
	}
	return os.WriteFile(settingsPath, append(data, '\n'), 0o644)
}

// refreshDockerlessBinaries brings the binaries `swe-swe init` dumped into
// destDir in line with the ones this swe-swe carries, rewriting only those
// that differ or are missing, and returns how many it rewrote.
//
// `swe-swe up` runs the dumped server, and init is the only thing that dumped
// it. Installing a newer swe-swe and re-running init stops at "Project
// already initialized", so a box kept serving the release it was first set
// up with while every upgrade looked installed. Each file is written beside
// the old one and renamed over it, so a server still running from the old
// file is not disturbed.
func refreshDockerlessBinaries(destDir, goos, goarch string) (int, error) {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return 0, fmt.Errorf("create %s: %w", destDir, err)
	}
	srcDir := dockerlessPayloadBinDir(goos, goarch)
	n := 0
	for _, name := range dockerlessBinaries {
		data, err := dockerlessPayload.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			return n, fmt.Errorf("read embedded %s: %w", name, err)
		}
		dst := filepath.Join(destDir, name)
		if cur, err := os.ReadFile(dst); err == nil && bytes.Equal(cur, data) {
			continue
		}
		tmp := dst + ".new"
		if err := os.WriteFile(tmp, data, 0755); err != nil {
			return n, fmt.Errorf("write %s: %w", tmp, err)
		}
		if err := os.Chmod(tmp, 0755); err != nil {
			return n, fmt.Errorf("chmod %s: %w", tmp, err)
		}
		if err := os.Rename(tmp, dst); err != nil {
			return n, fmt.Errorf("replace %s: %w", dst, err)
		}
		n++
	}
	return n, nil
}

// extractDockerlessBinaries writes the embedded static-Linux binaries for the
// given GOARCH into destDir, each as an executable (0755) file. destDir is
// created if missing. embed.FS strips the executable bit, so we restore it.
func extractDockerlessBinaries(destDir, goos, goarch string) error {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("create %s: %w", destDir, err)
	}
	srcDir := dockerlessPayloadBinDir(goos, goarch)
	for _, name := range dockerlessBinaries {
		data, err := dockerlessPayload.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			return fmt.Errorf("read embedded %s (is the %s/%s payload built? run `make dockerless-payload` on this host): %w", name, goos, goarch, err)
		}
		dst := filepath.Join(destDir, name)
		if err := os.WriteFile(dst, data, 0755); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
		// WriteFile honors the mode only on creation; force it in case the
		// file pre-existed with a different mode (re-init).
		if err := os.Chmod(dst, 0755); err != nil {
			return fmt.Errorf("chmod %s: %w", dst, err)
		}
	}
	return nil
}
