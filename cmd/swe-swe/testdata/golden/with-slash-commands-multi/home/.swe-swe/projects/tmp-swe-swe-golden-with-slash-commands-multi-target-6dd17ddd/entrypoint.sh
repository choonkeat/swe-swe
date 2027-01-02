#!/bin/bash
set -e
trap 'echo -e "\n\033[0;31m✗ Entrypoint failed at line $LINENO (exit code $?)\033[0m" >&2' ERR

# Container Entrypoint
# Configures MCP servers and agent tools, then starts swe-swe-server.
# In DOCKER mode, runs as root for socket permissions, then drops to app user.
# In non-DOCKER mode, runs directly as app user.

# Colors for output
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color


# Copy slash commands to agent directories
if [ -d "/home/app/.swe-swe/commands/md/ck/.git" ]; then
    # Try to pull updates (best effort)
    git config --global --add safe.directory /home/app/.swe-swe/commands/md/ck 2>/dev/null || true
    (cd /home/app/.swe-swe/commands/md/ck && git pull) 2>/dev/null && \
        echo -e "${GREEN}[ok] Updated slash commands: ck (swe-swe store)${NC}" || \
        echo -e "${YELLOW}⚠ Could not update slash commands: ck (swe-swe store)${NC}"
elif [ -d "/tmp/slash-commands/ck" ]; then
    mkdir -p "$(dirname "/home/app/.swe-swe/commands/md/ck")"
    cp -r /tmp/slash-commands/ck /home/app/.swe-swe/commands/md/ck
    echo -e "${GREEN}[ok] Installed slash commands: ck (swe-swe store)${NC}"
