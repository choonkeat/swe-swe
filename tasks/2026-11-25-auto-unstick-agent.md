# Auto-unstick an agent that is not reading the chat

Source discussion: agent-chat session 60caa4be (2026-11-25). Conclusion there:
this is a swe-swe-only fix; agent-chat already exposes everything needed.

## Reassessment 2026-11-29 (overrides the text below where they differ)

Bases: swe-swe main ac2915ae3 (unmoved; origin/main is behind it). agent-chat
main 9961dc6 = 0.21.1; from bca638a only paste/quote UI and release files
changed, nothing this plan depends on. Session 60caa4be has ended.

Corrections:
1. "Unread" must mean no `userMessagesRead`. `chatHasUnreadMessage` stops at
   `userMessagesConsumed` (handed over), so a message taken by a dead
   send_message counts as settled. A dead waiter can also make agent_waiting
   say true. Neither may veto a wake once a message was handed over but unread.
   Documented: agent-chat tasks/2026-08-01-read-receipt-lies-on-terminal-breakout.md
2. Claude/CodexIsTailActive answer "is a tool call unresolved?", NOT "did the
   turn end?". A thinking agent reads as inactive. Busy => never wake;
   not-busy proves nothing. ClaudeIsTailActive also scans the whole transcript,
   so call it only when a wake is otherwise due.
3. 20s is too short. Hand-over to read took 4-16s in this healthy session
   (n=7). Start at 60s.
4. Type agent_waiting's `nudge`, not the local const (fallback only): see
   tasks/2026-09-05-agent-chat-owns-the-nudge-text.md. Not yet done.
5. Keep the browser's first-message typing; removing it delays every first
   message by the threshold. Dedupe instead.
6. Never type if a permission prompt, sign-in or half-typed line may be on
   screen: Enter could answer it. Screen quiet alone cannot tell; this needs a
   positive "empty input prompt" check per agent. No match => no typing, show
   the link only.
7. Cursor must track outstanding ids across polls; get_chat_history(cursor)
   returns only newer events.

Verified live on 0.20.0: unknown orchestrator tool => RPC error
(-32602), which callAgentChatOrchestrator returns as an error. Note that
function ignores result.isError.

Unverified: a still screen meaning idle (any agent); sign-in/error matching
(no isApiErrorMessage:true entry in this box's transcripts).

Revised order: (1) unread detection + "Agent stuck?" link, no typing;
(2) auto-wake behind the positive empty-prompt check, Claude first;
(3) name the reason.

## Problem

A user types in Agent Chat, the message stays dim (unread), and nothing
happens. They are on another tab, or do not know that "... -> Send as
interrupting" exists. The fix today is manual.

## What exists already (verified in code)

- `wakeAgentForQueuedChat` (main.go ~9811): types `check_messages; reply me
  with a send_message` + Enter after 4s, but ONLY when no browser is attached
  (`sess.ClientCount() > 0` returns early) and only for server-pushed
  messages (send_chat_message, commit-then-end).
- The browser types its wake-up line ONCE per page load
  (`_chatBootstrapped` in static/terminal-ui.js ~5462). Every later message
  typed in the chat relies on the agent being parked in send_message.
- So: browser attached + agent's turn ended (error, /login, or just stopped)
  = every later chat message strands. This is the main gap.
- Guards already written and reusable: `agentIsParkedOnChat` (agent_waiting),
  `chatHasUnreadMessage` (get_chat_history: userMessage minus consumed/deleted).
- Yes/no permission prompts already reach the chat via Claude channels
  (agent-chat channel.go). Out of scope here.
- Idle-vs-busy: `sessionTailBusy` / forkconvo tail classifiers read the
  agent's transcript (claude, codex). "Busy" there = unresolved non-chat
  tool call.

## Rules the fix must keep

1. Never interrupt real work. A message waiting while the agent runs a long
   command is normal: it arrives with the next send_progress.
2. Never type into a sign-in flow or answer a question for the user.
3. Wake at most once per unread message; give up and tell the user if that
   does not work.
4. One code path for browser and no-browser, so text is never typed twice.

## Steps

### Step 1: one server-side watcher per session (about half a day)

- Replace the one-shot goroutine in `wakeAgentForQueuedChat` with a per-session
  watcher that runs whenever the session has an agent-chat port, browser or
  not.
- Every ~5s: if the oldest unconsumed user message is older than 20s, AND the
  agent is not parked (`agentIsParkedOnChat`), AND the agent is idle (step 2),
  type the wake-up line once for that message id.
- Remove the browser's `_chatBootstrapped` typing (or have it defer to the
  server) so the two never both type.
- Log every wake with session, message id, and reason.
- Tests: extend chat_nudge_test.go -- browser attached no longer suppresses;
  same message id never woken twice; busy agent never woken.

### Step 2: "is the agent idle?" (about 2 hours)

- Main signal, all agents (Claude, Codex, Gemini, Goose, Aider, OpenCode,
  Pi): terminal output quiet for ~15s. Working agents animate a spinner or
  timer, so a quiet terminal means a stopped agent. Verify this per agent
  before relying on it (Aider may not animate).
- Extra check where a transcript reader exists (Claude, Codex via forkconvo
  `*IsTailActive`): the turn ended with no pending tool call. Other agents
  run on the terminal signal alone.
- Steps 1-3 are agent-neutral otherwise: unread state and agent_waiting come
  from agent-chat, and the wake line is plain typed text (already verified on
  Claude and Pi). Step 4's error/sign-in matching is per agent; Claude first.

### Step 3: tell the user when waking did not work (about 2 hours)

- If the message is still unconsumed 15s after the wake, push one chat
  message (server-stamped, like send_chat_message): "The agent is not
  responding. It may need you in the Agent Terminal." and mark the session
  tab (reuse the tab-title turn indicator).

### Step 4: name the reason: sign-in or error (about half a day)

- Read the transcript tail for Claude's error entries (`isApiErrorMessage:
  true`; "/login" in the text). No real sample exists on this box yet --
  capture one before writing the matcher.
- Sign-in needed: skip the wake, push "The agent needs you to sign in. Open
  the Agent Terminal and type /login."
- Temporary error (overloaded / network): wake with "retry your last step",
  at most 3 times, 30s apart, then fall back to step 3.

## Order

Step 1 + 2 fix the common case and ship together. Step 3 next. Step 4 last,
after a real error sample is captured.
