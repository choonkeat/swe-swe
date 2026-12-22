# Team portal: see and join sessions from other swe-swe machines

Status: DESIGN SETTLED 2026-12-24, build plan approved. all 5 phases built. Origin: session
a22eb19c-2a4f-47b6-addd-577b5d617832 (2026-12-23/24).

## Goal

Any swe-swe can act as the "team portal" (the meeting point) that other
swe-swe machines connect out to. There is no separate portal service. When
connected, you see sessions shared by other machines and join them
from your own swe-swe. May later replace the current Share session feature,
which stays for now: it is the only way in for a guest with no swe-swe.

## Settled by the user

1. The portal is a ROLE any swe-swe can take, built into swe-swe-server, not a
   separate service (confirmed 2026-12-24, replaces the standalone portal
   server). One box with an address the others can reach is the meeting point;
   the others dial OUT to it and stay connected. It stays independent of
   swe-swe-tunnel. Any setup can connect (Docker, dockerless, MCP, MCP-less, single-port, public-hostname, tunnel).
2. Clicking someone's session makes the local swe-swe treat it like a new
   session: it gets local ports, reached however that box already does it
   (port, subdomain, ...). Those ports pipe to the owner's session through the
   meeting point (one hop when the meeting point owns the session). No agent runs on the guest's machine.
3. The guest sees their OWN swe-swe's page, so their localStorage (theme,
   name, layout) still works.
4. Friendly environment: NO permission guards. Everyone connected has full
   control. Read-only mode, people-only notes and per-person access were
   discussed and dropped as too complicated. Do not reintroduce them.
5. When a portal is configured, the New Session and Session Settings modals
   show a checkbox: "[ ] Shared on {hostname}", where {hostname} is the
   meeting point's address. The checkbox starts as
   your last choice for that repo: tick it and later sessions of that repo
   start ticked, untick it and they start unticked. Never-shared repos start
   unticked. (Confirmed 2026-12-24.)
6. Everyone connected sees EVERY session shared on the portal, whatever the
   repo. No repo matching and no "connect a repo" step. (Confirmed 2026-12-24,
   replaces the earlier lean to same-repo only.)
7. Setup is a "Team portal" section in Settings (confirmed 2026-12-24):
   - Host a portal: swe-swe takes the address from the browser's address bar
     and shows one join link containing the team key. If that address is
     localhost, warn and let the user edit it.
   - The join link stays the same, also after hosting stops and starts again.
     A separate "Regenerate" action, available any time, replaces it and
     disconnects everyone who has the old one (user decision 2026-12-24).
   - Join a portal: paste the link. That box's server dials out to the host.
   - Every box, the host included, shows the host's address in
     "Shared on {hostname}".
8. The host accepts connections on ONE fixed path, /swe-swe-portal/connect,
   exempt from the login cookie and authenticated by the team key instead
   (confirmed 2026-12-24). The team key is separate from the login password,
   cannot log in, and reaches only sessions shared on the portal. All other
   paths keep the normal login. The exemption is needed in authMiddleware
   (auth.go) AND in the compose Traefik forwardauth routing, which is a second
   login check in front.

## Smaller defaults (proposed by the agent, all approved by the user 2026-12-24)

1. The session uses the owner's git login. The guest page must not auto-send
   saved credentials, signing key or env on connect
   (`_maybeAutoConnectSecrets` in static/terminal-ui.js). Server storage is one
   bag per (session, host) in cred_store.go, so a guest's send overwrites the
   owner's.
2. Strip swe-swe auth cookies in both directions in the pipe: browsers share
   cookies across ports on localhost.
3. Warn, do not block, when the two swe-swe versions differ. No version check
   between page and server was found.
4. The owner's side pipes only its main port: every panel already has a path
   form there (/proxy/{uuid}/preview, /agentchat, /files, /vnc; see
   single_port.go).
5. Checkbox details: the last choice is kept on the server, so agent-created
   sessions follow it too. Unticking in Session Settings changes that session
   and the repo's default; other live sessions stay as they are.

## Open questions

None.

## Known constraints from reading the code

- Joining is long-lived two-way traffic (WebSockets), not single requests.
  The relay contract in tasks/2026-09-18-cross-box-relay-tunneld-contract.md
  covers one HTTP request per stream only, and no relay code was found in the
  swe-swe-tunnel repo.
- Each joined session uses up a local set of session ports.
- Single-port boxes have no separate address for panels, so panel content
  shares the guest page's address and could read its localStorage. Accepted
  under the friendly-environment decision.
