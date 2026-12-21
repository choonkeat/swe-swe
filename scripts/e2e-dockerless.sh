#!/bin/bash
#
# Host-native (dockerless) e2e: builds the CLI, runs `swe-swe init --dockerless`
# in a throwaway git repo, boots `swe-swe up` directly (NO Docker daemon), and
# asserts the dockerless contract -- dumped payload, generated wiring, and the
# server actually serving the homepage + a session page rooted at the project.
#
# Designed for a CLEAN Linux host / CI. On a box that already runs another
# swe-swe (e.g. the dogfood container), the global abstract socket
# `@swe-swe-broker` and shared ports collide; the core assertions below avoid
# those and still pass, while per-session proxy/md-serve binding is best-effort
# (warns, does not fail) since it needs a clean host.
#
# Usage: ./scripts/e2e-dockerless.sh
#
# E2E_WITHOUT_MCP=1 inits with --without-mcp and asserts the MCP-less
# contract instead: no .mcp.json, the `mcp` + `mcp-cli-proxy` binaries in the
# payload, a per-session proxy fleet on short unix sockets, the `mcp` CLI
# reaching a live server through one, and the steering block in the session's
# CLAUDE.local.md. This is the mode for a host whose agent ignores MCP config,
# so "the agent can still call a tool" is the only claim that matters and the
# only one asserted end to end.
#
# E2E_MCP_APPS=1 (with E2E_WITHOUT_MCP=1) also inits with --with-mcp-apps and
# asserts every proxy the server starts runs with --advertise-ui.
#
# E2E_POISON_NODE=1 additionally masks node/npx from the SERVER process's
# PATH (exit-127 shims) and hard-asserts the node-free contract: md-serve
# (Files tab backend) must start and serve via swe-npx, and the agent's
# agent-chat spawn command must resolve without node. Playwright (Agent
# View) is expected to degrade under poison; combine with
# E2E_SKIP_PLAYWRIGHT=1.
set -uo pipefail

WORKSPACE_DIR="$(cd "$(dirname "$0")/.." && pwd)"
E2E_PORT="${E2E_PORT:-19790}"
TEST_DIR="$(mktemp -d "${TMPDIR:-/tmp}/swe-dockerless-e2e.XXXXXX")"
HOME_DIR="$TEST_DIR/home"
UUID="e2e00000-0000-4000-8000-000000000001"
CLI="$WORKSPACE_DIR/dist/swe-swe.$(go env GOOS)-$(go env GOARCH)"
SERVER_PID=""
FAILS=0
E2E_WITHOUT_MCP="${E2E_WITHOUT_MCP:-}"
E2E_MCP_APPS="${E2E_MCP_APPS:-}"
# Socket root the server will use: $TMPDIR/swe-swe-<uid>/mcp (mcpLessSocketRoot).
# Deliberately short -- unix socket paths cap at 108 bytes, and the metadata-dir
# path that seemed the natural home blew straight past it.
MCP_SOCK_ROOT="${TMPDIR:-/tmp}/swe-swe-$(id -u)/mcp"

pass() { echo "  [PASS] $1"; }
warn() { echo "  [WARN] $1"; }
fail() { echo "  [FAIL] $1"; FAILS=$((FAILS + 1)); }