fi
if [ -e "/home/app/.claude/commands/ck" ] && [ ! -L "/home/app/.claude/commands/ck" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.claude/commands/ck (claude)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/ck" ]; then
    mkdir -p "$(dirname "/home/app/.claude/commands/ck")"
    ln -sfn /home/app/.swe-swe/commands/md/ck /home/app/.claude/commands/ck
    echo -e "${GREEN}[ok] Linked slash commands: ck (claude)${NC}"
fi
if [ -e "/home/app/.codex/prompts/ck" ] && [ ! -L "/home/app/.codex/prompts/ck" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.codex/prompts/ck (codex)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/ck" ]; then
    mkdir -p "$(dirname "/home/app/.codex/prompts/ck")"
    ln -sfn /home/app/.swe-swe/commands/md/ck /home/app/.codex/prompts/ck
    echo -e "${GREEN}[ok] Linked slash commands: ck (codex)${NC}"
fi
if [ -e "/home/app/.config/opencode/command/ck" ] && [ ! -L "/home/app/.config/opencode/command/ck" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.config/opencode/command/ck (opencode)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/ck" ]; then
    mkdir -p "$(dirname "/home/app/.config/opencode/command/ck")"
    ln -sfn /home/app/.swe-swe/commands/md/ck /home/app/.config/opencode/command/ck
    echo -e "${GREEN}[ok] Linked slash commands: ck (opencode)${NC}"
fi
if [ -d "/home/app/.swe-swe/commands/md/ck" ]; then
    mkdir -p "/home/app/.pi/agent/prompts"
    # Prune links from an earlier bundle before re-linking, so a command this
    # repo renamed or removed does not linger in pi's autocomplete.
    find "/home/app/.pi/agent/prompts" -maxdepth 1 -type l -name 'ck-*.md' -delete 2>/dev/null || true
    # The pre-flat design linked the repo in as one directory, which pi never
    # read. Drop it so it cannot double every command if pi learns to recurse.
    if [ -L "/home/app/.pi/agent/prompts/ck" ]; then rm -f "/home/app/.pi/agent/prompts/ck"; fi
    for f in "/home/app/.swe-swe/commands/md/ck"/*.md; do
        [ -e "$f" ] || continue
        piLink="/home/app/.pi/agent/prompts/ck-$(basename "$f")"
        if [ -e "$piLink" ] && [ ! -L "$piLink" ]; then
            echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: $piLink (pi)${NC}"
        else
            ln -sfn "$f" "$piLink"
        fi
    done
    echo -e "${GREEN}[ok] Linked slash commands: ck (pi)${NC}"
fi
if [ -d "/home/app/.swe-swe/commands/md/org/team-cmds/.git" ]; then
    # Try to pull updates (best effort)
    git config --global --add safe.directory /home/app/.swe-swe/commands/md/org/team-cmds 2>/dev/null || true
    (cd /home/app/.swe-swe/commands/md/org/team-cmds && git pull) 2>/dev/null && \
        echo -e "${GREEN}[ok] Updated slash commands: org/team-cmds (swe-swe store)${NC}" || \
        echo -e "${YELLOW}⚠ Could not update slash commands: org/team-cmds (swe-swe store)${NC}"
elif [ -d "/tmp/slash-commands/org/team-cmds" ]; then
    mkdir -p "$(dirname "/home/app/.swe-swe/commands/md/org/team-cmds")"
    cp -r /tmp/slash-commands/org/team-cmds /home/app/.swe-swe/commands/md/org/team-cmds
    echo -e "${GREEN}[ok] Installed slash commands: org/team-cmds (swe-swe store)${NC}"
fi
if [ -e "/home/app/.claude/commands/org/team-cmds" ] && [ ! -L "/home/app/.claude/commands/org/team-cmds" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.claude/commands/org/team-cmds (claude)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/org/team-cmds" ]; then
    mkdir -p "$(dirname "/home/app/.claude/commands/org/team-cmds")"
    ln -sfn /home/app/.swe-swe/commands/md/org/team-cmds /home/app/.claude/commands/org/team-cmds
    echo -e "${GREEN}[ok] Linked slash commands: org/team-cmds (claude)${NC}"
fi
if [ -e "/home/app/.codex/prompts/org/team-cmds" ] && [ ! -L "/home/app/.codex/prompts/org/team-cmds" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.codex/prompts/org/team-cmds (codex)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/org/team-cmds" ]; then
    mkdir -p "$(dirname "/home/app/.codex/prompts/org/team-cmds")"
    ln -sfn /home/app/.swe-swe/commands/md/org/team-cmds /home/app/.codex/prompts/org/team-cmds
    echo -e "${GREEN}[ok] Linked slash commands: org/team-cmds (codex)${NC}"
fi
if [ -e "/home/app/.config/opencode/command/org/team-cmds" ] && [ ! -L "/home/app/.config/opencode/command/org/team-cmds" ]; then
    echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: /home/app/.config/opencode/command/org/team-cmds (opencode)${NC}"
elif [ -d "/home/app/.swe-swe/commands/md/org/team-cmds" ]; then
    mkdir -p "$(dirname "/home/app/.config/opencode/command/org/team-cmds")"
    ln -sfn /home/app/.swe-swe/commands/md/org/team-cmds /home/app/.config/opencode/command/org/team-cmds
    echo -e "${GREEN}[ok] Linked slash commands: org/team-cmds (opencode)${NC}"
fi
if [ -d "/home/app/.swe-swe/commands/md/org/team-cmds" ]; then
    mkdir -p "/home/app/.pi/agent/prompts"
    # Prune links from an earlier bundle before re-linking, so a command this
    # repo renamed or removed does not linger in pi's autocomplete.
    find "/home/app/.pi/agent/prompts" -maxdepth 1 -type l -name 'org/team-cmds-*.md' -delete 2>/dev/null || true
    # The pre-flat design linked the repo in as one directory, which pi never
    # read. Drop it so it cannot double every command if pi learns to recurse.
    if [ -L "/home/app/.pi/agent/prompts/org/team-cmds" ]; then rm -f "/home/app/.pi/agent/prompts/org/team-cmds"; fi
    for f in "/home/app/.swe-swe/commands/md/org/team-cmds"/*.md; do
        [ -e "$f" ] || continue
        piLink="/home/app/.pi/agent/prompts/org/team-cmds-$(basename "$f")"
        if [ -e "$piLink" ] && [ ! -L "$piLink" ]; then
            echo -e "${YELLOW}⚠ Slash command target exists and is not a symlink, leaving unchanged: $piLink (pi)${NC}"
        else
            ln -sfn "$f" "$piLink"
        fi
    done
    echo -e "${GREEN}[ok] Linked slash commands: org/team-cmds (pi)${NC}"
fi


# Create OpenCode MCP configuration
# OpenCode uses a different schema: type="local" and command as array
mkdir -p /home/app/.config/opencode
cat > /home/app/.config/opencode/opencode.json << 'EOF'
{
  "mcp": {
    "swe-swe": {
      "type": "local",
      "command": [
        "sh",
        "-c",
        "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/mcp?key=$MCP_AUTH_KEY"
      ]
    },
    "swe-swe-agent-chat": {
      "type": "local",
      "command": [
        "sh",
        "-c",
        "exec swe-npx -y @choonkeat/agent-chat --theme-cookie swe-swe-theme --welcome-replies \"What can you help me with?,Give me an overview of this project,What has changed recently?,Discuss: which worktrees \u0026 branches can we clean up?,/swe-swe:recordings-list-orphaned\" --autocomplete-triggers /=slash-command --autocomplete-url http://localhost:$SWE_SERVER_PORT/api/autocomplete/$SESSION_UUID?key=$MCP_AUTH_KEY"
      ],
      "timeout": 86400000
    },
    "swe-swe-playwright": {
      "type": "local",
      "command": [
        "sh",
        "-c",
        "exec mcp-lazy-init --init-method POST --init-url http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY -- npx -y @playwright/mcp@latest --cdp-endpoint http://localhost:$BROWSER_CDP_PORT"
      ]
    },
    "swe-swe-preview": {
      "type": "local",
      "command": [
        "sh",
        "-c",
        "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/proxy/$SESSION_UUID/preview/mcp?key=$MCP_AUTH_KEY"
      ]
    }
  },
  "permission": {
    "external_directory": {
      "/home/app/.config/opencode/command/*": "allow",
      "/home/app/.swe-swe/commands/*": "allow"
    }
  }
}
EOF

echo -e "${GREEN}[ok] Created OpenCode MCP configuration${NC}"

# Create Codex MCP configuration (TOML format)
# Codex sandboxes MCP child processes and only forwards env vars listed in
# `env_vars` -- so we cannot use the `sh -c "exec swe-npx ... $VAR"` wrapper
# that the other agents use, since $VAR would expand to empty inside the
# sandbox. Instead we run swe-npx (or mcp-lazy-init) directly and let Codex
# substitute $VAR references in args from the declared env_vars whitelist.
mkdir -p /home/app/.codex
cat > /home/app/.codex/config.toml << 'EOF'
[mcp_servers.swe-swe-agent-chat]
command = "swe-npx"
args = ["-y", "@choonkeat/agent-chat", "--theme-cookie", "swe-swe-theme", "--welcome-replies", "What can you help me with?,Give me an overview of this project,What has changed recently?,Discuss: which worktrees & branches can we clean up?,/swe-swe:recordings-list-orphaned", "--autocomplete-triggers", "/=slash-command", "--autocomplete-url", "http://localhost:$SWE_SERVER_PORT/api/autocomplete/$SESSION_UUID?key=$MCP_AUTH_KEY"]
# AGENT_CHAT_EVENT_LOG (chat history / recordings), AGENT_CHAT_EXPORT_DIR
# (streaming chat-log export, which chatlog_close needs) and
# AGENT_CHAT_EXPORT_ASSETS (the New Session screenshots pick) are read by
# agent-chat itself, so they have to be on the whitelist or Codex sessions
# silently lose them.
env_vars = ["AGENT_CHAT_PORT", "AGENT_CHAT_AGENT", "AGENT_CHAT_EVENT_LOG", "AGENT_CHAT_EXPORT_DIR", "AGENT_CHAT_EXPORT_ASSETS", "SWE_SERVER_PORT", "SESSION_UUID", "MCP_AUTH_KEY"]
tool_timeout_sec = 86400

[mcp_servers.swe-swe-playwright]
command = "mcp-lazy-init"
args = ["--init-method", "POST", "--init-url", "http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY", "--", "npx", "-y", "@playwright/mcp@latest", "--cdp-endpoint", "http://localhost:$BROWSER_CDP_PORT"]
env_vars = ["SWE_SERVER_PORT", "SESSION_UUID", "MCP_AUTH_KEY", "BROWSER_CDP_PORT"]

[mcp_servers.swe-swe-preview]
command = "swe-npx"
args = ["-y", "@choonkeat/agent-reverse-proxy", "--bridge", "http://localhost:$SWE_SERVER_PORT/proxy/$SESSION_UUID/preview/mcp?key=$MCP_AUTH_KEY"]
env_vars = ["SWE_SERVER_PORT", "SESSION_UUID", "MCP_AUTH_KEY"]

[mcp_servers.swe-swe]
command = "swe-npx"
args = ["-y", "@choonkeat/agent-reverse-proxy", "--bridge", "http://localhost:$SWE_SERVER_PORT/mcp?key=$MCP_AUTH_KEY"]
env_vars = ["SWE_SERVER_PORT", "MCP_AUTH_KEY"]
EOF

echo -e "${GREEN}[ok] Created Codex MCP configuration${NC}"

# Create Gemini MCP configuration
mkdir -p /home/app/.gemini
cat > /home/app/.gemini/settings.json << 'EOF'
{
  "mcpServers": {
    "swe-swe": {
      "command": "sh",
      "args": [
        "-c",
        "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/mcp?key=$MCP_AUTH_KEY"
      ]
    },
    "swe-swe-agent-chat": {
      "command": "sh",
      "args": [
        "-c",
        "exec swe-npx -y @choonkeat/agent-chat --theme-cookie swe-swe-theme --welcome-replies \"What can you help me with?,Give me an overview of this project,What has changed recently?,Discuss: which worktrees \u0026 branches can we clean up?,/swe-swe:recordings-list-orphaned\" --autocomplete-triggers /=slash-command --autocomplete-url http://localhost:$SWE_SERVER_PORT/api/autocomplete/$SESSION_UUID?key=$MCP_AUTH_KEY"
      ]
    },
    "swe-swe-playwright": {
      "command": "sh",
      "args": [
        "-c",
        "exec mcp-lazy-init --init-method POST --init-url http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY -- npx -y @playwright/mcp@latest --cdp-endpoint http://localhost:$BROWSER_CDP_PORT"
      ]
    },
    "swe-swe-preview": {
      "command": "sh",
      "args": [
        "-c",
        "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/proxy/$SESSION_UUID/preview/mcp?key=$MCP_AUTH_KEY"
      ]
    }
  }
}
EOF

echo -e "${GREEN}[ok] Created Gemini MCP configuration${NC}"

# Create Goose MCP configuration (YAML format)
mkdir -p /home/app/.config/goose
cat > /home/app/.config/goose/config.yaml << 'EOF'
extensions:
  swe-swe-agent-chat:
    type: stdio
    cmd: sh
    args:
      - "-c"
      - "exec swe-npx -y @choonkeat/agent-chat --theme-cookie swe-swe-theme --welcome-replies \"What can you help me with?,Give me an overview of this project,What has changed recently?,Discuss: which worktrees & branches can we clean up?,/swe-swe:recordings-list-orphaned\" --autocomplete-triggers /=slash-command --autocomplete-url http://localhost:$SWE_SERVER_PORT/api/autocomplete/$SESSION_UUID?key=$MCP_AUTH_KEY"
  swe-swe-playwright:
    type: stdio
    cmd: sh
    args:
      - "-c"
      - "exec mcp-lazy-init --init-method POST --init-url http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY -- npx -y @playwright/mcp@latest --cdp-endpoint http://localhost:$BROWSER_CDP_PORT"
  swe-swe-preview:
    type: stdio
    cmd: sh
    args:
      - "-c"
      - "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/proxy/$SESSION_UUID/preview/mcp?key=$MCP_AUTH_KEY"
  swe-swe:
    type: stdio
    cmd: sh
    args:
      - "-c"
      - "exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/mcp?key=$MCP_AUTH_KEY"
EOF

echo -e "${GREEN}[ok] Created Goose MCP configuration${NC}"
# Wrapper: auto-run 'goose configure' if no provider is configured
mkdir -p /home/app/.swe-swe/bin
cat > /home/app/.swe-swe/bin/goose << 'GOOSE_WRAPPER'
#!/bin/bash
GOOSE=/usr/local/bin/goose
$GOOSE "$@" || ($GOOSE configure && $GOOSE "$@")
GOOSE_WRAPPER
chmod +x /home/app/.swe-swe/bin/goose
echo -e "${GREEN}[ok] Created Goose wrapper script${NC}"

# Create Claude MCP configuration (user scope = cross-project)
# Uses claude mcp add which writes to ~/.claude.json
# Always re-create to pick up any flag changes (e.g. --autocomplete-triggers)
claude_mcp_setup() {
  unset CLAUDECODE
  claude mcp remove --scope user swe-swe-agent-chat 2>/dev/null || true
  claude mcp remove --scope user swe-swe-playwright 2>/dev/null || true
  claude mcp remove --scope user swe-swe-preview 2>/dev/null || true
  claude mcp remove --scope user swe-swe 2>/dev/null || true
  # swe-swe-whiteboard was retired; keep removing it so an upgraded user
  # scope does not carry a dead registration forward.
  claude mcp remove --scope user swe-swe-whiteboard 2>/dev/null || true
  claude mcp add --scope user --transport stdio swe-swe-agent-chat -- sh -c 'exec swe-npx -y @choonkeat/agent-chat --theme-cookie swe-swe-theme --welcome-replies "What can you help me with?,Give me an overview of this project,What has changed recently?,Discuss: which worktrees & branches can we clean up?,/swe-swe:recordings-list-orphaned" --autocomplete-triggers /=slash-command --autocomplete-url http://localhost:$SWE_SERVER_PORT/api/autocomplete/$SESSION_UUID?key=$MCP_AUTH_KEY'
  claude mcp add --scope user --transport stdio swe-swe-playwright -- sh -c 'exec mcp-lazy-init --init-method POST --init-url http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/browser/start?key=$MCP_AUTH_KEY -- npx -y @playwright/mcp@latest --cdp-endpoint http://localhost:$BROWSER_CDP_PORT'
  claude mcp add --scope user --transport stdio swe-swe-preview -- sh -c 'exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/proxy/$SESSION_UUID/preview/mcp?key=$MCP_AUTH_KEY'
  claude mcp add --scope user --transport stdio swe-swe -- sh -c 'exec swe-npx -y @choonkeat/agent-reverse-proxy --bridge http://localhost:$SWE_SERVER_PORT/mcp?key=$MCP_AUTH_KEY'
}
claude_mcp_setup
echo -e "${GREEN}[ok] Created Claude MCP configuration${NC}"

# Guard the built-in AskUserQuestion tool. Its multiple-choice menu renders
# only in the local terminal TUI, which is invisible to a user talking through
# the web chat UI (agent-chat) -- calling it there hangs the agent forever on
# input the user can never give. This PreToolUse hook blocks the tool (exit 2,
# which feeds stderr back to the agent so it switches to the send_message MCP
# tool). The guard script self-exempts sessions with no agent-chat channel
# (terminal TUI, plain claude runs) and honors AGENT_CHAT_DISABLE=1, which
# swe-swe-server also sets for non-chat (terminal) sessions where the TUI IS
# the user surface. Fail-safe is block: a wrongly shown menu hard-hangs the
# agent, a wrongly blocked one just nudges it to send_message. Hooks are
# snapshotted at session start, so the env vars (read at tool-call time) are
# the per-session knob; these files are static.
#
# Artifact guard (same shape, different reason): the built-in Artifact tool
# and the claude.ai Docs MCP connector (mcp__claude_ai_Claude_Docs__*) both
# publish to claude.ai. A swe-swe session already has its own viewer,
# so the block spells out the local route instead: write the page to
# mockups/, serve that dir on the session's $PORT, and hand the user a
# http://localhost:$PORT/... link -- the chat UI intercepts localhost links and
# loads them in the App Preview pane. Keeps workspace content on-box and on the
# surface the user is actually looking at. Same agent-chat gating;
# SWE_ALLOW_ARTIFACTS=1 opts out.
#
# Schedule guard: CronCreate, Claude's own scheduler, loses its jobs when the
# session ends. Repeated jobs at a set hour are sent to /swe-swe:schedule.
# SWE_ALLOW_CRONCREATE=1 opts out.
#
# Stop guard (same philosophy at turn-end): in an agent-chat session plain
# response text is invisible, so a turn that ends without any user-visible
# send looks like a crash. The Stop hook blocks the FIRST silent stop of a
# turn (exit 2 feeds the instruction back to the agent); stop_hook_active
# guarantees the second attempt always passes, so it can never loop.
#
# Chat wake (not a guard): wakes an idle Claude when a chat message is waiting,
# with nothing typed into its terminal. asyncRewake keeps it running in the
# background; it exits 2 to start a turn. The timeout is 14 days: after that
# the server sees the helper is gone and types its wake-up line again, until
# the next turn brings a new helper.
#
# The script bodies are single-sourced from cmd/swe-swe/hook-scripts/
# (injected at init time); dockerless init writes the same files.
mkdir -p /home/app/.claude/hooks
cat > /home/app/.claude/hooks/swe-swe-stop-guard.sh << 'STOPGUARDEOF'
#!/bin/sh
# swe-swe Stop guard: in agent-chat sessions every turn must end with a
# user-visible message (send_message / send_progress / draw / send_verbal_*).
# Exit 2 blocks the stop once per turn; stderr becomes the agent's instruction.
[ "$AGENT_CHAT_DISABLE" = "1" ] && exit 0
# Enforce only where this session actually has an agent-chat channel.
if [ -n "$SWE_MCP_DIR" ]; then
  [ -S "$SWE_MCP_DIR/swe-swe-agent-chat.sock" ] || exit 0
else
  [ -n "$AGENT_CHAT_PORT" ] || exit 0
fi
command -v jq >/dev/null 2>&1 || exit 0
input=$(cat)
# One nudge per turn: when this stop was already blocked once, let it pass.
[ "$(printf '%s' "$input" | jq -r '.stop_hook_active // false')" = "true" ] && exit 0
tp=$(printf '%s' "$input" | jq -r '.transcript_path // empty')
[ -n "$tp" ] && [ -f "$tp" ] || exit 0
# Slice the transcript from the last GENUINE user message. A typed message is
# a type:user line that is not a tool_result. An agent-chat reply arrives as a
# tool_result carrying "User said:"/"User responded:" (agent-chat <= 0.18) or
# "Your user typed:"/"Your user said aloud"/"Your user replied:"/"Another
# agent session wrote this" (the tagged-message format), or "Another user, Ann,
# said:" (a teammate, agent-chat >= 0.28), and also starts a
# turn -- without that anchor, back-to-back chat replies share one turn start
# and an earlier send covers the newer turn. Both wordings stay matched, so
# this works with whichever agent-chat npx resolves.
n=$(awk '/"type":"user"/ {
  if (!/"tool_result"/ || /User said:|User responded:|Your user typed:|Your user said aloud|Your user replied:|Another agent session wrote this|Another user(, [^:]*,)? said:/) last = NR
} END { if (last) print last }' "$tp")
[ -n "$n" ] || exit 0
turn=$(tail -n +"$n" "$tp")
# A user-visible send already happened this turn. Read the transcript as
# structured records, not text: only a real tool_use counts, so log text that
# merely names the tool cannot spoof it. Malformed lines are skipped, not fatal.
sent=$(printf '%s\n' "$turn" | jq -r -R '
  fromjson? // empty
  | select(.type == "assistant")
  | .message.content[]?
  | select(.type == "tool_use")
  | select(
      (.name | test("agent[-_]chat__(send_message|send_progress|send_verbal_reply|send_verbal_progress|draw)$"))
      or (.name == "Bash"
          and ((.input.command // "")
               | test("(^|[;&|]|\\n)[ \t]*(mcp[ \t]+)?(swe-swe-)?agent-chat[ \t]+(send_message|send_progress|send_verbal_reply|send_verbal_progress|draw)([ \t]|$)")))
    )
  | "sent"' 2>/dev/null | head -n 1)
[ -n "$sent" ] && exit 0
# A check_messages that found an empty queue is an allowed silent turn.
# (Escaped-JSON gap between the words is 5 chars: \":\" -- allow slack.)
printf '%s' "$turn" | grep -q 'queue.\{0,8\}empty' && exit 0
# MCP-less: the socket file outlives a helper that stopped, so ask whether
# agent-chat actually answers before ordering the agent to use it. If it does
# not, have swe-swe restart this session's helper and tell the agent to
# resend; if even that fails, let the turn end -- blocking on a chat nobody
# can reach only loops.
chat_answers() {
  if command -v timeout >/dev/null 2>&1; then
    timeout 10 mcp swe-swe-agent-chat >/dev/null 2>&1
  else
    mcp swe-swe-agent-chat >/dev/null 2>&1
  fi
}
if [ -n "$SWE_MCP_DIR" ] && ! chat_answers; then
  if curl -fsS -m 30 -X POST \
      "http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/mcp-less/restart?name=swe-swe-agent-chat&key=$MCP_AUTH_KEY" \
      >/dev/null 2>&1; then
    echo 'BLOCKED: agent-chat was not answering, so swe-swe has just restarted it. Deliver your result now via `mcp swe-swe-agent-chat send_message` (or send_progress if work continues), and ask the user to resend anything they sent in the last few minutes -- it may not have arrived.' >&2
    exit 2
  fi
  exit 0
fi
echo 'BLOCKED: this turn ends with no user-visible message, and the user sees only agent-chat -- your TUI responses are invisible to them. Deliver your result now via send_message (or send_progress for a non-blocking status if work continues). Note: this Stop hook is active unless AGENT_CHAT_DISABLE=1 is set.' >&2
exit 2
STOPGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-stop-guard.sh
cat > /home/app/.claude/hooks/swe-swe-ask-guard.sh << 'ASKGUARDEOF'
#!/bin/sh
# swe-swe AskUserQuestion guard: the built-in question tool's menu renders
# only in the local terminal TUI. In an agent-chat session the user may never
# see it, and the agent hangs forever on input that cannot arrive -- block it
# and point at send_message. Sessions without an agent-chat channel (terminal
# TUI, plain claude runs) are exempt, as is AGENT_CHAT_DISABLE=1.
[ "$AGENT_CHAT_DISABLE" = "1" ] && exit 0
# Enforce only where this session actually has an agent-chat channel.
if [ -n "$SWE_MCP_DIR" ]; then
  [ -S "$SWE_MCP_DIR/swe-swe-agent-chat.sock" ] || exit 0
else
  [ -n "$AGENT_CHAT_PORT" ] || exit 0
fi
echo 'BLOCKED: do not use the built-in AskUserQuestion tool -- its menu renders only in the local TUI, which the user may not see (e.g. an agent-chat session). Ask via the agent-chat send_message tool instead (question -> text, primary option -> first_quick_reply, rest -> more_quick_replies). To allow the built-in tool, set AGENT_CHAT_DISABLE=1.' >&2
exit 2
ASKGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-ask-guard.sh
cat > /home/app/.claude/hooks/swe-swe-artifact-guard.sh << 'ARTIFACTGUARDEOF'
#!/bin/sh
# swe-swe Artifact guard: the built-in Artifact tool and the claude.ai Docs
# MCP connector (mcp__claude_ai_Claude_Docs__*) publish pages to claude.ai --
# an external surface the swe-swe user is not looking at. A swe-swe session
# already has its own viewer: write the HTML into the workspace, serve it on
# $PORT, and hand the user a localhost link, which the chat UI intercepts and
# loads in the App Preview pane. Blocking here (exit 2 feeds stderr back to
# the agent) redirects it there instead of shipping workspace content
# off-box. Sessions without an agent-chat channel (terminal TUI, plain claude
# runs) are exempt, as is AGENT_CHAT_DISABLE=1 or SWE_ALLOW_ARTIFACTS=1.
[ "$AGENT_CHAT_DISABLE" = "1" ] && exit 0
[ "$SWE_ALLOW_ARTIFACTS" = "1" ] && exit 0
# Enforce only where this session actually has an agent-chat channel.
if [ -n "$SWE_MCP_DIR" ]; then
  [ -S "$SWE_MCP_DIR/swe-swe-agent-chat.sock" ] || exit 0
else
  [ -n "$AGENT_CHAT_PORT" ] || exit 0
fi
cat >&2 <<'GUARDEOF'
BLOCKED: do not publish to claude.ai -- not with the built-in Artifact tool, and not with the claude.ai Docs tools (mcp__claude_ai_Claude_Docs__*). claude.ai is not this user's surface, and publishing there sends workspace content off-box. This session has its own viewer. Instead:

1. Write the page to `mockups/<name>.html` in the workspace (create `mockups/` if needed).
2. Serve that directory on the session's $PORT with whatever static server suits the project (background it, or add a Procfile entry -- see /swe-swe:procfile).
3. Give the user a clickable link in your send_message text: `http://localhost:$PORT/<name>.html` with $PORT substituted for the real number. The chat UI intercepts localhost links and opens them in the App Preview pane.

To allow these tools, set SWE_ALLOW_ARTIFACTS=1.
GUARDEOF
exit 2
ARTIFACTGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-artifact-guard.sh
cat > /home/app/.claude/hooks/swe-swe-schedule-guard.sh << 'SCHEDULEGUARDEOF'
#!/bin/sh
# swe-swe schedule guard: CronCreate, Claude's built-in scheduler, keeps its
# jobs in the memory of one Claude process. They are gone after a restart or
# when the session ends, and nobody is told. So a repeated job at a set hour is
# sent to swe-swe's own scheduler (exit 2 feeds stderr back to the agent),
# and so is a one-time reminder for another day.
#
# Left alone: one-time reminders for today, which may need this conversation,
# and jobs that run all day long every few minutes or hours (the hour starts
# with "*"). Those are for watching something during this session, as /loop does. Sessions without swe-swe's scheduler are
# exempt, as is SWE_ALLOW_CRONCREATE=1.
[ -n "$SWE_SCHEDULES_DIR" ] || exit 0
[ "$SWE_ALLOW_CRONCREATE" = "1" ] && exit 0
# No jq needed. Inside the prompt every quote has a backslash before it, so
# "cron": and "recurring": can only be the tool's own fields.
in=$(cat | tr '\n' ' ')
cron=$(printf '%s' "$in" | sed -n 's/.*"cron" *: *"[[:space:]]*\([^"]*\)".*/\1/p')
set -f # the stars are not file names
set -- $cron
if printf '%s' "$in" | grep -q '"recurring" *: *"*false'; then
  # "minute hour day month weekday", in this machine's time zone as for CronCreate.
  case "$3 $4" in
  '* *' | "$(date +%-d) $(date +%-m)" | "$(date +%-d) *") exit 0 ;;
  esac
fi
case "$2" in
'' | '*'*) exit 0 ;; # not understood, or all day long
esac
cat >&2 <<'GUARDEOF'
BLOCKED: do not use CronCreate for a repeated job, or for a reminder on another day. Its jobs are gone when this session ends or swe-swe restarts, and nobody is told. Use swe-swe's own scheduler, which survives both:

1. Call the Skill tool with skill "swe-swe:schedule" and the user's request as args, and follow it. It is not an MCP tool: a job is a JSON file in $SWE_SCHEDULES_DIR/jobs/. For something that happens once, "maxRuns": 1.
2. Do not use the cloud scheduler (the "schedule" skill, RemoteTrigger) instead: it does not run on this machine.

Only if the user asked for a job that ends with this session: set SWE_ALLOW_CRONCREATE=1 to allow CronCreate.
GUARDEOF
exit 2
SCHEDULEGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-schedule-guard.sh
cat > /home/app/.claude/hooks/swe-swe-chat-wake.sh << 'CHATWAKEEOF'
#!/bin/sh
# swe-swe chat wake: wakes an idle Claude when a chat message is waiting,
# without typing anything into its terminal.
#
# Claude Code runs this in the background ("asyncRewake") when the session
# starts, after every turn, and after check_messages. It asks swe-swe-server
# whether a message is unread with nobody waiting for it, and exits 2 when so:
# Claude Code then starts a turn with the stderr line below. Every other exit
# is 0, which Claude Code ignores.
#
# One helper per session: the server tells an older one to leave when a newer
# one takes over. It also leaves when its Claude or its session is gone.
[ "$AGENT_CHAT_DISABLE" = "1" ] && exit 0
[ -n "$AGENT_CHAT_PORT$SWE_MCP_DIR" ] || exit 0
[ -n "$SESSION_UUID" ] && [ -n "$MCP_AUTH_KEY" ] && [ -n "$SWE_SERVER_PORT" ] || exit 0
# A Claude Code too old for asyncRewake would run this in the foreground and hang
# for its whole time limit. Those also lack this variable (new in 2.1.224).
[ -n "$CLAUDE_CODE_MESSAGING_SOCKET" ] || exit 0
command -v curl >/dev/null 2>&1 && command -v ps >/dev/null 2>&1 || exit 0
# Esc stops a helper that was started during the interrupted turn, but not one
# started earlier. So the one started by a tool call only fills a vacancy.
new="&new=1"
case "$(cat)" in *'"PostToolUse"'*) new="&new=1&spare=1" ;; esac

