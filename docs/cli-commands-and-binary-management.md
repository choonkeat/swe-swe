# CLI Commands and Build Architecture

> **Note**: For a quick-start overview, see the [README](../README.md). For configuration options (flags, environment variables, config files), see [configuration.md](configuration.md).

This document describes the swe-swe CLI commands and how the swe-swe-server is built and deployed.

## Quick Summary

**Native Commands:**
- `swe-swe init [options]` — Initialize a new swe-swe project
- `swe-swe list` — List all initialized projects (auto-prunes stale ones)
- `swe-swe proxy <command>` — Proxy host commands to containers with real-time streaming

**Docker Compose Pass-through:**
All other commands are passed directly to `docker compose` with the project's configuration:
- `swe-swe up [services...]` — Start the environment (or specific services)
- `swe-swe down [services...]` — Stop the environment (or specific services)
- `swe-swe build [services...]` — Force a fresh Docker image rebuild
- `swe-swe ps` — List running containers
- `swe-swe logs [-f] [service]` — View container logs
- `swe-swe exec <service> <cmd>` — Execute command in container
- Any other docker compose command...

**Dockerless projects are the exception.** If the project was initialized with
`swe-swe init --runtime=host` there is no compose file, so nothing is passed to
`docker compose`. Instead:
- `swe-swe up [--open] [server flags...]` -- runs `.swe-swe/bin/swe-swe-server`
  directly on the host, in the **foreground**. Ctrl-C stops it. `--open` opens a
  browser once the server accepts connections; every other argument is forwarded
  verbatim to `swe-swe-server`.
- `swe-swe down` -- prints a reminder that the server is a foreground process.
- Everything else (`build`, `ps`, `logs`, `exec`, ...) exits with an error: there
  are no containers to act on.

See [dockerless.md](dockerless.md) for the full dockerless setup.

## Service Targeting

Pass-through commands `up`, `down`, and `build` support targeting specific services:

```bash
# Target specific services
swe-swe up swe-swe                   # Start only the swe-swe container
swe-swe build swe-swe                # Rebuild only the swe-swe image

# No service specified = all services (default behavior)
swe-swe up                           # Start all services
swe-swe down                         # Stop all services
```

### Available Services

Services are defined in docker-compose.yml. The generated stack is deliberately
small -- the browser, VS Code (code-server), authentication, and path routing all
live **inside** the `swe-swe` container rather than as separate services:

| Service | Description | When present |
|---------|-------------|--------------|
| `swe-swe` | The whole environment: swe-swe-server, agents, per-session Chromium, code-server, embedded auth | always |
| `traefik` | TLS-terminating reverse proxy | only with `--ssl=selfsign*` / `--ssl=letsencrypt*` |

Neither is present in a `--runtime=host` project, which has no compose file at all.

### Pass-through Arguments

Use `--` to pass additional arguments directly to docker-compose:

```bash
swe-swe down -- --remove-orphans     # Remove orphaned containers
swe-swe up -- -d                     # Run in detached mode
swe-swe up swe-swe -- --build        # Build before starting
```

## Project Directory Structure

After `swe-swe init`, metadata is stored in `$HOME/.swe-swe/projects/{sanitized-path}/`:

```
$HOME/.swe-swe/projects/{sanitized-path}/  # All swe-swe metadata and config
├── swe-swe-server/              # Server source code (built at docker-compose time)
│   ├── go.mod, go.sum
│   ├── main.go
│   └── static/
├── bin/                         # Prebuilt helper binaries staged for the image
├── home/                        # Persistent home directory for apps
├── certs/                       # Enterprise certificates (if configured)
├── Dockerfile                   # Docker image definition (multi-stage build)
├── docker-compose.yml           # Compose configuration
├── entrypoint.sh                # Container startup script
├── traefik-dynamic.yml          # Traefik routing rules
├── init.json                    # Saved init flags (for --previous-init-flags=reuse)
├── .path                        # Original project path (for discovery)
└── .env                         # Environment variables (if using enterprise certs)

$HOME/.swe-swe/tls/              # Shared TLS certificates (if --ssl=selfsign)
├── server.crt                   # Self-signed certificate
└── server.key                   # Private key
```

