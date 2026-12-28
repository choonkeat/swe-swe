# Guest access: guests observe and chat

Status: phase 1 (agent-chat) merged there; phases 2 and 3 built. Sketch:
mockups/lo-fi/2026-12/28-sharing-guest-access.html

Replaces "everyone on the portal has full control of a shared session" in
tasks/2026-12-24-team-portal-shared-sessions.md, and the dropped lock in
tasks/2026-12-28-lock-shared-sessions.md.

## Who is who

- **User**: logged in on the swe-swe that runs the session. Full control.
- **Guest**: everyone who opens it through the team portal.

There are no identities behind this. A request is a guest's if it arrived over a
portal link (`chatSender(ctx) != nil` on the owner's box). The browser has no say.

## Rules

| Where | Guest can | Guest cannot |
|---|---|---|
| Share box | - | One checkbox, no levels. Sessions already shared follow the new rules |
| Chat | Read, write to people, attach files, Copy, Speak | Reach the agent: no quick replies, /clear, unsend, permission answers, mini-app calls, secrets |
| Files | Read and edit any file Files can edit today | Edit unannounced |
| Preview | Use the session's own app | Reach another port through a `{port}` address, or change the pinned app |
| Agent View | Watch | Click, type, paste, resize |
| Terminal, Agent Terminal | Watch | Type, paste, resize, upload, start a Terminal that is not running |
| Session | Leave | End, rename, change settings, save logins or env vars, discard or commit the chat log |

"Another user" and "Another agent session" labels stay as they are: agents that
write to each other need the second, and an older swe-swe in front of a new
agent-chat still uses the first.

Every rule is enforced on the owner's box. Hiding buttons is only for clarity:
a guest's machine may run an older swe-swe that still shows them.

## The agent and guests

- A guest's message is a new event type, `guestMessage`, not a `userMessage` with
  a flag. Everything that queues, waits for, wakes for, counts or replays
  `userMessage` then ignores it without being told to.
- The agent hears nothing about guest messages or guest edits.
- `get_chat_history` leaves both out, so other agents do not read them either.
- The saved chat log keeps both, marked: "from Ann, a guest; not sent to the
  agent" and "Ann edited README.md, +2 -1" (no file contents). An agent that
  opens the log file can read them. Ask aside points agents at that file.
- Accepted: a guest's edit to CLAUDE.md, or to anything the agent or a dev server
  runs, takes effect without the user's OK. Undo restores the file, not what
  already ran. Claude Code may itself note that a file it had read has changed.

## Fail closed

agent-chat is released on its own, so the two can be out of step. An agent-chat
that does not know guests would hand their messages to the agent.

- swe-swe marks the connection as a guest's in its `sender` frame, which the
  browser cannot forge. A new agent-chat answers the WebSocket handshake with a
  header saying it knows guests.
- Without that header swe-swe drops everything a guest sends, and the page says
  the chat is read only until agent-chat is updated.
- An old swe-swe does not mark guests; a new agent-chat then behaves as today.

## Phase 1: agent-chat

1. Sender frame gains `guest`; the handshake answers with the new header.
2. For a guest connection accept only `profile`, `typing` and `message`.
   `message` publishes `guestMessage`: no queue, no read marks, no permission
   answer, no ending of the agent's wait. `clear` and `unsend` are ignored.
3. New event `fileEdited`, published through a new orchestrator tool: who, path,
   lines added and removed, the changed lines, an edit id. A second call with the
   same id replaces the event (more saves, or undone).
4. Page, for everyone: guest bubbles with a dashed edge and the "not sent to the
   agent" label; edit lines that open to show the changes; Undo for the user.
5. Page, for a guest: the notice, "Message people here (not the agent)", no quick
   replies, no agent actions in the menu.
6. Chat log, chat log viewer and `get_chat_history` as above.

Checks: Go tests that a guest message reaches no queue, wait, permission prompt
or history call, including while the agent waits in send_message; the
`agent-sees.txt` sample is unchanged; browser tests as user and as guest side by
side, on desktop and phone sizes.

Built on agent-chat branch `feat/guest-messages`. What swe-swe has to use, where
it differs from the steps above:

- swe-swe marks the guest's WebSocket request with `X-Swe-Swe-Guest: 1`, next to
  `X-Swe-Swe-Sender-Key` (and strips both from what the browser sends). There is
  no `guest` in the sender frame: this way nothing can be sent before the mark.
- The handshake answers `X-Agent-Chat-Guests: 1`. Without it swe-swe must drop
  everything the guest sends.
- The event is `guestEdit`; the orchestrator tool is `guest_edit` with `id`,
  `path`, `added`, `removed`, `diff`, `undone`, `can_undo`, `from_name`, `from_id`.
- Undo: the chat posts `{type: 'agent-chat-undo-guest-edit', id}` to the page
  around it. If it fails, that page answers
  `{type: 'agent-chat-undo-guest-edit-failed', id, error}`.
- agent-chat guards only the WebSocket. Its HTTP addresses (`api/mcp-app/call`,
  `api/mcp-app/allow`, `api/secret`, `api/ctx-only`, `api/upload-rename`,
  `api/export`, `/mcp`) must be refused for guests by swe-swe in phase 2.

## Phase 2: swe-swe, everything read only

Safe to use from here on, before editing exists.

1. One helper, `isGuest(ctx)`, and one list of what a guest may call. Anything not
   on it is 404.
   - `/api/session/`: only the three `*-ready` calls. `end` and `chatlog` go.
   - Agent Chat: page and assets, `/ws`, uploads, autocomplete, changelog, chat
     log path, and viewing mini-apps. Not `/mcp`, mini-app calls and permissions,
     secrets, or `ctx-only`.
2. Terminal WebSocket: a guest's binary frames are dropped (typing and resize),
   and of the text messages only `ping` is handled. The login and signing state
   is not sent to guests. A guest cannot create the Terminal child; the pane says
   it is not open yet.
3. Agent View: for guests the VNC WebSocket is relayed message by message, and
   only what drawing needs passes. Keys, pointer, clipboard and resize are
   dropped; an unknown message type closes the connection. This sits in our
   proxy, so it also covers a remote browser backend. The viewer gets
   `viewOnly` too.
4. Preview: addresses naming a port resolve only if it is the session's own
   preview port, or the port the user pinned. `vhost-pin` and the other control
   paths are refused.
5. Files: saving is refused for guests until phase 3.
6. Page: `guest: true` in the session page data; the notice, the tab hints, no
   End, Rename or settings beyond Leave.
7. The share box text, docs/team-portal.md, a changelog line, and a new ADR.

Checks: a table test over every route and message a guest can send; VNC relay
tests from recorded bytes, split at every position; `make build golden-update`;
`make test`; `make test-e2e-portal` with a guest trying each "cannot" above.

Built, with these differences:

- No `guest: true` in the page data: the page already knows whose machine the
  session is on, and that makes it a guest's.
- Preview has a debug connection of its own for guests. On the shared one a
  guest's page answered the agent's questions about the page, and the agent's or
  the user's navigation moved everybody's Preview.
- The guest's terminal is drawn at the user's size, in smaller letters.
- A guest's git email reaches the agent only with a message in which the user
  quotes that guest: "(Quotes Ann <ann@example.com>, a guest)". agent-chat finds
  the quote by its words and keeps the email in memory only. Words that were
  copied without quoting, and file edits, are not credited.
- The replay of a recorded chat (agent-chat-dist, an old copy) shows guests'
  messages. Phase 3 has to teach it `guestEdit`.
- `status` says `guestChatReadOnly` when agent-chat is too old, for the notice.

## Phase 3: guest edits with Undo

1. The Files proxy handles a guest's save itself: resolve the real file under the
   session's folder, take a per-file lock, read it, pass the save to md-serve,
   read it again. No md-serve release.
2. Consecutive saves of one file by one guest within 5 minutes, with nobody
   else's change in between, are one edit.
3. Old and new content stay in the server's memory, up to 20 MB per session.
   Beyond that the oldest lose Undo and say so. Sessions do not survive a server
   restart, so nothing has to.
4. `POST /api/session/{uuid}/guest-edits/{id}/undo`, for the user only: writes the
   old content back if the file still equals the edit's result, else answers "This
   file has changed since" and changes nothing.
5. If agent-chat cannot show the edit, the save is refused. No unannounced edits.

Built, with these differences:

- Only the old content is kept; of the result, a hash is enough. The change shown
  in the chat counts towards the 20 MB too.
- One lock per session, not per file: saves are short.
- The chat is asked first whether it knows guests' edits. If it then still fails
  to show one, the file is put back.
- The line has the guest's own name, from the profile their page gave the chat,
  if one person of that machine has the chat open; else the machine's name.

Checks: save, group, undo, changed-since, links leading outside the folder,
two guests at once; portal browser test from edit to Undo.

## Order

agent-chat release (phase 1), then swe-swe phases 2 and 3 in one release. Phase 2
alone may go out first. Push, release and restart only on the user's OK.

## To confirm while building

- What guests' pages can do through Preview's own debug connection
  (`__agent-reverse-proxy-debug__`), which the agent's preview tools talk to.
- That x11vnc and the viewer use no message type beyond the ones the relay knows.

## Not in this plan

Sharing that ends by itself, hiding files such as .env from guests, guests adding
or deleting files, telling the agent about edits.