# Find the Claude that runs this hook. A second Claude further up means this
# one was started by the session's agent (say `claude -p` from its shell) and
# only inherited the session's variables: waking it would strand the message.
claude_pid=
pid=$$
while [ "${pid:-0}" -gt 1 ]; do
  name=$(ps -o comm= -p "$pid" 2>/dev/null) || break
  case "${name##*/}" in
    swe-swe-server*) break ;;
    claude*)
      [ -n "$claude_pid" ] && exit 0
      claude_pid=$pid ;;
  esac
  pid=$(ps -o ppid= -p "$pid" 2>/dev/null | tr -d ' ')
done
[ -n "$claude_pid" ] || exit 0

url="http://localhost:$SWE_SERVER_PORT/api/session/$SESSION_UUID/chat-wake?key=$MCP_AUTH_KEY&id=$$-$(date +%s)"
failures=0
while kill -0 "$claude_pid" 2>/dev/null; do
  # The server holds each request for up to 25 seconds.
  code=$(curl -s -o /dev/null -m 40 -w '%{http_code}' -X POST "$url$new" 2>/dev/null)
  case "$code" in
    200)
      echo 'The user has an unread message in agent-chat. Call check_messages to read it.' >&2
      exit 2 ;;
    204) new=; failures=0 ;;
    401|404|409) exit 0 ;; # not our session, session over, or a newer helper took over
    *)
      failures=$((failures + 1))
      [ "$failures" -ge 24 ] && exit 0
      sleep 5 ;;
  esac
