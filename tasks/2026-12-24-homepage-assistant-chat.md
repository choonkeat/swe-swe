# Homepage assistant chat

Goal: type a request (text, files, mic) on the swe-swe homepage and have the
assistant session (`/swe-swe:assistant-mode`) answer it on the same page.

Sketch: `mockups/lo-fi/2026-12/24-homepage-assistant-chat-box.html`

## Decisions (user, 2026-12-24)

1. The homepage embeds the REAL agent-chat, not a homepage-only textarea.
2. No session starts before the first Send.
3. The session list stays underneath and works when the assistant does not.
4. First message works "like Ask aside": with no assistant running, an
   agent-chat process with NO agent serves the text box in a new starter mode.
5. Finish with screenshots and a video. Publish/push only when asked.

## Facts the design rests on

- Aside mode mic = dictation into the box; Send is always a tap. Starter mode
  copies that. Hands-free voice works once the assistant runs.
- `/proxy/{uuid}/agentchat/` is same-origin and works on every deployment, so
  the homepage uses only that form. `starter` takes the uuid's place for the
  agent-less process. Shared-session guests are refused by scopedPathAllowed.
- agent-chat turns "Attached files:" lines into real attachments only for
  messages starting "Side question about". Starter files are passed as a
  structured `files` argument instead of widening that text match.
- An idle agent is woken by the PAGE (terminal-ui.js answers agent-chat's
  postMessages by typing into the PTY). The homepage has no PTY, so the server
  must do it. Without this, later messages sit unread.
- `Assistant` name prefix = how an assistant is found. The homepage names the
  session `Assistant` at creation, so it is found before the agent renames it.

## Phase 1: agent-chat starter mode (branch homepage-starter in agent-chat)

Achieves: `?starter=1` in a frame gives the real composer, whose Send hands the
message to the host page and never to the queue.

1. Go: `send_chat_message` takes optional `files: [{path, type}]`, each adopted
   with adoptUpload (upload-folder check kept). A file that cannot be adopted
   is listed in the text, never dropped silently.
2. Page: starter mode hides messages + header; handleSend and voice results
   branch as asideMode does. Messages to the host:
   - `agent-chat-starter-ready` once connected
   - `agent-chat-starter-height` when the box grows
   - `agent-chat-starter-send` {text, files:[{path,type,name,size}]}
   From the host: `agent-chat-starter-failed` unlocks with text + files intact.
3. Page: with `links=parent`, a click on a parent-origin `/session/` or
   `/api/fork/` link posts `agent-chat-open-link` instead of opening a tab.

Verify: red-first Go tests for `files` (adopted, refused path, text-only
unchanged); Playwright spec for ready/send/failed/voice-in-box/links and that
nothing is queued. Full `make test`; ask-aside and paste specs guard regressions.

## Phase 2: swe-swe server (homepage_assistant.go)

1. `findAssistantSession()`: live, chat, not a child, not ending, name prefix
   `Assistant`; newest wins.
2. Starter process: one per server, `swe-npx -y @choonkeat/agent-chat
   -no-stdio-mcp`, free port, no export dir or event log in its env, own process group,
   exit always logged. Stopped once an assistant runs and at server shutdown.
3. Routes (owner-only, POSTs require application/json):
   - `GET  /api/homepage/assistant` -> {uuid, url, chatPath} or {} ; no side effects
   - `POST /api/homepage/assistant/starter` -> starts/reuses it, {chatPath}
   - `POST /api/homepage/assistant` {text, files, assistant?} -> under one lock:
     existing assistant gets the message, else startSessionWithFirstMessage with
     `/swe-swe:assistant-mode <text>`
   - `POST /api/homepage/assistant/input` {uuid, action, text} -> nudge,
     interrupt, clear, permission; same keys terminal-ui.js types
   - `/proxy/starter/agentchat/` -> the starter process

Verify: red-first Go tests with spawnSession/orchestratorCall stubbed: finder
rules, two concurrent sends make one session, files forwarded, guest refused,
GET spawns nothing, input key sequences, starter env and exit logging.

## Phase 3: homepage

1. `static/modules/homepage-assistant.js`: injected-effects state machine
   (idle, starter, starting, running, down) + unit tests.
2. Section above Active Sessions in `selection.html`, wired by
   `static/homepage-assistant.js`. Hidden until something is ready, so an old
   agent-chat (no `starter-ready`) leaves today's homepage.
3. Messages accepted only from our own iframe window and origin.
4. Collapse state kept in localStorage. Failure returns text + files to the box.

Verify: node tests; `make build golden-update` and review the golden diff;
`make test`.

## Phase 4: real browser proof

1. e2e-simple container with the locally built agent-chat.
2. Check: no assistant, attach + paste + dictation path, Send, starting,
   running, second message wakes an idle agent, Join link same page, assistant
   ended, starter failing, phone width, session list usable throughout.
3. Screenshots of each state + a video. Shut the container down.

## Known limits

- git credentials live in the browser and are sent by a session page, so an
  assistant started from the homepage has none until its page is opened once.
- Needs an agent-chat release before users see it.
