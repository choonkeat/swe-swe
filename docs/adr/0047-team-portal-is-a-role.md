# ADR-0047: The team portal is a role, not a service

**Status**: Accepted; "full control" is replaced by [ADR-0049](0049-portal-guests-observe-and-chat.md)
**Date**: 2026-12-24
**Research**: [tasks/2026-12-24-team-portal-shared-sessions.md](../../tasks/2026-12-24-team-portal-shared-sessions.md)

## Context

Teammates want to see and work in each other's sessions. Their machines mostly
cannot reach each other: laptops behind routers, boxes with one open port. They
need a meeting point that all of them can reach.

The first design was a portal server of its own, to be deployed and kept
running by someone.

## Decision

Any swe-swe-server can be the meeting point. Hosting is a setting, next to
joining one. The others dial out to the host over a WebSocket on its normal
port and stay connected.

- One connection per box carries everything: session lists, and streams of
  plain HTTP between a guest's box and the owner's box. The host passes on
  streams that are not for itself.
- The guest's own swe-swe serves the page and gives the session a port slot, as
  for a session of its own. The owner's box answers for shared sessions only.
- One team key, inside the join link, lets a box in. Everybody on the portal
  has full control of every shared session. There are no roles or read-only
  mode: it is meant for people who trust each other.
- A joined box proves its box id. The id is a public key, made from a secret of
  the box and the team key, and the box signs a challenge from the host with it.
  The host remembers no boxes, so a reinstalled box needs no reset, and it learns
  nothing it could use itself. Added after 2.50.0 (protocol 3); a host
  refuses boxes from before it.
- A session or recording belongs to the box that listed it first. The host keeps
  that in a file, because it must hold while the owner is away and after a
  restart. A new link starts it afresh, as boxes then get other
  ids.
- A sender keeps few bytes on the way (portal_pace.go). Bytes queued in front of
  a slow connection would otherwise hold up typing: with two downloads on a
  2 Mbit/s upload, a key took 6.5 s to show up, now about 0.2 s.
- Independent of swe-swe-tunnel, which gives a box an address. A tunneled box
  can host or join like any other.

## Consequences

Good:

- Nothing to deploy, update or pay for besides swe-swe itself.
- Works wherever the box can open an outgoing connection, also through an HTTP
  proxy.
- Without a portal nothing is started and nothing is written to disk.

Bad:

- The host has to stay up, and all traffic goes through it, so its connection
  sets the speed.
- Boxes on different versions meet. The page warns about it; the link has a
  protocol number, and the host refuses boxes older than it can trust.
- Behind Traefik, hosting needs a route exception for the portal's address,
  hence a new `swe-swe init` on boxes set up earlier.
- Agents on a box can read its team key, like other files in that home.
