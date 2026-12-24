# Homepage Assistant button

Approved sketch: `mockups/lo-fi/2026-12/24-homepage-assistant-rework.html`
(in the main checkout, uncommitted). Follows `2026-12-24-homepage-assistant-chat.md`.

## Decisions (user)

1. An Assistant button beside New Session shows and hides the box and replaces
   the collapse arrow. Icon: `+` none exists, down chevron exists but hidden,
   up chevron open. `aria-expanded` and an action label ("Expand Assistant").
2. The current Assistant is not a card under Active Sessions; a retired one is.
3. The button exists only when a repo + model pair has worked: the agent
   replied in chat in that repo's main workspace (not a worktree). Only those
   pairs can be chosen, newest first. The list is saved apart from recordings.
4. The session starts quietly on the first letter, upload or mic tap, never on
   focus. The draft stays where it is; Send delivers it. Nothing sent within 10
   minutes: closed quietly.
5. Changing the pair: nothing sent, switch quietly; else the End dialog, where
   Cancel restores the old pair.
6. An ended Assistant is retired: no longer "the Assistant", shown as a card.
7. Wide: one full-width header row, sessions left third, box right two thirds,
   as tall as 3 cards. Cards 4+ flow below, three across. Phone: buttons, box,
   title, list.
8. "Join Session" shortens to "Join", never wraps. Gap before the badge.

9. Summary line: blank instead of terminal text; markdown marks removed.
10. Phone cards: Preview and End share a row.
11. Unsent draft (session started quietly), box collapsed: down chevron.

## Assumptions (not confirmed)

- Box open with nothing started: up chevron; collapsing returns to `+`.
- Only a retired Assistant left: counts as none.

## Facts the design rests on

- The starter frame is same-origin, so the homepage can listen in its document
  for input, paste, drop, file picks and the mic button. No agent-chat release.
- The draft lives in the starter, not in the quiet session, so closing or
  swapping that session cannot lose it.
- The first message must carry `/swe-swe:assistant-mode`. The quiet session
  stays "prepared" until that delivery succeeds, so a retry carries it too.
- Assistants are found by name in two places (Go, and setup step 1 of
  assistant-mode). Retiring renames to "Retired Assistant ...", which drops the
  prefix for both, and sets a flag that a later rename cannot undo.
- iPad landscape is about as tall as header + 3 cards, so the chat frame is
  capped to the screen and sticks to its bottom edge inside the taller box.

## Phases (red test first in each)

1. Server: `assistant_pairs.go` (saved list, seeded once from recordings),
   prepare / close / retire, hidden cards, summary text.
   Verify: Go tests with spawn, teardown and agent-chat stubbed.
2. State machine module: open/closed, exists, draft, pair change.
   Verify: node tests.
3. Page: header, button, combo box, grid, cards.
   Verify: `make build golden-update`, golden diff, `make test`.
4. Real browser: e2e spec at desktop, iPad landscape, iPad portrait, phone;
   0, 1, 2, 3 and 4+ cards; a live Assistant; before/after screenshots.

Merging, pushing and rebooting wait for the user.
