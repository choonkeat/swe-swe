# Ask aside: side conversations that start pre-loaded and can come back

> **2026-12-19: Bring back was removed** (Phases 3 and 4, P3, decisions 3, 5
> and 6 below) after the first live test, at the user's request. The card,
> the drafted summary and the side-log handling were too much machinery; a
> simpler way to reference one session from another is to be designed later.
> Phases 1 and 2 (Ask aside, OriginUUID) stay.

## Goal

While reading a chat, the user selects text and asks a side question WITHOUT
derailing the current thread. A new session opens in a new tab with its first
message already sent (the quote + the question + where the original chat log
lives). Optionally, the user later clicks **Bring back** in the side session,
which drops a card into the original chat linking the whole side conversation
(the conversation matters, not just the final answer).

## Decisions (settled in chat 2026-12-16/17)

1. Entry point: an **Ask aside** button next to the existing "Draft reply"
   selection button. It sends the first message for you (no "open tab, then
   press send").
2. The side session is FRESH (not "Fork from here", which copies the whole
   conversation). It gets a pointer to the original chat log file and reads it
   only if it needs to.
3. **Bring back** carries the whole side conversation: a card in the original
   chat with the starting quote, message count, link to the side log, and a
   short editable summary pre-filled into the original chat's text box. The
   user edits and sends it. Can be clicked more than once.
4. Bring back is OPTIONAL. A side conversation never brought back behaves
   exactly like a normal session.
5. Gear > End session dialog is UNCHANGED (muscle memory): same three choices,
   same order. Only addition: in a side session that WAS brought back, the
   Discard choice shows one warning line: "The original chat links to this
   conversation. Discarding breaks that link."
6. Logs: when the ORIGINAL chat log is committed, any brought-back side logs it
   links that are still uncommitted get frozen, scrubbed, and committed in the
   same commit. Side logs never brought back are left alone.

## Reusable pieces (also wanted by /swe-swe:assistant-mode)

The Triage/Assistant session will reuse these, with "the user's request" in
place of "a quoted selection". Build them as standalone primitives; Ask aside
is just the first caller.

- **P1 Start with a first message**: create a session and deliver a first chat
  message to it, waking the agent. Input: repo/branch/assistant (default: same
  as parent), first message text. Output: new session uuid + URL.
- **P2 Parent link**: a session records `ParentUUID` (the chat it came from).
  Visible to its agent-chat page (so it knows where Bring back goes) and to the
  server (so it can find the parent's log). Set by P1; nothing else changes.
- **P3 Bring back card**: from a child session, post a card into the parent's
  chat: {child uuid, child log path, starting quote or request, message count,
  summary}. Parent chat renders it as a card and pre-fills the summary into the
  text box.

## Existing code to build on

swe-swe server (`cmd/swe-swe/templates/host/swe-swe-server/`):
- `getOrCreateSession(SessionParams{..., InheritCredsFrom: parentUUID}, true)`
  -- MCP `create_session` (main.go ~10494) already creates a session eagerly
  and inherits parent git creds. P1 builds on this.
- `POST /api/session/new` -> `handleNewSessionAPI` stages a new session from
  form values (main.go ~8912). Browser-side P1 entry can mirror it.
- `pushChatMessageFrom(port, text, senderUUID)` + `wakeAgentForQueuedChat(sess)`
  -- what MCP `send_chat_message` uses (main.go ~10909). P1 delivery and P3
  card delivery both reuse these.
- End dialog: `static/terminal-ui.js` ~1056 (`settings-end-chatlog-note`).
- `/api/fork/` + per-bubble "Fork from here" -- precedent for opening a new tab
  from an agent-chat bubble via `parent_url` / `fork_session` iframe params.

agent-chat (`/repos/agent-chat`):
- "Draft reply" selection button + selection-to-markdown: `client-dist/app.js`
  ~6452. Ask aside reuses the selection-to-markdown function.
- `GET /api/chatlog-path` returns this chat's log file path (relative to cwd).
- `chatlog_close` tool returns the exact paths to stage; the commit command is
  `cmd/swe-swe/slash-commands/swe-swe/commit-session-chat-log.md` (swe-swe).

## Phases

### Phase 1 -- P1 + P2 on the server (swe-swe) [DONE]

1. [x] Add `ParentUUID string` to `SessionParams` / `Session`; persist it in the
   session metadata so it survives a server restart and shows in
   `list_sessions`.
   DONE as `OriginUUID` (metadata `origin_uuid`, list_sessions/status
   `originUUID`): `Session.ParentUUID` already exists and means "terminal
   child sharing the parent's ports", so reusing it would give side sessions
   that sharing.
2. [x] New endpoint `POST /api/session/{parent-uuid}/aside` with `text` (the full
   first message). It creates the child (same repo dir, assistant, branch as
   parent; `InheritCredsFrom` + `ParentUUID` = parent), waits until the
   child's agent-chat answers, pushes `text`, wakes the agent, returns
   `{uuid, url}`.
   DONE in `session_aside.go`: `startSessionWithFirstMessage` (P1) returns
   `{uuid, url, delivered, error?}`; message pushed unstamped (user's words);
   wake fires even with a tab attached; shared-session guests get 403. Retry
   deadline is the existing `chatPushWait` (60s). Fallback is
   `delivered:false` -- pre-filling the text box needs agent-chat (Phase 2).
3. [x] MCP: add optional `first_message` to `create_session` that does the same
   (this is what assistant-mode will call; parent = caller).
   DONE: `createSessionTool`; result adds `url`, `delivered`, `originUUID`,
   `error?` only when `first_message` is given.
4. [x] Pass `parent_session=<uuid>` into the child's agent-chat iframe URL (same
   way `fork_session` is passed).
   DONE: status frame `originUUID` -> `setAgentChatSessionParams` in
   `static/modules/url-builder.js`.
- Verify: `make test`; unit tests for ParentUUID persistence and for "message
  delivered after agent-chat becomes ready" (inject a slow-ready fake).
  DONE 2026-12-17: `make test` EXIT=0; live e2e (simple mode) -- aside POST
  delivered in 7s, agent woke and answered, iframe has `parent_session`,
  metadata has `origin_uuid`. Log: `tasks/2026-12-17-ask-aside-side-conversations-phase1.log`.
  PHASE 1 COMPLETE.
- Risk: agent-chat not yet listening when we push. Retry with a deadline
  (~30s); on failure the child still opens and the user sees the message
  pre-filled in the text box instead (fallback, logged).

### Phase 2 -- Ask aside button (agent-chat) [DONE]

1. Next to "Draft reply", add **Ask aside** (only when the iframe has
   `fork_session`, i.e. running inside swe-swe).
2. Click -> small inline box: the quote (read-only) + a question field + Send.
   Cmd/Ctrl+Enter sends.
3. Send builds the first message:
   ```
   Side question about another conversation.
   Original chat log: <path from /api/chatlog-path> (read it if you need more context)
   Quote:
   > ...
   Question: <typed question>
   ```
   ~~POSTs to `/api/session/<fork_session>/aside` on the parent origin, opens
   the returned URL in a new tab.~~ Replaced 2026-12-17 (user: "Use a link"):
   Send is a plain link, opened in a new tab, to
   `<parent origin>/api/session/<fork_session>/aside#text=<message>`. A
   cross-origin POST from the iframe would need CORS, and opening the tab only
   after a ~7s POST gets popup-blocked. The fragment never reaches the server
   (stays out of logs).

Steps (decided 2026-12-17):

1. [x] swe-swe: `GET /api/session/{uuid}/aside` serves a small launch page with
   no side effects. Its script reads `#text=`, POSTs it to the same path (the
   Phase 1 endpoint, same origin), then replaces itself with the returned
   session URL. Errors are shown on the page. Pure logic in
   `static/modules/aside-launch.js` (node-tested).
2. [x] agent-chat: **Ask aside** button next to "Draft reply", only when
   `fork_session` is set. Click opens an inline box: quote (read-only),
   question field, Send. Cmd/Ctrl+Enter sends. Chat-log path is fetched when
   the box opens, so Send stays a synchronous click (no popup block).
3. [x] agent-chat: first-message format (above) + link builder; Send is an `<a
   target=_blank>` whose href is kept current as the user types.
   DONE steps 2+3: agent-chat 7d3028f on branch `aside-thread`
   (`/repos/agent-chat/worktrees/aside-thread`), e2e/ask-aside.spec.cjs 3/3.
4. [x] Live check: agent-chat Playwright e2e (button, box, href + decoded
   message); swe-swe e2e container: open a hand-built aside link, child
   session starts and its agent gets the message. (The container runs the
   PUBLISHED agent-chat, so the button itself is only checked in agent-chat's
   own e2e until it is released.)
- Verify: Playwright e2e in agent-chat for the button + message format;
  swe-swe e2e that a side session actually starts and its agent receives the
  message.
  DONE 2026-12-17: swe-swe `make test` EXIT=0 (985 pass); agent-chat
  `make test` EXIT=0 (332 e2e pass, 1 pre-existing skip); live e2e: link ->
  launch page -> new session with message delivered, agent answered.
  agent-chat change is on branch `aside-thread` (7d3028f), NOT released --
  the button reaches users only after an agent-chat publish.
  Log: `tasks/2026-12-17-ask-aside-side-conversations-phase2.log`.

### Phase 3 -- Bring back (P3) [DONE]

1. In a child session (iframe has `parent_session`), show a **Bring back**
   button in the chat header.
2. Click -> the child's agent writes a short summary (ask via the existing
   chat path: a server-pushed request; or v1: user-editable empty summary --
   decide in this phase, see Open questions).
3. Server endpoint `POST /api/session/{child}/bring-back` pushes a card event
   into the parent's agent-chat: {child uuid, child log path, quote, message
   count, summary}. Parent agent-chat renders it as a card (link to the child
   session / log) and pre-fills the summary into the text box. User sends it
   themselves, so the main agent sees the link + summary.
