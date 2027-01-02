# Configuration Reference

> For full command reference, examples, and build architecture, see [cli-commands-and-binary-management.md](cli-commands-and-binary-management.md).

## CLI Flags (`swe-swe init`)

```
Init Options:
  --project-directory PATH               Project directory (defaults to current directory)
  --previous-init-flags=reuse            Reapply saved configuration from previous init
  --previous-init-flags=ignore           Ignore saved configuration, use provided flags
  --runtime MODE                         Where the environment runs (default: container)
  --without-mcp                          MCP-less mode (--runtime=host only): no MCP config; the server runs
                                         an mcp-cli-proxy fleet and the agent uses the bundled `mcp` CLI
                                           container                     docker compose
                                           container-with-docker-socket  ...plus the host docker socket,
                                                                         letting agents run docker commands
                                           host                          no containers at all; runs on the
                                                                         host (Linux, or macOS experimentally)
  --ask [DIR]                            Interactive init; optional value overrides the metadata directory
  --metadata-dir DIR                     Override metadata directory
                                         (default: auto-derived in ~/.swe-swe/projects/)
  --agents AGENTS                        Comma-separated agents: claude,gemini,codex,aider,goose,opencode,pi
                                         (default: all)
  --exclude-agents AGENTS                Comma-separated agents to exclude
  --apt-get-install PACKAGES             Additional apt packages to install (comma or space separated)
  --npm-install PACKAGES                 Additional npm packages to install globally (comma or space separated)
  --with-slash-commands REPOS            Git repos to clone as slash commands for Claude/Codex/OpenCode
                                         Format: [alias@]<git-url> (space-separated)
  --with-skills REPOS                    Git repos to clone as agent skills
                                         Format: [alias@]<git-url> (space-separated)
  --ssl MODE                             SSL mode: 'no' (default), 'selfsign', 'selfsign@<host>',
                                         'letsencrypt@<domain>', or 'letsencrypt-staging@<domain>'
  --email EMAIL                          Email for Let's Encrypt certificate notifications (required with letsencrypt)
  --copy-home-paths PATHS                Comma-separated paths relative to $HOME to copy into container
                                         (e.g., .gitconfig,.ssh/config)
  --preview-ports RANGE                  App preview port range (default: 3000-3019)
  --public-ports RANGE                   Public (no-auth) port range (default: 5000-5019)
  --proxy-port-offset OFFSET             Offset added to app ports for per-session proxy ports
                                         (e.g., 3000 -> 23000) (default: 20000)
  --repos-dir DIR                        Host directory to mount at /repos for external repo clones
                                         (default: .swe-swe/repos in project)
  --terminal-font-size SIZE              Terminal font size in pixels (default: 14)
  --terminal-font-family FONT            Terminal font family (default: Menlo, Monaco, "Courier New", monospace)
  --status-bar-font-size SIZE            Status bar font size in pixels (default: 12)
  --status-bar-font-family FONT          Status bar font family (default: system sans-serif)
```

### Tunnel flags

Only meaningful together with `--tunnel-server-url`. See [Tunnel mode explained](tunnel-explained.md).

```
  --tunnel-server-url URL                Tunnel server URL (e.g. https://tunnel.example.com). The generated
                                         compose drops Traefik / Let's Encrypt / per-port entrypoints;
                                         swe-swe-server binds 127.0.0.1 only and supervises the
                                         swe-swe-tunnel client subprocess for inbound traffic
  --tunnel-unique LABEL                  Bare unique label for the tunnel registration; public hostname
                                         becomes <label>-tunnel.<server-suffix>. Baked into the compose as
                                         the default for SWE_TUNNEL_UNIQUE, which still overrides at runtime
  --tunnel-client-cert PATH              PEM-encoded mTLS client certificate to present to the tunnel server
  --tunnel-local-ports                   Also publish SWE_PORT and the preview / agent-chat / vnc / public
                                         port ranges on the host's 127.0.0.1, so the machine running
                                         `swe-swe up` can reach the containers directly. Host-loopback only
```

