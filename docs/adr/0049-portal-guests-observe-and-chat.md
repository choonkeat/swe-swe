# ADR-0049: Portal guests observe and chat

**Status**: Accepted
**Date**: 2026-12-28
**Research**: [tasks/2026-12-28-guest-access.md](../../tasks/2026-12-28-guest-access.md)

## Context

[ADR-0047](0047-team-portal-is-a-role.md) gave everyone on a team portal full
control of a shared session. A shell on somebody's machine is more than most
sharing is meant to give, and an agent that takes instructions from several
people does not know whose word counts.

## Decision

There are two kinds of people. A **user** is logged in on the swe-swe that runs
the session and has full control. A **guest** is anyone whose request came over
a portal link. Guests watch, chat with people, edit files, and use the session's own
app in Preview. There are no levels to choose from, and no accounts behind this.

- The agent does not receive what guests write. A user passes it on by quoting it.
- Guests edit files directly, with no approval first. Every edit shows in the
  chat with Undo for the user, and a save the chat cannot show is taken back. The
  agent is not told.
- The rules are enforced on the machine that runs the session. The guest's page
  leaves out what would not work, for clarity only.
- What a guest may request is a list, in portal_guest.go. Anything not on it is
  404, so a new address is closed to guests until someone adds it.
- Inside WebSockets: the terminal takes only a ping from a guest. Agent View's
  VNC stream is read message by message, and only what drawing needs is passed
  on; an unknown message closes it. The chat is marked as a guest's, and if
  agent-chat does not answer that it knows guests, nothing they send is passed on.

## Consequences

Good:

- Sharing no longer hands out a shell.
- The agent has one source of instructions.
- Older guests' machines get the same rules without an update.

Bad:

- A teammate cannot take over. They need a login on the machine for that.
- A guest's edit to something that runs, or to the agent's instructions, takes
  effect before the user has seen it.
- Guests still see everything in the session: terminal output, and files such
  as `.env`. The app in Preview may let them do more, as it is the real one.
- The VNC filter knows the messages of the viewer we ship. A new viewer that
  uses others shows guests a closed connection until they are added.