- Not a full mesh: two boxes behind home routers usually cannot reach each
  other, so at least one box must be reachable.
- Meeting point offline or rebooting = joined sessions through it drop until it
  returns. Agents keep running on their owners' boxes. Best on an always-on
  box.
- The meeting point's owner could see all joined traffic. Fits the
  friendly-environment decision.
- Owner's machine offline = its sessions vanish until it reconnects.
- Related: session_share.go, session_address.go, single_port.go,
  static/new-session-dialog.js, tasks/2026-09-18-cross-box-session-comms.md.

# Build plan

Approved by the user 2026-12-24. Phases 1 to 4 are built.

Paths are relative to cmd/swe-swe/templates/host/swe-swe-server/ unless they
start with a repo directory.

## Shape of the solution

    guest browser -> guest box -> (link) -> host box -> (link) -> owner box

- One long-lived outgoing WebSocket ("link") per joined box, dialed to
  /swe-swe-portal/connect on the host. When the host itself is the guest or the
  owner, that side needs no link.
- The link carries many streams. Reuse tunnelMux (agentview_tunnel_mux.go),
  which already does this for remote Agent View.
- The owner serves incoming streams with an in-process http.Handler that only
  answers for sessions currently shared. It does not dial its own main port:
  that port would demand the login cookie. This is how "pipe only the main
  port" is met: one link, no per-session ports needed on the owner's side.
- A joined session keeps the OWNER'S uuid on the guest's box. The owner's
  path-form pages contain /proxy/{uuid}/..., so the same uuid makes them work
  unchanged on the guest's main port.
- A joined session is NOT a *Session. It has no process, recording or
  worktree, and much of main.go assumes those exist. It lives in its own
  joinedSessions map, checked where /session/, /ws/, /proxy/ and
  /api/session/{uuid}/ are routed. A uuid in the local sessions map always
  wins.

New files: portal_state.go, portal_link.go, portal_host.go, portal_member.go,
portal_owner.go, portal_joined.go, each with a _test.go.

## Rules for every phase

1. Write the failing tests first, see them fail for the expected reason, then
   implement, then tidy.
2. Run `make test`. Template changes also need `make build golden-update`, with
   the golden diff reviewed.
3. With no portal configured, behaviour must not change: no new listeners, no
   outgoing connections, no checkbox, no new homepage section.
   /swe-swe-portal/connect answers 404.
4. No http.Transport per request: one per link, closed with the link. Every
   goroutine logs why it ended.
5. One commit or more per phase, on feat/team-portal.

## Phase 1: Connect the boxes

Achieves: box A hosts, box B joins with the link, both know the other is
connected, and B reconnects by itself after a drop. Driven by API only; the UI
comes in phase 2.

Steps:
1. portal_state.go: load and save {sweHomeDir}/portal/state.json, mode 0600,
   atomic write. Holds role (off, host, member), address, team key, a random
   box id and a box display name. Corrupt file = log it, act as "off", do not
   overwrite the file.
2. Join link: https://{address}/swe-swe-portal/connect#{team key}. The key sits
   after the #, so browsers and proxies never send or log it. The member sends
   it as an Authorization header.
3. tunnelMux: add a string target to the "open" message (Agent View keeps
   using port numbers) and per-stream flow control: the receiver grants the
   sender more bytes as it reads. Flow control is on for portal links only,
   because Agent View's two ends can be different versions.
4. portal_host.go: the connect handler. Constant-time key check, reuse of the
   login rate limiter, then WebSocket upgrade. A second connection from the
   same box id replaces the first.
5. portal_member.go: dial out, ping every 30s, reconnect with 1s..30s backoff,
   honour HTTPS_PROXY. Wrong key = stop retrying and report it. Bad
   certificate = report it by name; never skip verification silently.
6. First message on both sides: box id, display name, swe-swe version and
   portal protocol number.
7. auth.go: exempt exactly /swe-swe-portal/connect in authMiddleware.
   docker-compose.yml: a router for exactly that path without forwardauth, like
   the existing swe-auth router.
8. API behind the normal login: GET /api/portal (never returns the key to a
   shared-session guest), POST /api/portal/host, /join, /leave and /regenerate. Add
   /api/portal to the denied list in scopedPathAllowed.

Verify:
- Unit: a stalled receiver pauses the sender and loses nothing (send 64 MB
  through a slow reader); a stalled stream does not block another; Agent View
  mux tests pass unchanged.