**Note**: Metadata is stored outside your project directory for security. A `.swe-swe/` directory is created inside your project for runtime data (worktrees, repos, proxy, uploads).

## Command Reference

### Native Commands

#### `swe-swe init [options]`

**Purpose:** Initialize a new swe-swe project at PATH (defaults to current directory).

**What it does:**
1. Creates metadata directory structure in `$HOME/.swe-swe/projects/{sanitized-path}/` (swe-swe-server/, home/, certs/, bin/)
2. Writes `.path` file with original project path
3. Processes Dockerfile template based on selected agents (conditional sections)
4. Extracts Docker templates (Dockerfile, docker-compose.yml, entrypoint.sh, traefik-dynamic.yml)
5. Extracts swe-swe-server source code from embedded assets (authentication is compiled into swe-swe-server; there is no standalone auth service)
6. Handles enterprise certificates if `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`, or `NODE_EXTRA_CA_CERTS_BUNDLE` environment variables are set

**Options:** See [configuration.md](configuration.md) for the full list of `--flags` and environment variables.

**Available Agents:** `claude`, `gemini`, `codex`, `aider`, `goose`, `opencode`, `pi`

**Examples:**
```bash
# Initialize current directory with all agents (default)
swe-swe init

# Initialize current directory with Claude only (minimal, fastest build)
swe-swe init --agents=claude

# Initialize current directory with Claude and Gemini
swe-swe init --agents=claude,gemini

# Initialize current directory without Python-based agents (smaller image)
swe-swe init --exclude-agents=aider

# Initialize current directory with additional system packages
swe-swe init --apt-get-install="vim htop tmux"

# Initialize current directory with Docker access
swe-swe init --runtime=container-with-docker-socket

# Initialize a host-native project with no Docker at all (Linux host)
swe-swe init --runtime=host

# Initialize current directory with custom slash commands
swe-swe init --with-slash-commands=ck@https://github.com/choonkeat/slash-commands.git

# Initialize a specific directory
swe-swe init --project-directory ~/my-project

# Initialize with HTTPS (self-signed certificate)
swe-swe init --ssl=selfsign

# Initialize with HTTPS for remote access (includes IP/hostname in cert)
swe-swe init --ssl=selfsign@192.168.1.100

# Reinitialize with same configuration (after updates)
swe-swe init --previous-init-flags=reuse

# Reinitialize with new configuration (overwrite previous)
swe-swe init --previous-init-flags=ignore --agents=claude

# Combine options
swe-swe init --agents=claude,codex --apt-get-install="vim"
```

**Dockerfile Optimization:**
The Dockerfile template uses conditional sections to minimize image size:
- Python/pip is only installed when `aider` is selected
- Node.js/npm is only installed when `claude`, `gemini`, `codex`, or `opencode` is selected
- Custom apt packages are only added when `--apt-get-install` is specified

This optimization can significantly reduce Docker build time and final image size when using only a subset of agents.

#### `swe-swe list`

**Purpose:** List all initialized swe-swe projects and automatically prune stale metadata.

**What it does:**
1. Scans `$HOME/.swe-swe/projects/` directory for metadata directories
2. For each metadata directory, reads `.path` file to recover original project path
3. Checks if original project path still exists on disk
4. **Auto-prunes**: Removes metadata directories for missing project paths
5. Displays remaining active projects with count
6. Shows summary of pruned projects

**Example:**
```bash
swe-swe list
# Output:
# Initialized projects (2):
#   /Users/alice/projects/myapp
#   /Users/alice/projects/anotherapp
#
# Removed 1 stale project(s)
```

#### `swe-swe proxy [--global] <command>`

**Purpose:** Create a file-based proxy that allows containers to execute host commands with real-time stdout/stderr streaming.

**Tiers:**

| Flag | Daemon writes to | Container sees at | Scope |
|------|------------------|-------------------|-------|
| (none) — project tier | `$PWD/.swe-swe/proxy/<command>` | `/workspace/.swe-swe/proxy/<command>` | Per-project; lives in the repo, can be team-shared via git |
| `--global` — global tier | `$HOME/.swe-swe/proxy/<command>` | `/home/app/.swe-swe/proxy/<command>` | Per-host; visible across every project's container |