done
exit 0
CHATWAKEEOF
chmod +x /home/app/.claude/hooks/swe-swe-chat-wake.sh
CLAUDE_SETTINGS=/home/app/.claude/settings.json
cat > /tmp/swe-claude-settings.json << 'SETTINGSEOF'
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "AskUserQuestion",
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-ask-guard.sh"
          }
        ]
      },
      {
        "matcher": "Artifact|mcp__claude_ai_Claude_Docs__.*",
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-artifact-guard.sh"
          }
        ]
      },
      {
        "matcher": "CronCreate",
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-schedule-guard.sh"
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-stop-guard.sh"
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-chat-wake.sh",
            "asyncRewake": true,
            "timeout": 1209600
          }
        ]
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-chat-wake.sh",
            "asyncRewake": true,
            "timeout": 1209600
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "mcp__swe-swe-agent-chat__check_messages",
        "hooks": [
          {
            "type": "command",
            "command": "/home/app/.claude/hooks/swe-swe-chat-wake.sh",
            "asyncRewake": true,
            "timeout": 1209600
          }
        ]
      }
    ]
  }
}
SETTINGSEOF
if [ -s "$CLAUDE_SETTINGS" ] && command -v jq >/dev/null 2>&1; then
  # Merge idempotently into existing settings: drop any prior AskUserQuestion
  # matcher, any prior artifact-guard or schedule-guard entry (matched by command, so an old or
  # hand-widened matcher is replaced too) and any prior swe-swe-stop-guard
  # or swe-swe-chat-wake entry, append ours, preserve every other key and hook entry.
  TMP_SETTINGS=$(mktemp)
  if jq --slurpfile add /tmp/swe-claude-settings.json \
       '.hooks.PreToolUse = (((.hooks.PreToolUse // []) | map(select(.matcher != "AskUserQuestion" and (((.hooks // []) | map(.command // "") | join(" ")) | (contains("swe-swe-artifact-guard") or contains("swe-swe-schedule-guard")) | not)))) + ($add[0].hooks.PreToolUse)) | .hooks.Stop = (((.hooks.Stop // []) | map(select(((.hooks // []) | map(.command // "") | join(" ")) | (contains("swe-swe-stop-guard") or contains("swe-swe-chat-wake")) | not))) + ($add[0].hooks.Stop)) | reduce ("SessionStart", "PostToolUse") as $ev (.; .hooks[$ev] = (((.hooks[$ev] // []) | map(select(((.hooks // []) | map(.command // "") | join(" ")) | contains("swe-swe-chat-wake") | not))) + ($add[0].hooks[$ev])))' \
       "$CLAUDE_SETTINGS" > "$TMP_SETTINGS" 2>/dev/null; then
    mv "$TMP_SETTINGS" "$CLAUDE_SETTINGS"
  else
    # Existing file was not valid JSON; overwrite with our fragment.
    rm -f "$TMP_SETTINGS"
    cp /tmp/swe-claude-settings.json "$CLAUDE_SETTINGS"
  fi
