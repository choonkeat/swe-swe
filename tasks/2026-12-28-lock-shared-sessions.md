# Lock shared sessions to their own repo

Status: **dropped 2026-12-28**. Phase 0 (password fix, sharing warning) stays.
Phases 1 and 2 were built, merged and reverted, because the lock got in the
owner's way too; guest access is to be redesigned separately. Phase 3 (swe-swe
tools, helpers, git push) was finished but never merged. All of it, with the
full version of this file and what it cost the owner, is on branch
`feat/lock-shared-sessions-3` (c01f953380). To bring it back, revert the two
revert commits first: merging that branch alone does not restore phases 1 and 2.

## Problem

A session shared on a team portal gives teammates its agent and its terminal.
Both run as the server's Linux user, so they reach every repo, every other
session (through the swe-swe tools or another session's key in /proc) and,
where the Docker socket is mounted, the host.

ADR-0047's "no permission guards" stays: teammates keep full control INSIDE a
shared session. This walls the session off from the rest of the machine.

## Decisions (user, 2026-12-28)

1. Landlock instead of a container per shared session, so it works without
   Docker.
2. The swe-swe tools are locked down for these sessions too.
3. A shared session may start helper sessions. They are locked as well.

## Lock 1: Landlock

A small launcher applies the lock to itself, then execs the agent. Everything
the agent starts inherits the lock; nothing can lift it.

- Read and write: the session's own clone, its own home, its own tmp, /dev.
- Read only: system folders, the installed agents and swe-swe helpers.
- TCP connect: 443, 22, 53, the server's port, the session's own ports.
- TCP bind: the session's own ports.
- Refuse to share when the kernel lacks file rules (5.13) or port rules (6.7).

### Tested 2026-12-28 on this machine (Landlock version 4)

| Check from inside the lock | Result |
|---|---|
| Claude Code, one prompt with 5 shell commands | works |
| Read, write, `git status` in its own repo | works |
| HTTPS to api.anthropic.com | works |
| Another repo | blocked |
| ~/.claude/projects (other sessions' transcripts) | blocked |
| Server's /proc environ | blocked |
| Server's local port, when not on the list | blocked |
| Docker socket | NOT blocked |

The test used a fresh home and passed Claude's access token by environment
variable. Not tested: a full session with its MCP servers, token refresh, other
agents, a Mac's Linux VM.

## Lock 2: swe-swe tools

One check in front of all orchestration tools, on the caller's session key.
Refused unless listed, and a test fails when a new tool has no entry.

| Tool | A locked session may use it on |
|---|---|
| set_session_name, end_session, get_session_output, get_chat_history | itself and helpers it started |
| send_chat_message, send_session_input | helpers it started |
| list_sessions | shows itself and its helpers only |
| restart_agent_chat | itself |
| create_session | its own repo only; the helper gets both locks, same portal |
| list_recordings, list_worktrees, prepare_repo, reboot_server, claim_assistant_role | never |

Helpers of helpers belong to the same group. A helper answers the session that
started it. create_session must also refuse extra_args that change what runs.

## Ways out that the locks alone leave open

The server works for the session from OUTSIDE the lock, so each needs closing:

1. **Git worktrees.** A worktree writes to the main checkout's .git, where a
   planted hook or config later runs in an unlocked session. Give a shared
   session its own clone.
2. **The server's own git commands** in that clone obey its config, which can
   name programs to run. Run them inside the same lock.
3. **Files tab, uploads, file autocomplete.** A symlink in the repo points
   anywhere. Run md-serve inside the lock; resolve paths in the others.
4. **Agent View's browser** can open file:// pages and local ports. Lock it as
   well, or leave Agent View off in shared sessions.
5. **Docker socket.** Refuse to share when the session can open it.
6. **Signals.** Landlock blocks these only from version 6 (kernel 6.12). Before
   that a locked session can kill other processes, though not read them.

Accepted: teammates can use the agent's own login and any git login or env var
given to that session. A container would not change that.

## User-visible changes

- "Shared on" is chosen in New Session. In a running unlocked session, ticking
  it offers a restart into a locked one.
- Unticking disconnects teammates; the session stays locked.
- The warning from phase 0 goes away only for sessions that are really locked.

## Phases

1. Launcher plus a self-test from inside the lock; a full Claude chat session
   with its MCP servers and token refresh.
2. Own clone and own home per shared session; close 1, 2 and 3 above.
3. Tools list and locked helpers.
4. Agent View and Docker checks; New Session and settings UI.
5. e2e: a shared session tries every way out in this file and fails.

## Open question for the user

Machines where sessions can use Docker: refuse to share there, or build a
container path as well? Recommended: refuse first.