The container's PATH is `/workspace/.swe-swe/proxy:/home/app/.swe-swe/proxy:/home/app/.swe-swe/bin:$PATH`, so a project-tier proxy overrides a global-tier one of the same name, which in turn overrides the stack shims.

**What it does:**
1. Creates the proxy directory (project tier or `$HOME/.swe-swe/proxy`) if needed
2. Checks for existing proxy (via PID file) to prevent duplicates
3. Generates a container script at `<proxy-dir>/<command>` with the matching default `PROXY_DIR` baked in
4. Watches for `.req` files using fsnotify
5. Executes commands and streams output to `.stdout`/`.stderr` files
6. Writes `.exit` file to signal completion
7. Cleans up on shutdown (removes script and PID file)

**File Protocol:**
| File | Created by | Purpose |
|------|-----------|---------|
| `<command>` | Host | Container script (executable) |
| `<command>.pid` | Host | PID file (prevents duplicate proxies) |
| `<uuid>.req` | Container | Request (NUL-delimited args) |
| `<uuid>.stdout` | Host | Response stdout (streamed) |
| `<uuid>.stderr` | Host | Response stderr (streamed) |
| `<uuid>.exit` | Host | Exit code (signals completion) |

**Environment Variables:**
| Variable | Default | Description |
|----------|---------|-------------|
| `PROXY_TIMEOUT` | 300 | Timeout in seconds for container script |
| `PROXY_DIR` | `.swe-swe/proxy` (project) or `/home/app/.swe-swe/proxy` (global) | Override proxy directory path inside the container script |

**Examples:**
```bash
# Project-tier: start a proxy for 'make' from inside a project dir
cd /repos/myapp
swe-swe proxy make
# In the container, just type:
make build TARGET=hello

# Global-tier: start a proxy for 'gh' visible to every project's container
swe-swe proxy --global gh
# In any project's container:
gh pr list

# Multiple proxies (separate terminals)
swe-swe proxy make            # project-tier
swe-swe proxy --global gh     # global-tier
swe-swe proxy --global docker # global-tier
```

**When to use:**
- Commands that must run on the host (e.g., Docker, make with host-specific config)
- Commands that need access to host resources not available in container
- Build systems that depend on host environment
- `--global` for tools you want available in *every* project (`gh`, `docker`, ...) without rerunning the daemon per project

**Requirements:**
- Container needs `inotify-tools` for efficient file watching (falls back to polling)
- For `--global`: the stack mounts `${HOME}/.swe-swe/proxy:/home/app/.swe-swe/proxy` automatically; the daemon `mkdir`s the host dir on first run.

### Docker Compose Pass-through Commands

All commands other than `init`, `list`, and `proxy` are passed directly to `docker compose` using the project's generated `docker-compose.yml`. The `--project-directory` flag specifies which project (defaults to current directory).

#### `swe-swe up [--project-directory PATH] [services...] [-- docker-compose-args...]`

**Purpose:** Start the swe-swe environment (or specific services) and ensure containers are running.

**What it does:**
1. Validates that metadata directory exists in `$HOME/.swe-swe/projects/{sanitized-path}/` (fails if project not initialized)
2. Validates Docker and docker-compose are available
3. Runs `docker-compose up` to start/resume containers (or specific services if specified)
4. On Unix/Linux/macOS: uses `syscall.Exec` to replace the current process with docker-compose (signals go directly to docker-compose)
5. On Windows: runs docker-compose as subprocess with signal forwarding

**Examples:**
```bash
cd ~/my-project
swe-swe up                           # Start all services
swe-swe up swe-swe                   # Start only the swe-swe container
swe-swe up -- -d                     # Start detached (background)

# Ctrl+C to stop (signals sent directly to docker-compose)
```

#### `swe-swe down [--project-directory PATH] [services...] [-- docker-compose-args...]`

**Purpose:** Stop the swe-swe environment (or specific services) without removing data.

**What it does:**
1. Validates metadata directory exists in `$HOME/.swe-swe/projects/{sanitized-path}/`
2. If services specified: runs `docker-compose stop` + `docker-compose rm -f` for those services
3. If no services specified: runs `docker-compose down` which stops and removes all containers
4. Preserves volumes (home directory, workspace persist)
5. Preserves the swe-swe-server binary and metadata

