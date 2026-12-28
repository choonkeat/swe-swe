# Team portal: recordings of shared sessions

Status: BUILT 2026-12-28 on feat/portal-shared-recordings, not merged. Extends
tasks/2026-12-24-team-portal-shared-sessions.md.

## Goal

A recording of a session that was shared on the team portal is listed on the
homepage of every connected swe-swe, the host included, while its owner's
machine is connected. The host stores no copies.

## Rules

1. Listed = the session was still shared when it ended. Unticking the box
   before that keeps the recording private.
2. The whole recording is shared, also what came before the box was ticked.
3. Chat, Terminal, Agent, and Stop sharing. Keep, Rename, Delete and Resume stay
   with the owner. Viewing takes no session place.
4. Recordings made before this version are not listed.
5. Anyone on the portal can stop sharing any recording, for everyone (user
   decision 2026-12-28). The owner keeps the file. Nothing shares it again.

## How

- `shared_on` in the recording's metadata, written when a session is created
  and on every change of the box, not when it ends. So a crash, a kill or a
  server restart needs nothing special, and `ending` does not matter.
- A recording is listed once its session's process is finished. While the
  session runs, its recording answers 404 to teammates.
- A new link message, op "recordings", beside "sessions". Older boxes ignore
  unknown ops, and it is only sent when it changes, unlike the session list,
  which changes with every busy/idle turn. The list travels whole. Limits: the
  newest 200 per box and 1000 in all, because a link message may be 4 MiB.
- The host stamps whose recording it is from the link it came over.
- The owner's box serves GET /recording/{uuid}[/chat|/chat.events.jsonl|
  /session.log] and /recording/{uuid}-{terminal uuid}[/session.log] over the
  link after reading `shared_on` again, so a guessed uuid of an unshared
  recording is a 404, and so is one deleted a moment ago.
- The guest's box passes the same /recording/ URLs on for listed recordings, so
  the playback pages work unchanged. A recording of its own always wins.
- Stop sharing: POST /api/portal/recordings/{uuid}/unshare. The guest's box asks
  the owner's over the link; the owner's removes `shared_on` from the metadata.
  Changes to a finished recording's metadata hold one lock, so a rename at the
  same moment cannot bring `shared_on` back.
- /api/portal is polled every 3 s and only carries a tag of the list; the page
  fetches /api/portal/recordings when the tag changes.

## Checks

1. Go tests: listing (shared, unshared, running, other portal, crashed),
   metadata, spreading over three boxes, serving and refusing.
2. `make build golden-update`, golden diff, `make test`.
3. `make test-e2e-portal`, with the owner's and the host's own recordings.