- Unit: no key, wrong key and login password as key are all refused; the team
  key is refused at login; neighbours such as /swe-swe-portal/connectX and
  /swe-swe-portal/ still redirect to login.
- Unit, two servers in one process: join, drop, reconnect; host restart;
  duplicate box id.
- Golden diff: only the new router in the compose files.
- Regression: auth_security_test.go and all agentview_tunnel tests unmodified.

## Phase 2: Share and list

Achieves: a "Team portal" section in Settings, the "Shared on {hostname}"
checkbox, and every shared session listed on every connected box's homepage.
Clicking one does nothing yet.

Steps:
1. Session gets a Shared flag, guarded by mu.
2. Per-repo last choice, stored in the same portal directory, keyed by the
   repo's real git common directory, so worktrees of a repo share one choice.
   A folder with no git uses its own path. A re-cloned repo elsewhere starts
   unticked.
3. The default is applied where the server creates a session, so agent-created
   sessions follow it. Terminal child sessions follow their parent and are not
   listed separately.
4. Member -> host: the full list of its shared sessions, sent on connect and on
   change. Host -> members: the merged list. Always whole lists, so a reconnect
   cannot leave leftovers. Each entry: uuid, name, assistant, mode, repo and
   branch label, box id and name, busy state.
5. Link lost = that box's sessions leave the list at once.
6. UI: Team portal section (settings-gear.js, homepage template) with Host,
   Join, Leave, connection state, Copy link and Regenerate link. localhost address = warning
   plus an editable field.
7. UI: checkbox in new-session-dialog.js and in Session Settings, shown only
   when a portal is configured. Homepage section "Shared by your team",
   refreshed by the existing homepage poll.

Verify:
- Unit: remember tick, remember untick, worktrees agree, other running sessions
  unchanged, agent-created session follows the choice.
- Unit: three servers in one process; share, unshare, end and disconnect each
  update every list.
- JS unit tests for the checkbox default and the localhost warning.
- Browser check on a test container: host, copy link, tick, untick, reopen.
- Regression: with no portal, the New Session dialog and homepage show nothing
  new; new-session-dialog and settings-gear e2e specs pass.

## Phase 3: Join, with terminal and chat

Achieves: click a teammate's session and work in it from your own page. First
usable version.

Steps:
1. portal_owner.go: the handler for incoming streams. Allows only a shared
   session's uuid, or a Terminal child whose parent is shared. Allowed routes:
   /ws/{uuid}, /proxy/{uuid}/..., /api/session/{uuid}/..., and a small
   metadata route. Everything else is 404. The check runs per request, so
   unsharing refuses new requests; it also closes that session's open streams.
2. A /ws/ request for a uuid that no longer exists must be refused, never
   create a session. handleWebSocket creates on demand today.
3. Host relay: an incoming stream names a box id; the host opens a stream to
   that box and copies both ways. If the box is the host itself, use the
   handler directly.
4. portal_joined.go: joining asks the owner for the metadata and registers a
   joinedSession. /session/{uuid} renders the guest's own page from it. The
   assistant does not have to be installed on the guest's box.
5. Local ports: a joined session reserves one slot on the GUEST'S box (the
   person joining) in findAvailablePortQuintuple. The owner's box uses only the
   slot the session already has; a host that is only relaying uses none. The
   guest's box opens the same per-pane listeners as a local one (none in single-port
   mode), with the normal login check. Phase 3 wires the chat listener. No free
   slot = the same "no available port" error as a new session.
6. Pipe hygiene: drop the swe-swe login cookie from requests and swe-swe
   Set-Cookie from responses, in both directions; keep the app's own cookies.
   Rewrite Origin and Host so the owner's WebSocket origin check passes.
7. terminal-ui.js: a joined page skips _maybeAutoConnectSecrets, shows whose
   box it is, and hides actions that only work locally (resume, fork, share).
   Saving credentials by hand still works, because everyone has full control.
8. Make uploads_redirect.go recognise joined sessions, so chat attachments
   load.
9. The guest's slot behaves like an existing session's: no idle timeout
   (user decision 2026-12-24). It stays reserved with no page open and while a
   link is down. It is released when the session ends, is unshared, or the
   guest clicks Leave, which closes it on the guest's box only and does not
   end the owner's session. After a reconnect, a session missing from the
   owner's list counts as ended or unshared.

