# Lock shared sessions to their own repo

Status: phase 0 (password fix, sharing warning) is on main. Phase 1 (launcher)
is on branch `feat/lock-shared-sessions`; no session uses it yet.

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
4. No second wall: a separate container per shared session was considered and
   dropped. It can be added later without redoing this.
5. Where sessions can use Docker, the server starts a shared session with
   `docker exec -u <uid>:<gid>` into its own container. That leaves out the
   Docker group, and no_new_privs keeps it out (`sg` works without the lock and
   fails with it).

## Lock 1: Landlock (phase 1, built)

`swe-swe-server -mode=locked-exec -lock-spec=spec.json -- <agent>` locks itself,
checks the lock from inside, then becomes the agent. Everything the agent starts
inherits the lock; nothing can lift it. See `session_lock.go`.

- Read and write: the session's own clone, own home (with its tmp), and its chat
  event log.
- Read only: system folders, the hooks and the installed agents.
- TCP connect: 443, the server's port, the session's own ports; 22 for git over
  ssh. TCP listen: the session's own ports.
- Not started when Landlock is older than version 4 (Linux 6.7), or when the
  Docker socket, another repo, the process list or another session's port
  turns out to be reachable.

### Found while building

- **/proc shows other sessions' tool keys**, in the command lines of their MCP
  helpers. So a locked session sees no processes at all: `ps` fails. The
  chat-wake hook needed that and now uses SWE_LOCKED_PID instead.
- **/dev/pts and /dev/shm are shared** by all sessions. A locked session gets
  only its own terminal, so tools that open a new one (tmux, script) fail.

### Tested 2026-12-28 (Landlock version 4)

A full Claude chat session with its MCP servers ran inside the lock, started by
the real server in a throwaway container: a message typed in the chat page woke
it, it answered there, renamed its session, and wrote in its own clone.
Another repo and the process list were blocked. The launcher also refused to
start where Docker is reachable, and started through `docker exec` without the
Docker group.

Not tested: login renewal (the test passed a short-lived token), playwright,
other agents, Codex/Gemini homes, a Mac's Linux VM, a whole chat session started
through `docker exec`.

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
5. **Docker socket.** Closed by decision 5 and the check at start.
6. **Signals.** Landlock blocks these only from version 6 (kernel 6.12). Before
   that a locked session can kill other processes, though not read them.
7. **Named sockets in the file system** stay connectable for whoever knows the
   path. It cannot list other folders, and MCP-less ones have a random uuid in
   the path; check the rest.
8. **The environment.** Server-wide variables (homepage Settings, tokens in the
   server's own environment) reach every session. Give a shared one a short
   list instead.

Accepted: teammates can use the agent's own login and any git login or env var
given to that session. A container would not change that.

## User-visible changes

- "Shared on" is chosen in New Session. In a running unlocked session, ticking
  it offers a restart into a locked one.
- Unticking disconnects teammates; the session stays locked.
- The warning from phase 0 goes away only for sessions that are really locked.

## Phases

1. DONE: launcher with its own check; a Claude chat session inside it.
2. The server starts shared sessions through it: own clone, own home, short
   environment, `docker exec` where needed. A session started that way is not
   the server's child, so ending it and the git login lookup (by process
   ancestry) need work. Decide how the agent's login is renewed when it is used
   from two homes. Close 1, 2, 3, 7 and 8 above.
3. Tools list and locked helpers.
4. Agent View; New Session and settings UI.
5. e2e: a shared session tries every way out in this file and fails.