cleanup() {
    echo "=== Cleanup ==="
    [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null || true
    # The server is exec'd as a child of `swe-swe up`; kill the whole group.
    pkill -f "bin/swe-swe-server.*127.0.0.1:$E2E_PORT" 2>/dev/null || true
    rm -rf "$TEST_DIR"
}
trap cleanup EXIT

echo "=== Phase 1: Build CLI (+ dockerless payload) ==="
cd "$WORKSPACE_DIR"
make build-cli >/dev/null
[ -x "$CLI" ] || { echo "CLI not built at $CLI"; exit 1; }

echo "=== Phase 2: init --dockerless in a throwaway repo ==="
mkdir -p "$TEST_DIR/proj" "$HOME_DIR"
PROJ="$TEST_DIR/proj"
( cd "$PROJ" && git init -q && git config user.email e2e@test.local && git config user.name e2e \
    && printf '# e2e\nhello dockerless\n' > README.md && git add -A && git commit -qm init )
INIT_ARGS=(init --dockerless --project-directory "$PROJ")
[ -n "$E2E_WITHOUT_MCP" ] && INIT_ARGS+=(--without-mcp)
[ -n "$E2E_MCP_APPS" ] && INIT_ARGS+=(--with-mcp-apps)
HOME="$HOME_DIR" "$CLI" "${INIT_ARGS[@]}" > "$TEST_DIR/init.log" || { echo "init failed"; tail -20 "$TEST_DIR/init.log"; exit 1; }
SWEDIR="$(ls -d "$HOME_DIR"/.swe-swe/projects/*/ | head -1)"
echo "  metadata dir: $SWEDIR"

echo "=== Phase 3: assert generated artifacts ==="
for b in swe-swe-server git-credential-swe-swe git-sign-swe-swe mcp-lazy-init swe-swe-broker-probe swe-swe-fork-convo swe-swe-tunnel swe-npx swe-run; do
    [ -x "$SWEDIR/bin/$b" ] && pass "binary $b dumped + executable" || fail "binary $b missing/not executable"
done
[ -x "$SWEDIR/bin/swe-swe-open" ] && pass "swe-swe-open shim present" || fail "swe-swe-open shim missing"
for n in xdg-open open x-www-browser www-browser sensible-browser; do
    [ "$(readlink "$SWEDIR/bin/$n")" = "swe-swe-open" ] || fail "symlink $n -> swe-swe-open missing"
done
[ -z "$(for n in xdg-open open x-www-browser www-browser sensible-browser; do [ "$(readlink "$SWEDIR/bin/$n")" = swe-swe-open ] || echo x; done)" ] && pass "xdg-open/open/... symlinks present"
[ "$(cat "$SWEDIR/mode")" = "dockerless" ] && pass "mode marker = dockerless" || fail "mode marker wrong/missing"
# Bundled /swe-swe: commands land in the host user's home (the agent's real
# $HOME), reached through each chosen agent's own command dir.
for d in .claude/commands .config/opencode/command; do
    [ -f "$HOME_DIR/$d/swe-swe/setup.md" ] && pass "bundled /swe-swe: commands reachable via ~/$d/swe-swe" \
        || fail "bundled /swe-swe: commands missing from ~/$d/swe-swe"
done
# A command the user made themselves, for the / menu check in the Playwright
# phase: the menu must list it alongside the bundled ones.
printf -- '---\ndescription: e2e user command\n---\nhello\n' > "$HOME_DIR/.config/opencode/command/e2e-own-command.md"
if [ -n "$E2E_WITHOUT_MCP" ]; then
    # The whole point of the mode: the agent is never handed MCP config,
    # because on these hosts it would ignore it (or refuse to boot with it).
    [ ! -e "$PROJ/.mcp.json" ] && pass "no .mcp.json written (MCP-less)" \
        || fail ".mcp.json exists in MCP-less mode: $(head -c 120 "$PROJ/.mcp.json")"
    grep -q 'MCP-less mode' "$TEST_DIR/init.log" && pass "init announces MCP-less mode" \
        || fail "init did not announce MCP-less mode"
    # The fleet is useless without both halves of the CLI pair in the payload.
    for b in mcp mcp-cli-proxy; do
        [ -x "$SWEDIR/bin/$b" ] && pass "binary $b dumped + executable" \
            || fail "binary $b missing/not executable (MCP-less needs it)"
    done
    grep -q '"withoutMCP": *true' "$SWEDIR/init.json" && pass "init.json records withoutMCP" \
        || fail "init.json does not record withoutMCP"
else
    # The host runtime hands the agent its config at launch (claude
    # --mcp-config) and leaves the project's own files alone.
    MCP_JSON="$SWEDIR/agent-config/claude-mcp.json"
    grep -q '"mcpServers"' "$MCP_JSON" && grep -q 'swe-swe-agent-chat' "$MCP_JSON" \
        && pass "agent-config/claude-mcp.json has MCP servers" || fail "agent-config/claude-mcp.json missing/incomplete"
    [ ! -e "$PROJ/.mcp.json" ] && pass "nothing written to the project's .mcp.json" \
        || fail "init wrote .mcp.json into the project"
fi

echo "=== Phase 4: boot the dumped server (no Docker) ==="
# E2E_POISON_NODE=1: mask node/npx from the server's PATH with exit-127
# shims, proving the node-free contract (md-serve + MCP servers spawn via
# swe-npx from the dumped bin dir, which `swe-swe up` prepends to PATH).
SERVER_PATH="$PATH"
if [ "${E2E_POISON_NODE:-}" = "1" ]; then
    POISON="$TEST_DIR/poison-bin"
    mkdir -p "$POISON"
    for shim in node npx npm; do
        printf '#!/bin/sh\necho "%s: masked by E2E_POISON_NODE" >&2\nexit 127\n' "$shim" > "$POISON/$shim"
        chmod +x "$POISON/$shim"
    done
    SERVER_PATH="$POISON:$PATH"
    echo "  node/npx/npm masked for the server process"
fi
# Clean env: drop any ambient tunnel/auth from the host; pick port ranges a
# neighbour is unlikely to hold. Every port the server binds must stay BELOW
# the kernel's ephemeral range (32768-60999 by default): the OS hands those
# out as the local end of outgoing connections, so on a busy host a listener
# there fails at random with "address already in use". (The old 41000 base
# put md-serve on 47000 -- files = preview+6000 -- which a long-lived
# outgoing connection held, failing the Files-tab specs every run.)
# Bound here: 11000-11459 (incl. internal CDP/VNC offsets), proxies at
# +1000 = 12000-12419, files 17000-17019, files proxy 18000-18019.
# `swe-swe up` locates the project by CWD, so launch from inside it.
( cd "$PROJ" && exec env \
    -u SWE_TUNNEL_SERVER_URL -u SWE_TUNNEL_UNIQUE -u SWE_TUNNEL_BIN -u SWE_TUNNEL_CLIENT_CERT \
    -u SWE_SWE_PASSWORD \
    PATH="$SERVER_PATH" \
    HOME="$HOME_DIR" SWE_PORT="$E2E_PORT" \
    SWE_PREVIEW_PORTS=11000-11019 SWE_AGENT_CHAT_PORTS=11100-11119 \
    SWE_PUBLIC_PORTS=11200-11219 SWE_CDP_PORTS=11300-11319 SWE_VNC_PORTS=11400-11419 \
    SWE_PROXY_PORT_OFFSET=1000 \
    "$CLI" up ) > "$TEST_DIR/up.log" 2>&1 &
SERVER_PID=$!

ready=0
for _ in $(seq 1 60); do
    code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "http://127.0.0.1:$E2E_PORT/" 2>/dev/null)"
    [ "$code" = "200" ] && { ready=1; break; }
    kill -0 "$SERVER_PID" 2>/dev/null || { echo "server exited early; log:"; tail -20 "$TEST_DIR/up.log"; exit 1; }
    sleep 1
