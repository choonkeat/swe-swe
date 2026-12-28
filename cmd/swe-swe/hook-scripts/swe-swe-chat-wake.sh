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
command -v curl >/dev/null 2>&1 || exit 0
# Esc stops a helper that was started during the interrupted turn, but not one
# started earlier. So the one started by a tool call only fills a vacancy.
new="&new=1"
case "$(cat)" in *'"PostToolUse"'*) new="&new=1&spare=1" ;; esac

# Find the Claude that runs this hook. A second Claude further up means this
# one was started by the session's agent (say `claude -p` from its shell) and
# only inherited the session's variables: waking it would strand the message.
claude_pid=
pid=$$
if [ -n "$SWE_LOCKED_PID" ]; then
  # A locked session cannot see processes, so its launcher (session_lock.go)
  # says which one the agent is. Claude Code tells hooks its own as CLAUDE_PID,
  # so a second Claude shows a different one.
  [ "$CLAUDE_PID" = "$SWE_LOCKED_PID" ] || exit 0
  claude_pid=$SWE_LOCKED_PID
  pid=
else
  command -v ps >/dev/null 2>&1 || exit 0
fi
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
