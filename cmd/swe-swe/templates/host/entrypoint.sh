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

# {{IF DOCKER}}
# Add app user to docker socket's group for permission to use Docker CLI
if [ -S /var/run/docker.sock ]; then
    DOCKER_GID=$(stat -c '%g' /var/run/docker.sock)
    if ! getent group $DOCKER_GID > /dev/null 2>&1; then
        groupadd -g $DOCKER_GID docker-host
        echo -e "${GREEN}[ok] Created docker-host group with GID $DOCKER_GID${NC}"
    fi
    usermod -aG $DOCKER_GID app
    echo -e "${GREEN}[ok] Added app user to docker group (GID $DOCKER_GID)${NC}"
fi
# {{ENDIF}}

# {{IF SLASH_COMMANDS}}
# Copy slash commands to agent directories
{{SLASH_COMMANDS_COPY}}
# {{ENDIF}}

# {{IF SKILLS}}
# Install skills repos into ~/.swe-swe/skills-src/<alias> and project each
# SKILL.md's parent directory as a flat symlink under ~/.swe-swe/skills/.
{{SKILLS_INSTALL}}
# {{ENDIF}}

# {{IF OPENCODE}}
# Create OpenCode MCP configuration
# OpenCode uses a different schema: type="local" and command as array
mkdir -p /home/app/.config/opencode
cat > /home/app/.config/opencode/opencode.json << 'EOF'
{{OPENCODE_MCP_JSON}}
EOF
{{CHOWN_OPENCODE}}
echo -e "${GREEN}[ok] Created OpenCode MCP configuration${NC}"
# {{ENDIF}}

# {{IF CODEX}}
# Create Codex MCP configuration (TOML format)
# Codex sandboxes MCP child processes and only forwards env vars listed in
# `env_vars` -- so we cannot use the `sh -c "exec swe-npx ... $VAR"` wrapper
# that the other agents use, since $VAR would expand to empty inside the
# sandbox. Instead we run swe-npx (or mcp-lazy-init) directly and let Codex
# substitute $VAR references in args from the declared env_vars whitelist.
mkdir -p /home/app/.codex
cat > /home/app/.codex/config.toml << 'EOF'
{{CODEX_MCP_TOML}}
EOF
{{CHOWN_CODEX}}
echo -e "${GREEN}[ok] Created Codex MCP configuration${NC}"
# {{ENDIF}}

# {{IF GEMINI}}
# Create Gemini MCP configuration
mkdir -p /home/app/.gemini
cat > /home/app/.gemini/settings.json << 'EOF'
{{GEMINI_MCP_JSON}}
EOF
{{CHOWN_GEMINI}}
echo -e "${GREEN}[ok] Created Gemini MCP configuration${NC}"
# {{ENDIF}}

# {{IF GOOSE}}
# Create Goose MCP configuration (YAML format)
mkdir -p /home/app/.config/goose
cat > /home/app/.config/goose/config.yaml << 'EOF'
{{GOOSE_MCP_YAML}}
EOF
{{CHOWN_GOOSE}}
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
# {{ENDIF}}

# {{IF CLAUDE}}
# Create Claude MCP configuration (user scope = cross-project)
# Uses claude mcp add which writes to ~/.claude.json
# Always re-create to pick up any flag changes (e.g. --autocomplete-triggers)
{{CLAUDE_MCP_SETUP}}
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
{{STOP_GUARD_SCRIPT}}
STOPGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-stop-guard.sh
cat > /home/app/.claude/hooks/swe-swe-ask-guard.sh << 'ASKGUARDEOF'
{{ASK_GUARD_SCRIPT}}
ASKGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-ask-guard.sh
cat > /home/app/.claude/hooks/swe-swe-artifact-guard.sh << 'ARTIFACTGUARDEOF'
{{ARTIFACT_GUARD_SCRIPT}}
ARTIFACTGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-artifact-guard.sh
cat > /home/app/.claude/hooks/swe-swe-schedule-guard.sh << 'SCHEDULEGUARDEOF'
{{SCHEDULE_GUARD_SCRIPT}}
SCHEDULEGUARDEOF
chmod +x /home/app/.claude/hooks/swe-swe-schedule-guard.sh
cat > /home/app/.claude/hooks/swe-swe-chat-wake.sh << 'CHATWAKEEOF'
{{CHAT_WAKE_SCRIPT}}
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
{{CHOWN_CLAUDE}}
echo -e "${GREEN}[ok] Installed AskUserQuestion + Artifact + CronCreate + silent-stop guard hooks${NC}"
# {{ENDIF}}

# {{IF PI}}
# Install Pi mcp-bridge extension into the global Pi config dir so every
# session in every workspace gets the swe-swe / agent-chat / playwright /
# preview MCPs without per-workspace setup. Pi prefers a
# project-local .pi/extensions/ override, so /workspace can still drop a
# custom mcp-bridge.ts to hack on it.
mkdir -p /home/app/.pi/agent/extensions
cp /tmp/pi-mcp-bridge.ts /home/app/.pi/agent/extensions/mcp-bridge.ts
{{CHOWN_PI}}
echo -e "${GREEN}[ok] Installed Pi mcp-bridge extension${NC}"
# {{ENDIF}}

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

# {{IF DOCKER}}
# Switch to app user and execute the original command
# Use exec to replace this process, preserving signal handling
chown -R app: /home/app/.swe-swe/bin
exec su -s /bin/bash app -c "cd /workspace && exec $*"
# {{ENDIF}}
# {{IF NO_DOCKER}}
# Execute the original command directly (already running as app user)
# Use sh -c to expand shell variables in CMD arguments (e.g. ${SWE_PORT:-1977})
cd /workspace
exec sh -c "$*"
# {{ENDIF}}