done
[ "$ready" = 1 ] && pass "server serves homepage (200)" || { fail "server never became ready"; tail -20 "$TEST_DIR/up.log"; }

if [ -n "$E2E_WITHOUT_MCP" ]; then
    # `swe-swe up` must recognise the mode from the saved init config and turn
    # it on for the server (SWE_MCP_LESS); without that the fleet never starts
    # and the agent has neither MCP config nor a CLI to fall back to.
    grep -q 'MCP-less mode' "$TEST_DIR/up.log" && pass "up announces MCP-less mode" \
        || { fail "up did not announce MCP-less mode"; head -20 "$TEST_DIR/up.log"; }
    if [ -n "$E2E_MCP_APPS" ]; then
        grep -q 'MCP Apps: proxies tell MCP servers' "$TEST_DIR/up.log" && pass "up announces MCP Apps" \
            || fail "up did not announce MCP Apps"
    fi
fi

echo "=== Phase 5: assert tab-serving endpoints ==="
# Homepage identifies as swe-swe.
HOMEPAGE="$(curl -s "http://127.0.0.1:$E2E_PORT/")"
if grep -q '<title>swe-swe</title>' <<<"$HOMEPAGE"; then
    pass "homepage is swe-swe"
else
    fail "homepage title wrong; body head: $(echo "$HOMEPAGE" | head -c 200 | tr '\n' ' ')"
fi

# Session page renders the terminal-ui element rooted at OUR project dir
# (proves the path-agnostic server: Agent Terminal/Terminal/Preview/Files/Chat
# all hang off this page + per-session env).
SESS="$(curl -s "http://127.0.0.1:$E2E_PORT/session/$UUID?assistant=shell")"
grep -q '<terminal-ui' <<<"$SESS" && pass "session page renders terminal-ui" || fail "session page missing terminal-ui"
grep -qF "data-where-key=\"$PROJ\"" <<<"$SESS" && pass "session rooted at project dir (path-agnostic)" || fail "session not rooted at project dir"
grep -q '/terminal-ui.js' <<<"$SESS" && pass "session loads terminal-ui.js bundle" || fail "terminal-ui.js not referenced"

# Files tab backend (md-serve via swe-npx) only spawns when a REAL session is
# created (WS connect), which happens in the Playwright phase below -- a bare
# page GET stages nothing (no-ghost-session invariant). Warn-only here; the
# poison mode hard-asserts it after Playwright has driven a session.
sleep 3
if grep -q 'Started md-serve' "$TEST_DIR/up.log"; then
    if grep -q 'md-serve exited with error' "$TEST_DIR/up.log"; then
        warn "md-serve started but exited (port clash on shared host?) -- check on a clean box"
    else
        pass "Files md-serve launched"
    fi
else
    warn "md-serve not observed yet (spawns on first real session; see Playwright phase)"
fi