Verify:
- Unit: requests for unshared sessions, recordings, /api/repos,
  /api/server/*, /api/session/new and /mcp are all refused over a link.
- Unit: an ended uuid does not create a session on either box.
- Unit: login cookies are removed both ways; an app cookie survives.
- Unit: local uuid wins over joined; the slot is released in each case in
  step 9 and kept when idle or while a link is down; Leave does not end the
  owner's session; a full box reports the error.
- Three servers in one process: type in the terminal, see the output; open a
  Terminal child; send a chat message; upload and open an attachment.
- JS unit: a joined page sends no set_credentials, set_signing_key or set_env
  on connect, including after a reconnect.
- Regression: session_scope_enforce, session_share, session_port_proxy and
  websocket_proxy tests pass unmodified.

## Phase 4: Join, with the other panels

Achieves: Preview, Files and Agent View work in a joined session, on normal
and single-port boxes on either side.

Steps:
1. Split startPerSessionProxyListeners into "build the pane handlers" and
   "bind the ports". An owner in single-port mode binds no ports but must still
   have handlers to serve.
2. The stream target names the form wanted: path form (/proxy/{uuid}/...), or
   port form (pane name, unprefixed paths). The guest's port listeners use the
   port form, so apps with absolute links work as they do locally. The guest's
   main port uses the path form.
3. Wire Preview, Files and Agent View listeners on the guest. /__probe__ is
   answered locally.
4. Forward the readiness and start calls (vnc-ready, files-ready,
   preview-ready, browser/start) to the owner.
5. Preview subdomains (vhost): pass the browser's original Host to the owner as
   data so the existing demux can use it.

As built:
- The stream target stays the owner's box id. The form is in the path of the
  HTTP request inside it: /proxy/{uuid}/{pane}/... or
  /swe-swe-portal/pane/{uuid}/{pane}/... (portal_owner.go).
- browser/start is not forwarded. Only the agent calls it, on its own box and
  with its own key; no page does.
- An address that only names the guest's box (its reach domain, or
  {port}.{hostname}) is replaced by a marker, or the owner's box would take it
  for the name of an app or one of its own ports.

Verify:
- Unit: each pane in both forms, including WebSocket upgrades, a redirect, a
  range request and a large Files download.
- Matrix, two servers in one process: owner normal/single-port x guest
  normal/single-port.
- Browser check: an app with absolute links in Preview, edit a file in Files,
  click inside Agent View.
- Regression: proxy_listener, preview vhost and single-port tests unmodified;
  make test-e2e-single-port and make test-e2e-wildcard.

## Phase 5: Prove it for real

Achieves: confidence across three separate boxes, and clear messages when
something is wrong.

Steps:
1. Version warning on the joined page when the two boxes differ. A different
   portal protocol number is reported the same way. Neither blocks.
2. Messages for: host offline, owner offline, session ended, session unshared,
   wrong team key, untrusted certificate.
3. scripts/e2e-portal.sh, target test-e2e-portal, spec e2e/tests/portal.spec.js:
   three containers, host, owner and guest, where owner and guest cannot reach
   each other. Add it to test-full-e2e.
4. Slow-link check: add delay and a bandwidth limit, then type in the terminal
   while a large file downloads.
5. Docs: a user page in docs/, an ADR for "a role, not a service", the
   in-container swe-swe docs, and a one-sentence CHANGELOG entry.

As built:
- The slow-link check is TestPortalTypingDuringDownloadOnSlowLink, in make
  test. It showed a key taking 6.5 s on a 2 Mbit/s upload with two downloads, so
  links now limit the bytes on the way (portal_pace.go, a new "ack" message).
  About 0.2 s now.
- Ended and unshared are told apart by asking the owner's box. It only answers
  that for a session that was shared before.
- The untrusted-certificate message is covered by a Go test, not in e2e.

Verify:
- make test-e2e-portal: share, join, type, chat, all panels, unshare, restart
  the host mid-session and recover.
- make test-full-e2e.

## Risks

1. Existing Docker installs need a re-init and restart before they can host:
   the Traefik exception lives in the generated compose file. Joining does not
   need it.
2. A host with a self-signed certificate will be refused by members that do not
   trust it. The plan reports this clearly; it does not add a way around it.
3. Everything is relayed, so Agent View through a slow host will feel slow.
4. The team key is readable by agents running on the box, like other files in
   that home directory.
5. Replacing a leaked team key (Regenerate) means everyone has to re-join with
   the new link.
