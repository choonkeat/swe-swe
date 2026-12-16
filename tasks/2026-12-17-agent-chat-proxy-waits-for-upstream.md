# Agent chat proxy: wait for agent-chat instead of answering 502

Source: agent-chat session, 2026-12-17 ("drastically improve Agent Chat boot
up time"). Bases: swe-swe main dbbea28f7, agent-chat 0.22.0.

## Problem (measured)

| Stage | Time |
|---|---|
| claude start -> agent-chat process spawned | 0.7-1.3 s |
| agent-chat exec -> HTTP answering | 13 ms (29 ms via swe-npx) |
| swe-swe UI notices it is up | 2 s, 6 s or 14 s |

`static/terminal-ui.js` (~line 2325) calls `probeUntilReady(acPathUrl + '/',
{ baseDelay: 2000, maxDelay: 30000 })`. It probes at t = 0, 2, 6, 14, 30 s.
The first probe almost always lands before Claude has spawned MCP, so
`agentChatProxyHandler` (main.go ~2048) answers 502 + `agentChatWaitingPage`.
If agent-chat binds at 2.1 s, the next probe is at 6 s.

The same 502 hits agent-chat's own WebSocket reconnect after a crash or
`/mcp` reconnect: `handleWebSocketRelay` (main.go ~2136) dials once and
returns 502. The probe never re-runs after the first success
(`_agentChatAvailable` is never reset), and it should not: re-probing would
only end in an iframe reload, which throws away the chat page's state. The
page already reconnects its own WebSocket.

## Fix: hold the request until upstream answers

Server-only change. No client change needed: `fetch` and WebSocket have no
default timeout, so a held first probe or reconnect just resolves late.

1. Add `waitForUpstream(ctx, host string, max time.Duration) bool`. It does a
   TCP dial to `host` every 50 ms until one succeeds, `ctx` is done, or `max`
   passes. Return true on success.
2. `agentChatProxyHandler`: when `agentChatClient.Do` fails with a
   connection error (refused/reset, not a timeout on a live upstream), call
   `waitForUpstream(r.Context(), target.Host, 20*time.Second)`. On true,
   retry the request once. Only fall back to 502 + waiting page after that.
   - Retry only when the body is replayable: GET/HEAD, or `r.GetBody` set.
     Otherwise 502 as today.
3. `handleWebSocketRelay`: when `dialer.Dial` fails, call `waitForUpstream`
   the same way and re-dial once before giving up with 502.
4. Keep the hold under any tunnel or Traefik idle timeout on the path
   (check both; 20 s assumes nothing in front cuts sooner).
5. Optional, same PR: the waiting page's `setInterval(checkApp, 3000)` can
   become a single held HEAD; the held request now does the waiting.

## Verify

- Unit: handler with an upstream that starts listening 300 ms after the
  request arrives -> 200 within ~350 ms, not 502.
- Unit: upstream never comes up -> 502 + waiting page after the hold, and
  the request context being cancelled (client gone) stops the dial loop.
- Unit: the WebSocket relay retries the dial after the upstream binds.
- Manual: new session. The chat tab should appear about 1-1.5 s after the
  session starts (Claude's MCP spawn time), down from 2-14 s.
- Manual: `/mcp` reconnect agent-chat with the chat open. The page should
  reconnect without reloading, within about 1 s of agent-chat being back.

## Compat

Works with any agent-chat (proxy-only). agent-chat is shortening its own
WebSocket reconnect backoff separately (same session) so it is fast against
an older swe-swe too; the two do not conflict.