**Examples:**
```bash
swe-swe down                         # Stop all containers
swe-swe down swe-swe                 # Stop only the swe-swe container
swe-swe down -- --remove-orphans     # Remove orphaned containers

# Running again later with 'swe-swe up' restarts with the same environment
```

#### `swe-swe build [--project-directory PATH] [services...] [-- docker-compose-args...]`

**Purpose:** Force a fresh Docker image rebuild with no cache.

**What it does:**
1. Validates metadata directory exists in `$HOME/.swe-swe/projects/{sanitized-path}/`
2. Runs `docker-compose build --no-cache` to rebuild images from scratch (or specific services if specified)
3. Recompiles swe-swe-server from source (it is built at docker-compose time)

**When to use:**
- When Dockerfile changes
- When base images need to be updated
- When troubleshooting Docker layer issues
- When dependencies in the Docker image need updating

**Examples:**
```bash
swe-swe build                        # Rebuild all images
swe-swe build swe-swe                # Rebuild only the swe-swe image
swe-swe up                           # Start with fresh images
```

---

## Build Architecture

### Key Design: Source-Built at Docker-Compose Time

The swe-swe-server is **built from source** when the Docker image is built using a multi-stage Dockerfile:

**In Dockerfile:**
```dockerfile
# Stage 1: Build swe-swe-server from source
FROM golang:1.21-alpine AS server-builder
WORKDIR /build
COPY swe-swe-server/go.mod swe-swe-server/go.sum ./
RUN go mod download
COPY swe-swe-server/*.go ./
COPY swe-swe-server/static/ ./static/
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o swe-swe-server .

# Stage 2: Main development environment
FROM golang:1.23-bookworm
# ... rest of Dockerfile ...
COPY --from=server-builder /build/swe-swe-server /usr/local/bin/swe-swe-server
```

This means:
- The server source lives at `$HOME/.swe-swe/projects/{sanitized-path}/swe-swe-server/`
- The server is compiled fresh when you run `swe-swe build` or first `docker-compose up`
- The binary is baked into the Docker image, not volume-mounted
- The same source-built-at-compose-time approach applies to everything in the image

### Why This Design?

**Benefits:**
1. **Simpler CLI** — No need to embed pre-compiled binaries for multiple architectures
2. **Smaller CLI binary** — Source code is much smaller than compiled binaries
3. **Native Docker caching** — Docker layer caching handles rebuild optimization
4. **Self-contained images** — Everything needed is in the Docker image

**Trade-offs:**
- Slightly longer initial build (Go compilation)
- Requires Go toolchain in the build stage (handled by multi-stage build)

### Architecture Diagram

```
swe-swe CLI
    │
    ├─ Embedded assets: swe-swe-server/*.go (source code) + prebuilt helper binaries
    │
    └─ `swe-swe init`
         │
         ├─ Extract source code → .swe-swe/swe-swe-server/
         └─ Extract templates (Dockerfile, docker-compose.yml)

docker-compose build / up
    │
    └─ Multi-stage Dockerfile
         │
         ├─ Stage 1: Build Go binaries from source
         └─ Stage 2: Copy binaries into final image
```

## Command Comparison: `up` vs `build`

| Aspect | `swe-swe up` | `swe-swe build` |
|--------|--------------|-----------------|
| **Docker rebuild** | Only if image missing | Always rebuilds with `--no-cache` |
| **Server recompile** | Only if image missing | Always recompiles |
| **Container restart** | Starts/resumes containers | Builds only, doesn't start |
| **Service targeting** | Supports `[services...]` | Supports `[services...]` |
| **When to use** | Regular startup | Dockerfile or source changes |
| **Speed** | Fast (reuses cached image) | Slow (rebuilds everything) |

## Build Behavior Timeline

### Initial Setup: `swe-swe init`
```
1. Create .swe-swe/ directories
2. Extract templates (Dockerfile, docker-compose.yml)
3. Extract swe-swe-server source → .swe-swe/swe-swe-server/
```

### First Run: `swe-swe up`
```
1. Run docker-compose up
2. Docker builds image (multi-stage):
   a. Stage 1: Compile swe-swe-server from source
   b. Stage 2: Build the remaining in-image helpers from source
   c. Final: Copy binaries into runtime image
3. Container starts with compiled binaries
```

