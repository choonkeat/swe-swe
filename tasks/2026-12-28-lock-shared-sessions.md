# Lock shared sessions to their own repo

Status: phases 0 (password fix, sharing warning) and 1 (launcher) are on main.
Phase 2 (sessions shared from New Session start locked) is on branch
`feat/lock-shared-sessions-2`. **Not a finished wall before phase 3**: a shared
session's agent can still use the swe-swe tools on other, unlocked sessions.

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
5. Where sessions can use Docker, the launcher drops the Docker group, and
   no_new_privs keeps it out (`sg` works without the lock and fails with it).
   Dropping a group needs a privilege, so the image has a copy of the server,
   `swe-swe-lock`, with only cap_setgid, which refuses to do anything but lock.
   (First idea: `docker exec`. Dropped, as the session would not be the server's
   child, which ending it and the git login lookup rely on.)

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

## Phase 2: how the server uses it (built)

See `session_shared.go`. A session created as shared gets
`<workspace>/.swe-swe/shared/<id>/` with its own clone and home, and everything
that runs in that folder is locked: the agent, its Terminal, a restart, a side
chat, Files, and the server's own git commands.

- The clone holds committed history only. It is never deleted by the server: it
  may hold work that was not pushed.
- The command and its environment travel inside the lock spec. The recorder
  (`script`) starts a shell before the lock, and BASH_ENV, SHELL or a ";" in the
  extra arguments would have acted there.
- The home gets swe-swe's own MCP servers, hooks and commands, and a CLAUDE.md
  saying that people talk through the chat. Without it Claude refused messages
  typed in the chat as "from a tool". The user's own settings stay out.
- Claude's login is copied without the part that renews it, and copied again
  within a minute of the user's own renewal. If no unlocked Claude runs for
  hours, nothing renews it and the shared one needs that first.
- Only Claude and shell sessions can be shared; not on an MCP-less set-up, and
  only repos with a commit. Asked for: an error. By the repo's last choice: the
  session starts unshared.
- No fork, resume or Agent View yet. Ticking "Shared on" in a running session
  still shares it unlocked, as before; the warning there stays until phase 4.

Tested 2026-12-28 in a throwaway container with the Docker socket mounted: a
Claude chat session answered in the chat, renamed itself, and kept answering
after its first login copy had run out. 17 ways out typed in a shared Terminal
were refused: another repo, the original repo, the workspace, recordings, other
shared sessions, its own spec, the real login (and writing its copy), the real
~/.claude.json, the server's environment, the process list, Docker (three ways),
another session's port, a link out, a machine-wide secret. The web, git and Files
worked, and Files refused a link that leads out.

Not tested: a build of the whole image (the new Dockerfile lines were run on top
of the current one), a real login renewal (the copy was given a short life, the
token stayed the same), the host runtime with a real Claude, a push to a remote.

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
2. DONE: the server starts shared sessions through it: own clone, own home,
   short environment. Closes 1, 2, 3, 5 and 8 above.
3. Tools list and locked helpers. Check 7 above.
4. Agent View; New Session and settings UI; fork and resume; other agents.
5. e2e: a shared session tries every way out in this file and fails.