if [ "${E2E_POISON_NODE:-}" = "1" ]; then
    echo "=== Phase 5b: node-free spawn assertions (E2E_POISON_NODE=1) ==="
    # The project .mcp.json agent-chat command must resolve without node:
    # run the exact spawn shape (sh -c 'exec swe-npx ...') with --help,
    # on the PATH the server gives its children (dumped bin dir first).
    if ( PATH="$SWEDIR/bin:$SERVER_PATH" SWE_NPX_CACHE_DIR="$HOME_DIR/.swe-swe/npx-cache" \
            sh -c 'exec swe-npx -y @choonkeat/agent-chat --help' >/dev/null 2>&1 ); then
        pass "agent-chat MCP spawn command runs node-free (swe-npx exec)"
    else
        fail "agent-chat via swe-npx failed with node masked"
    fi
    # And the poison actually poisons: plain npx must fail.
    if ( PATH="$SERVER_PATH" npx --version >/dev/null 2>&1 ); then
        fail "poison ineffective: npx still runs on the server PATH"
    else
        pass "poison control: npx exits non-zero on the server PATH"
    fi
fi

echo "=== Phase 6: Playwright live-tab coverage ==="
# Drives the actual tabs over a real browser/websocket -- the parts curl
# cannot reach (PTY transport, md-serve via npx, preview proxy wiring).
# Needs chromium + an agent CLI (opencode) on the host; set
# E2E_SKIP_PLAYWRIGHT=1 to run the curl-only contract on a bare runner.
if [ "${E2E_SKIP_PLAYWRIGHT:-}" = "1" ]; then
    warn "Playwright live-tab suite skipped (E2E_SKIP_PLAYWRIGHT=1)"
else
    PW_SPECS=(dockerless-tabs.spec.js)
    # The MCP-less assertions have to run while a session is alive (the fleet's
    # sockets are removed on teardown), so they live in a spec, not here.
    [ -n "$E2E_WITHOUT_MCP" ] && PW_SPECS+=(dockerless-mcpless.spec.js)
    if ( cd "$WORKSPACE_DIR/e2e" && npm install --silent 2>/dev/null \
            && E2E_DOCKERLESS=1 E2E_BASE_URL="http://127.0.0.1:$E2E_PORT" \
               E2E_WITHOUT_MCP="$E2E_WITHOUT_MCP" \
               E2E_SWE_BIN_DIR="$SWEDIR/bin" E2E_PROJECT_DIR="$PROJ" \
               npx playwright test "${PW_SPECS[@]}" ); then
        pass "Playwright live-tab suite passed"
    else
        fail "Playwright live-tab suite failed"
    fi
fi

if [ "${E2E_POISON_NODE:-}" = "1" ] && [ "${E2E_SKIP_PLAYWRIGHT:-}" != "1" ]; then
    echo "=== Phase 6b: node-free md-serve hard assertions (post-session) ==="
    # Playwright drove a real session above, so md-serve must have spawned via
    # swe-npx despite node being masked -- this is the headline claim. Session
    # teardown SIGKILLs md-serve ("signal: killed"), which is expected; only a
    # failure to start, or an exit that is NOT the teardown kill, is a defect.
    if grep -q 'Started md-serve' "$TEST_DIR/up.log" \
        && ! grep -q 'Failed to start md-serve' "$TEST_DIR/up.log" \
        && ! grep 'md-serve exited with error' "$TEST_DIR/up.log" | grep -qv 'signal: killed'; then
        pass "md-serve spawned via swe-npx with node masked"
    else
        fail "md-serve did not run cleanly under node poison"
        grep 'md-serve' "$TEST_DIR/up.log" | tail -5
    fi
fi

if [ -n "$E2E_WITHOUT_MCP" ] && [ "${E2E_SKIP_PLAYWRIGHT:-}" != "1" ]; then
    echo "=== Phase 6c: MCP Apps advertisement (post-session) ==="
    # The server logs each proxy start; with --with-mcp-apps every one must
    # carry advertise-ui, and without it none may.
    STARTED="$(grep -c 'mcp-less: started proxy' "$TEST_DIR/up.log")"
    WITH_UI="$(grep 'mcp-less: started proxy' "$TEST_DIR/up.log" | grep -c ' advertise-ui$')"
    if [ "$STARTED" -eq 0 ]; then
        fail "no proxy starts logged"
    elif [ -n "$E2E_MCP_APPS" ] && [ "$WITH_UI" -eq "$STARTED" ]; then
        pass "all $STARTED proxy starts carry advertise-ui"
    elif [ -z "$E2E_MCP_APPS" ] && [ "$WITH_UI" -eq 0 ]; then
        pass "none of $STARTED proxy starts carry advertise-ui (flag off)"
    else
        fail "advertise-ui on $WITH_UI of $STARTED proxy starts (E2E_MCP_APPS='$E2E_MCP_APPS')"
        grep 'mcp-less: started proxy' "$TEST_DIR/up.log" | head -5
    fi
fi

echo "=== Result ==="
if [ "$FAILS" -eq 0 ]; then
    echo "DOCKERLESS E2E: PASS"
else
    echo "DOCKERLESS E2E: $FAILS assertion(s) FAILED"
    exit 1
fi