### After Source Code Changes
```
swe-swe build
  └─ Run docker-compose build --no-cache
  └─ Recompiles swe-swe-server and auth from source
  └─ Creates new Docker image with updated binaries

swe-swe up
  └─ Run docker-compose up
  └─ Uses newly built image
```

## Environment Variables

### VSCode Password
```bash
export SWE_SWE_PASSWORD=mypassword
swe-swe up
```

### Default: `changeme`

**Note**: All services are protected by `SWE_SWE_PASSWORD` via ForwardAuth, except for **public ports** (default 5000-5019). Each session gets a `PUBLIC_PORT` that bypasses authentication, enabling webhooks, public APIs, and shareable preview URLs. Configure the range with `--public-ports` during `swe-swe init`.

### Workspace Directory
```bash
export WORKSPACE_DIR=/path/to/workspace
swe-swe up
```

**Default:** Current directory (`.`)

### Enterprise Certificates
During `swe-swe init`, the following environment variables are checked:
- `NODE_EXTRA_CA_CERTS` — CA certificate file path
- `SSL_CERT_FILE` — SSL certificate file path
- `NODE_EXTRA_CA_CERTS_BUNDLE` — Bundle of CA certificates

If set, certificates are copied to `.swe-swe/certs/` and mounted in the container.

## Troubleshooting

### Q: I updated the source code but the container is using an old version
**A:** Run `swe-swe build` to recompile, then `swe-swe up` to restart with the new image.

### Q: I modified the Dockerfile but `swe-swe up` didn't rebuild it
**A:** Use `swe-swe build` to force a fresh rebuild, then `swe-swe up`.

### Q: I want to rebuild only one container
**A:** Use `swe-swe build <service>` then `swe-swe up <service>` (e.g. `swe-swe build swe-swe`).

### Q: What if containers don't start?
**A:** Check Docker logs:
```bash
docker-compose -f $HOME/.swe-swe/projects/{sanitized-path}/docker-compose.yml logs
```

### Q: How do I find where my project metadata is stored?
**A:** Run `swe-swe list` to see all projects and their metadata locations. Metadata is stored in `$HOME/.swe-swe/projects/` with a sanitized directory name based on your project path.

### Q: With `--ssl`, why do Agent View and Files load from the main address instead of their own ports?
**A:** Before v2.45.1, Traefik forwarded those two panes to the wrong internal port, so the browser fell back to the main address (`/proxy/{uuid}/...`). The panes still work that way. Only `--ssl` setups are affected: default Docker, tunnel and `--runtime=host` setups do not use Traefik.

To check, look at the ports Traefik forwards to:
```bash
grep -E '(vnc|files)-[0-9]+\.loadbalancer' $HOME/.swe-swe/projects/{sanitized-path}/docker-compose.yml
```
With the default port settings, `server.port=27000` and `29000` (and up) are correct; `7000` and `9000` (and up) are the old config.

To fix it, update the CLI and restart from a terminal in your project directory:
```bash
npm install -g swe-swe@latest
swe-swe up
```
Answer `y` when `swe-swe up` offers to upgrade. If it does not ask, upgrade by hand:
```bash
swe-swe init --previous-init-flags=reuse
swe-swe up --build
```

If the config is correct and the panes still use the main address, check that your firewall allows ports 27000-27019 (Agent View) and 29000-29019 (Files).

### Q: What if I specify an invalid service name?
**A:** docker-compose will return an error like "no such service: foo". Service names must match those defined in docker-compose.yml (`swe-swe`, plus `traefik` in SSL modes).

## Related Files

- `cmd/swe-swe/*.go` — CLI command implementations (main, init, docker, templates, certs, paths, list, proxy, color, ansi)
- `cmd/swe-swe/templates/host/docker-compose.yml` — Docker Compose configuration
- `cmd/swe-swe/templates/host/Dockerfile` — Docker image definition (multi-stage build)
- `cmd/swe-swe/templates/host/swe-swe-server/` — Server source code (embedded)
- `cmd/swe-swe/dockerless.go` -- Host-native (`--runtime=host`) init and `up`/`down` handling