### Dockerless

`swe-swe init --runtime=host` initializes a host-native project: no containers, no
compose. The embedded `swe-swe-server` and helper binaries are written into
`.swe-swe/bin`, and `swe-swe up` then runs the server in the foreground on the
host (Ctrl-C stops it). Linux is the supported host; a macOS init works but is
experimental (the per-session credential broker and PTY recording are not yet
ported), so the proven Mac path is a Linux VM. Windows is refused. See
[dockerless.md](dockerless.md) and [dockerless-mac-vm.md](dockerless-mac-vm.md).

Flags that only describe the container image or the compose topology
(`--apt-get-install`, `--npm-install`, `--ssl`) do not apply in host mode.

`--tunnel-server-url`, `--tunnel-unique` and `--tunnel-client-cert` do apply.
`--tunnel-local-ports` does **not**: it exists to publish compose ports onto the
host's loopback, which host mode already binds directly. It is deliberately not
forwarded to `swe-swe-server`, which has no such flag and would exit 2 if given
it.

Host mode gives each selected agent swe-swe's MCP config at launch -- flags or
an env var for claude/opencode/gemini/pi, a PATH wrapper for codex -- so every
project is covered and no project file or home directory is touched. Goose has
no per-launch config option, so it gets none and `init`
says so. See [dockerless.md](dockerless.md#agent-mcp-config-host-side).

`--without-mcp` is host-mode only: it selects MCP-less mode, for hosts where the
agent's native MCP client is gated (a managed Claude Code that ignores project
`.mcp.json`, say). No MCP config is written; instead `swe-swe up` exports
`SWE_MCP_LESS=1`, `swe-swe-server` launches one `mcp-cli-proxy` per MCP server
per session, and the agent reaches every tool through the bundled `mcp` CLI over
unix sockets (`mcp -h` prints the same docs a native client would inject). The
server keeps a steering block in the session workDir's `CLAUDE.local.md` so
Claude knows the contract, and removes it again on a switch back to native MCP.
See [dockerless.md](dockerless.md#mcp-less-mode).

## Homepage Settings: tunnel secrets and environment variables

The homepage Settings window (gear icon) has two sections for values that
should not, or cannot, be baked in at boot -- an ephemeral host with no place
to keep secrets, say. Both take one `KEY=VALUE` per line, both can be
remembered in this browser for this address ("Remember on this device"), and a
remembered blob is re-applied on every page load. Neither is written to disk
on the server, and a saved pane collapses to a line count until you press Edit.

- **Tunnel secrets** -- `SWE_TUNNEL_SERVER_URL`, `SWE_TUNNEL_UNIQUE` and
  `SWE_TUNNEL_IDENTITY_KEY` (`base64 -w0 < identity.key`). Applying starts, or
  restarts, the swe-swe-tunnel client with those values. They stay in the
  server process: no session ever sees them (`SWE_TUNNEL_IDENTITY_KEY` is
  stripped from every session environment whichever way it arrived). The
  settings gear takes the colour of the client's state: amber (pulsing) while
  connecting or retrying, green once registered, red on failure, and its
  ordinary grey when no tunnel is configured. Hovering it names the state and
  the reason. It is one component, so the gear in a session header carries the
  same colour as the homepage's. The public
  `https://<port>.<unique>-tunnel.<suffix>/` link appears in this same pane
  with a Copy button. The same values still work as boot-time env or `init`
  flags.
- **Environment variables** -- exported to every session created afterwards
  (running sessions are unaffected). Ranks below a session's own Environment
  variables pane and below the checked-in `.swe-swe/env`. Reserved keys and
  the whole `SWE_TUNNEL_*` namespace are refused and reported back.

The two endpoints behind the panes, `POST /api/server/tunnel` and
`POST /api/server/env`, are cookie-gated.

## Environment Variables

### Host-side (set before `swe-swe up`)

| Variable | Description | Default |
|----------|-------------|---------|
| `SWE_SWE_PASSWORD` | Authentication password for all services | `changeme` |
| `SWE_SWE_AUTO_UPGRADE` | When set to any non-empty value, `swe-swe up` skips the "Upgrade? [y/N]" prompt if the CLI version is newer than the stored container config. It regenerates config with saved flags (`init --previous-init-flags=reuse`) and auto-injects `--build`. Used by the systemd unit in `deploy/digitalocean/` so remote hosts self-upgrade. | unset |
| `SWE_PORT` | External port | `1977` |
| `ANTHROPIC_API_KEY` | Claude API key (passed through automatically) | — |
| `OPENAI_API_KEY` | OpenAI API key for Codex (uncomment in docker-compose.yml) | — |
| `GEMINI_API_KEY` | Google Gemini API key (uncomment in docker-compose.yml) | — |
| `SWE_PUBLIC_PORTS` | Public port range override (default: `5000-5019`, must be within 5000-5999) | `5000-5019` |
| `SWE_PREVIEW_VHOST_SUFFIX` | Logical vhost suffix rewritten onto the upstream `Host` for App Preview host-demux (see [ADR-0045](adr/0045-preview-host-demux.md)). A preview label `app1-5000` proxies to `127.0.0.1:5000` with `Host: app1.<suffix>:5000`, so your compose traefik/nginx matches it as on a laptop. | `lvh.me` |
| `SWE_PREVIEW_REACH_DOMAIN` | Explicit browser-reachable wildcard domain for App Preview. When set it is the sole reach candidate the frontend probes (else it derives `lvh.me` plus the page's own hostname). Use a wildcard domain that resolves to the swe-swe machine *from the user's browser* (e.g. `<ip>.sslip.io`, or an admin-owned wildcard). Its first label is treated as the reach itself, not a vhost. | derived |
| `SWE_PUBLIC_HOSTNAME` | Wildcard apex this box is reached at, e.g. `example.com`, when `*.example.com` DNS points here. Every per-port pane is then served as `{port}.{this hostname}` on this server's ONE listening port, so no `swe-swe-tunnel` is needed (see [ADR-0046](adr/0046-wildcard-host-demux.md)). Plain http: a TLS-terminating proxy in front needs a wildcard certificate of its own. Mutually exclusive with `SWE_TUNNEL_SERVER_URL`. | unset (off) |
| `NODE_EXTRA_CA_CERTS` | Enterprise CA certificate path (auto-copied during init) | — |
| `SSL_CERT_FILE` | SSL certificate file path (auto-copied during init) | — |
| `NODE_EXTRA_CA_CERTS_BUNDLE` | Bundle of CA certificates (auto-copied during init) | — |

### Proxy command

These environment variables tune `swe-swe proxy` behavior:

| Variable | Description | Default |
|----------|-------------|---------|
| `PROXY_HEARTBEAT_STALE` | Duration before a client heartbeat is considered stale | `5s` |
| `PROXY_KILL_GRACE` | Grace period before force-killing a proxied process | `5s` |
| `PROXY_SHUTDOWN_GRACE` | Grace period for graceful shutdown on SIGINT/SIGTERM | `30s` |

## Config Files

After `swe-swe init`, editable files are generated in `$HOME/.swe-swe/projects/{sanitized-path}/`:

| File | Purpose |
|------|---------|
| `docker-compose.yml` | Service definitions — edit to uncomment API keys, add volumes, etc. |
| `Dockerfile` | Container image — edit to add custom build steps |

And in your project directory:

| File | Purpose |
|------|---------|
| `.swe-swe/` | Internal directory for certs, proxy scripts, and uploads |
| `.swe-swe/env` | Environment file sourced inside the container — see [.swe-swe/env](#sweswe-env) below |

Saved init flags are stored in `$HOME/.swe-swe/projects/{sanitized-path}/init.json` and can be reapplied with `--previous-init-flags=reuse`.

### Container-side (injected per session)

Each session gets these environment variables automatically:

| Variable | Description | Example |
|----------|-------------|---------|
| `PORT` | Preview app port (from `--preview-ports` range) | `3000` |
| `AGENT_CHAT_PORT` | Agent chat MCP port (`PORT` + 1000) | `4000` |
| `AGENT_CHAT_DISABLE` | Set to `1` for non-chat (terminal) sessions; unset for agent-chat sessions | `1` |
| `PUBLIC_PORT` | Public no-auth port (from `--public-ports` range) | `5000` |
| `SESSION_UUID` | Unique session identifier | `a1b2c3...` |

The `PUBLIC_PORT` is accessible externally without authentication, unlike `PORT` and `AGENT_CHAT_PORT` which are behind ForwardAuth. Use it for webhooks, public APIs, or shareable preview URLs that don't require login.

`AGENT_CHAT_DISABLE` controls the built-in `AskUserQuestion` guard hook that swe-swe installs into `~/.claude/settings.json`. That tool's multiple-choice menu renders only in the local terminal TUI, which is invisible to a user talking through the web chat UI -- calling it there hangs the agent forever. The hook therefore blocks `AskUserQuestion` (forcing the agent to ask via the agent-chat `send_message` tool) unless `AGENT_CHAT_DISABLE=1`:

| `AGENT_CHAT_DISABLE` | Behaviour |
|----------------------|-----------|
| `1` | Allow the built-in tool (the TUI is the real user surface) |
| unset | Block it, forcing `send_message` |
| `0`, `true`, anything else | Block it (only the literal `1` allows) |

swe-swe-server sets `AGENT_CHAT_DISABLE=1` for non-chat (terminal) sessions and leaves it unset for agent-chat sessions, so the fail-safe default in web chat is to block. Hooks are snapshotted at session start, so this env var (read at tool-call time) is the per-session knob.

A second guard blocks the built-in `Artifact` tool for the same class of reason: it publishes a page to claude.ai, which is not the surface a swe-swe user is looking at and sends workspace content off-box. A swe-swe session already has a viewer, so the block message spells out the local route: write the page to `mockups/<name>.html`, serve that directory on the session's `PORT` with whatever static server suits the project, and put a `http://localhost:<PORT>/<name>.html` link in the chat reply -- the chat UI intercepts localhost links and opens them in the App Preview pane instead of a new tab. The guard uses the same agent-chat gating (terminal TUI and plain `claude` runs are exempt); set `SWE_ALLOW_ARTIFACTS=1` (or `AGENT_CHAT_DISABLE=1`) to allow the built-in tool.

A third guard blocks `CronCreate`, Claude's own scheduler, for repeated jobs at a set hour and for reminders on another day: those jobs are gone when the session ends. The block message sends the agent to `/swe-swe:schedule` (see [Scheduled jobs](scheduled-jobs.md)). Reminders for today and `/loop` every few minutes or hours still work; set `SWE_ALLOW_CRONCREATE=1` to allow everything.

<a id="sweswe-env"></a>
### .swe-swe/env

Drop a `.swe-swe/env` file at the root of your workspace to set per-project environment variables. The file is read in two complementary places:

1. **Agent processes** (Codex, Claude, Gemini, Goose, etc.): swe-swe-server's `loadEnvFile` parses the file as `KEY=VALUE` lines and merges entries into the agent process's environment via `execve`. `$VAR` and `${VAR}` references are expanded against the parent server's env.
2. **Login shells** (the right-side "Terminal" tab Shell session, plus any `bash -l` you spawn manually): `/etc/profile.d/zz-swe-swe-env.sh` reads the same file with the same rules and exports each entry. It reads the file as plain data and never runs it as shell code. This is required because `bash -l` sources `/etc/profile`, which on Debian unconditionally resets `PATH` — without this re-application, any `PATH=...` line in `.swe-swe/env` would be silently clobbered for login shells.

**Format rules** (both readers follow them identically):

- One `KEY=value` per line; the value is everything after the first `=`, with surrounding whitespace trimmed.
- Lines starting with `#` and blank lines are ignored.
- `$VAR` / `${VAR}` references are expanded (against earlier lines, then the environment).
- Values are **literal**: do not quote them. `MSG="hello world"` sets `MSG` to `"hello world"` including the quote characters. Spaces, `&`, `;` and backticks are kept as-is and never executed, so `SAS=sv=1&sig=a b` works unquoted.
- No `export` prefix; every entry is exported automatically.

**Example:**

```
# Add Go to PATH for both the agent and the Terminal tab
PATH=/usr/local/go/bin:$PATH

# API keys for whatever the agent calls out to
OPENAI_API_KEY=sk-...
DATABASE_URL=postgres://localhost/myapp
```

The file is read at session start. To pick up changes, end and restart the session.

**Migration note:** Earlier swe-swe versions used `swe-swe/env`. swe-swe-server now auto-renames `swe-swe/env` to `.swe-swe/env` on the next session prepare, so existing workspaces self-heal without user action.

### Chat-log archiving (AGENT_CHAT_EXPORT_DIR)

Chat sessions default `AGENT_CHAT_EXPORT_DIR` to `{workDir}/agent-chats`, which makes agent-chat (>= 0.8.14) stream a markdown archive of the conversation — with screenshots and other attachments copied into `agent-chats/assets/` — into the repo as the chat progresses. Nothing is ever committed automatically; the export sits in the working tree.

The default is presence-checked, so any user-set value wins:

- **Opt out per workspace**: an `AGENT_CHAT_EXPORT_DIR=` line (empty value) in `.swe-swe/env`. Check it in to make it team policy.
- **Opt out per session**: untick "Archive chat log into repo" in the new-session dialog, or add the empty line to the Settings panel env textarea.
- **Opt out mid-session**: ask the agent to call agent-chat's `chatlog_optout` tool (stops the export and deletes this session's file).
- **Relocate**: set the var to a different path. It must stay inside the session's working directory — a path that escapes it disables the export **silently** (agent-chat logs a warning to its own stderr; nothing appears in the chat). If "nothing is being archived", check this first.

Merge conflicts in `agent-chats/index.html` need no manual resolution: accept either side; the next export regenerates it from the `*.md` files.

### Upload size limit (SWE_SWE_UPLOAD_MAX_MB)

`SWE_SWE_UPLOAD_MAX_MB` caps the size of one uploaded file, in megabytes (decimals allowed). Unset, empty, or `0` means no limit, which is the default. Set it in `.swe-swe/env` or the Settings panel env textarea; it applies to sessions started afterwards.

- **Terminal paperclip / drag-drop**: the page refuses a too-large file before sending it, and the server checks again. Files are streamed to disk in 1 MB pieces, so a large upload does not sit in server memory.
- **Agent Chat paperclip / paste**: chat sessions copy the value to agent-chat's own `AGENT_CHAT_UPLOAD_MAX_MB`, unless that is already set (an explicit `AGENT_CHAT_UPLOAD_MAX_MB` wins). The file chip shows the reason, e.g. "too large (65.2 MB); limit is 50.0 MB". Requires an agent-chat release with this setting; older agent-chat has a fixed 50 MB cap.

Terminal uploads land in `.swe-swe/uploads/`. For `/workspace` sessions in the container that folder is a Docker-managed volume on disk (emptied at each container start, so uploads are temporary); sessions in other directories write into that directory's own `.swe-swe/uploads/`.

## Runtime

### YOLO Mode

YOLO mode allows agents to auto-approve actions without user confirmation. Toggle it via:

- **Status bar**: Click the "Connected" text (changes to "YOLO" when active)
- **Settings panel**: Use the YOLO toggle switch

When toggled, the agent restarts with the appropriate YOLO flag. The status bar shows "YOLO" with a border indicator when active.