4. Record in the child that it has been brought back (for the Discard warning).
- Verify: e2e: parent shows card, text box pre-filled, card link opens child.

Decided 2026-12-17: option A -- the child agent writes the summary.

Steps:

1. [x] agent-chat: orchestrator tool `post_card` publishes a persisted "card"
   event {kind: "bringBack", child_session, child_url, log_path, quote,
   message_count, summary}. The md chat-log export renders it (a "SIDE
   CONVERSATION" block with the log path -- what Phase 4 reads back). Go tests.
2. [x] agent-chat: the browser renders the card (quote, N messages, link to the
   side session, log path, summary, "Put summary in text box"). A card that
   arrives LIVE appends a draft to the text box (link + summary); a replayed
   card does not. e2e.
3. [x] agent-chat: **Bring back** button in the chat header when the iframe has
   `parent_session`. Click sends an ordinary user message into THIS (side)
   chat asking the agent to write a 3-6 line summary and call the swe-swe
   tool `bring_back` with it. e2e.
4. [x] swe-swe: MCP tool `bring_back(summary)`; caller = the side session (auth
   key). Needs OriginUUID and a live origin with agent-chat, else a clear
   error telling the agent to hand the summary to the user. Collects log path
   (chatlog_status), message count + starting quote (first user message's
   Quote: section) from the side chat's history, posts the card to the
   origin's agent-chat, records `brought_back_at` in the side session's
   metadata (Phase 4's Discard warning). Does NOT wake the origin's agent --
   the user sends the summary. Go tests with a stubbed orchestrator.
5. [x] Verify: both `make test`; a swe-swe integration test that drives a real
   agent-chat binary (skipped unless AGENT_CHAT_BIN is set) for the
   swe-swe -> post_card hop. The full click-through needs the released
   agent-chat (swe-swe always runs the latest published one), so it is
   checked after release.

### Phase 4 -- Logs + End dialog [DONE]

Revised 2026-12-19 (user approved): each chat has its own agent-chat
process, so the parent's agent-chat cannot freeze a child's log. swe-swe
does it instead, and finds the children by origin_uuid + brought_back_at.
A side log already committed on its own: unchanged -> nothing to stage;
changed -> scrubbed and committed again.

1. [x] agent-chat: orchestrator tools `chatlog_close` (freeze, return paths;
   names an untitled log with the given title) and `chatlog_reopen` (re-arm a
   frozen log with full backfill; a discarded log stays discarded).
2. [x] swe-swe: bring_back records the side log path (`brought_back_log`) and
   re-opens a frozen side log first. New MCP tool `close_side_logs`: for each
   side session brought back to the caller -- live: freeze via chatlog_close,
   return its paths; ended: return the recorded log path if it still exists.
3. [x] `/swe-swe:commit-session-chat-log`: call close_side_logs after
   chatlog_close; scrub + commit those paths in the same commit.
4. [x] End dialog: in a brought-back side session, one warning line under
   Discard. Status payload carries `broughtBackAt`.
5. [x] Verify: both `make test`; real-binary integration test; manual End
   dialog run in the test container.

Original plan:

1. `chatlog_close` in the parent also returns the paths of brought-back child
   logs that are still uncommitted (agent-chat knows them from its own card
   events), freezing each. The commit command then scrubs and commits them in
   the same commit -- update `commit-session-chat-log.md` wording to say so.
2. If a child is still running, its log is frozen as-is; later appends ride the
   next Bring back + parent commit.
3. End dialog: in a brought-back child, add the one warning line under Discard.
   Nothing else changes.
- Verify: `make build golden-update` (slash command + template change); unit
  test for the linked-log path list; manual run through the End dialog in the
  test container.

## Open questions (decide before the phase they block)

- Phase 3: who writes the summary -- the child agent (better, slower, needs a
  request/answer round-trip) or the user (v1, simpler)?
- Phase 1: should the side session default to the parent's repo/branch, or ask?
  (Proposed: same as parent, no question asked.)
- Phase 4: a child log already committed on its own -> parent commit skips it
  (proposed); confirm.

## Rough size

- Phase 1: ~3 hours. Phase 2: ~2 hours. Phase 3: ~4 hours. Phase 4: ~3 hours.