elif [ -s "$CLAUDE_SETTINGS" ]; then
  # File exists but jq is unavailable: do not risk clobbering it.
  echo -e "${YELLOW}[warn] jq unavailable; left existing ~/.claude/settings.json untouched (AskUserQuestion/Artifact/CronCreate guards not installed)${NC}"
else
  cp /tmp/swe-claude-settings.json "$CLAUDE_SETTINGS"
fi
rm -f /tmp/swe-claude-settings.json

echo -e "${GREEN}[ok] Installed AskUserQuestion + Artifact + CronCreate + silent-stop guard hooks${NC}"

# Install Pi mcp-bridge extension into the global Pi config dir so every
# session in every workspace gets the swe-swe / agent-chat / playwright /
# preview MCPs without per-workspace setup. Pi prefers a
# project-local .pi/extensions/ override, so /workspace can still drop a
# custom mcp-bridge.ts to hack on it.
mkdir -p /home/app/.pi/agent/extensions
cp /tmp/pi-mcp-bridge.ts /home/app/.pi/agent/extensions/mcp-bridge.ts

echo -e "${GREEN}[ok] Installed Pi mcp-bridge extension${NC}"

# Resolve internal server port. SWE_PORT is set by both compose (via the
# swe-swe service environment block) and dockerfile-only mode (via ENV in
# the generated Dockerfile), so the default is the same in either mode.
SWE_SERVER_PORT="${SWE_PORT:-1977}"
export SWE_SERVER_PORT

# Create open/xdg-open shims that route URLs to the Preview pane
mkdir -p /home/app/.swe-swe/bin
cat > /home/app/.swe-swe/bin/swe-swe-open << 'SHIM'
#!/bin/sh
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
SHIM
chmod +x /home/app/.swe-swe/bin/swe-swe-open
for name in xdg-open open x-www-browser www-browser sensible-browser; do
    ln -sf swe-swe-open /home/app/.swe-swe/bin/$name
done
echo -e "${GREEN}[ok] Created open/xdg-open shims in .swe-swe/bin${NC}"

# Uploads are temporary: empty the upload volume at each start. Only when it
# is its own mount (the compose volume) -- never a folder inside the user's
# bind-mounted workspace.
if mountpoint -q /workspace/.swe-swe/uploads 2>/dev/null; then
    find /workspace/.swe-swe/uploads -mindepth 1 -delete 2>/dev/null || true
    echo -e "${GREEN}[ok] Emptied upload folder${NC}"
fi

# Execute the original command directly (already running as app user)
# Use sh -c to expand shell variables in CMD arguments (e.g. ${SWE_PORT:-1977})
cd /workspace
exec sh -c "$*"
