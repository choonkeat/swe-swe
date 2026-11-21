<!-- agent-chat export
title: Homepage What S New Panel
date: 2026-11-21
index: 01
slug: homepage-what-s-new-panel
session: 3ac8a20b19fb5c67
agent: claude
version: 0.20.0 (b3f5d83)
-->

# Homepage What S New Panel

_2026-11-21 · 01 · claude · agent-chat 0.20.0 (b3f5d83)_

**USER**

> At the top of swe-swe homepage, there’s version and update available indicator. I’m thinking of a what’s new (content pulled from changelog on github?). There’s an unread indicator unless user has opened it. When we release new npm version, it becomes unread etc. So localStorage to keep track perhaps (but we are usually used inside iframe of swe-swe)

<small>took 9.3s</small><br>
**AGENT**

> Reading how the homepage version + update indicator works today, then I'll propose a What's New design.

<small>took 24.0s</small><br>
**AGENT**

> Recommended: build it. Pick option A or B below to start. About 2 hours of work.
>
> **How it works today:** the homepage asks npm (the place swe-swe is published) for the newest version. If yours is older, a "2.44.0 available" badge shows up. Clicking it opens the changelog on GitHub in a new tab. Code: `cmd/swe-swe/templates/host/swe-swe-server/static/update-check.js`.
>
> **The plan, 4 parts:**
> 1. **Where the notes come from:** the browser downloads `CHANGELOG.md` straight from GitHub. I checked: GitHub lets any website read that file, so the server needs no new code.
> 2. **The panel:** a "What's new" button by the version number opens a small panel. It shows the newest 3 releases and marks which one you're running.
> 3. **The unread dot:** the browser saves the newest version you've seen in the panel. If the changelog's top version is newer than that, the dot shows. Opening the panel clears it. This covers both cases: a new release you haven't installed yet, and the version you just upgraded to.
> 4. **The iframe question:** browser storage (localStorage) still works inside an iframe (a page shown inside another page). When the outer page is a different website, some browsers keep a separate copy for each outer website. The worst case is the dot showing once more after you've already read it. No errors, nothing breaks.
>
> **One decision for you:**
> - **A) Browser storage (localStorage):** simple. "Already read" is remembered separately on each browser or device.
> - **B) Saved on the swe-swe server:** read once, cleared everywhere: phone, laptop, every iframe. About 1 more hour of work.
>
> Next step: reply A or B.

[Quick replies]
- A: browser storage
- B: saved on server
- Mock it up first

**USER**

> A: browser storage

<small>took 5.9s</small><br>
**AGENT**

> Step 1 of 5: reading the homepage header code. Next: write the changelog reader, then the panel, the unread dot, and tests.

<small>took 9.8s</small><br>
**AGENT**

> Still on it, nothing new in the queue. Step 1 of 5 done: read the header code. Now on step 2: writing the code that reads the changelog.

<small>took 42.0s</small><br>
**AGENT**

> Step 2 of 5 done: the changelog reader works and its 9 tests pass. Now on step 3: the "What's new" button and panel.

<small>took 49.1s</small><br>
**AGENT**

> Step 3 of 5 done: button, panel and styles are in the homepage. Now on step 4: build, update the test snapshots, and run the full test suite (about 5 minutes).

<small>took 2m 55s</small><br>
**AGENT**

> Step 4 of 5 done: build passes and the full test suite passes. Now on step 5: opening the header in a real browser and taking screenshots.

<small>took 2m 48s</small><br>
**AGENT**

> Step 5 of 5: it works on a desktop-sized screen. Now checking a phone-sized screen, where the panel may run off the edge.

**USER**

> Matching style wiyh sessio n 8d9ebeca-38d9-4eb8-a9b4-483dbfc3409f ?

<small>took 45.0s</small><br>
**AGENT**

> "What's new" is built and working. Screenshots below. Reply "commit" to save it to git; nothing is saved yet.
>
> **All 5 steps done:**
> 1. **Button:** a "What's new" button sits next to the version. A purple dot means there's a release you haven't read.
> 2. **Panel:** opens the newest 3 releases from the changelog on GitHub. Releases are labelled "your version" or "not installed yet". Clicking outside the panel or pressing Escape closes it.
> 3. **Unread dot:** opening the panel clears it. The dot comes back only when a newer release appears in the changelog. If two tabs are open, opening one clears the dot in the other.
> 4. **Checked in a real browser:** dot shows on first visit, clears after opening, stays clear after a reload, and comes back for a newer release. The panel also fits on a phone-width screen.
> 5. **Tests:** 9 new tests pass, and so does the full `make test`.
>
> **One behaviour to know about:** the notes come from the main copy of the changelog on GitHub. So the dot appears once the release notes are pushed, which can be a little before the npm release. If GitHub is unreachable, the button stays hidden; there's no error.
>
> **Files:** `static/whats-new.js` (button and panel), `static/modules/changelog.js` (reads the changelog), and `page-templates/selection.html` (styles and placement). Test snapshots are regenerated.
>
> Next step: reply "commit".
>
> [1-unread.png #1]
> [2-open.png #2]
> [m-open.png #3]

<small>took 3.3s</small><br>
**AGENT**

> Looking at session 8d9ebeca to see its style, then I'll match the panel to it.

<small>took 11.3s</small><br>
**AGENT**

> Read session 8d9ebeca: it uses a ✨ icon button, a red dot, and no dot on a brand-new browser. Now reading its CSS so I can copy the look.

<small>took 23.9s</small><br>
**AGENT**

> Step 1 of 4: switching the button to the same ✨ icon and red dot. Next: add the Done button, change it so a brand-new browser shows no dot, then re-test.

<small>took 3m 27s</small><br>
**AGENT**

> The homepage "What's new" now looks and behaves like session 8d9ebeca's. Screenshots below. Reply "commit" to save it to git; nothing is saved yet.
>
> **All 4 steps done:**
> 1. **Same button:** the ✨ icon (no text) with the same red dot.
> 2. **Same panel layout:** a "What's new" title, then the releases, then "Full changelog →" and a Done button at the bottom.
> 3. **Same first-visit rule:** a brand-new browser shows no dot. Only releases published after its first visit light it up.
> 4. **Re-tested in a real browser, on desktop and phone widths:** no dot on first visit, dot for a newer release, cleared after opening, Done closes the panel, still clear after a reload. The full `make test` passes.
>
> **Two differences I kept on purpose:**
> - **Button colour:** the Done button is swe-swe purple, not agent-chat's blue, so it matches the rest of the homepage.
> - **Where the notes come from:** the homepage downloads the notes from GitHub; agent-chat uses the copy built into its program. GitHub lets the homepage show releases you haven't installed yet, labelled "not installed yet", next to the "available" badge.
>
> Next step: reply "commit".
>
> [d-dot.png #4]
> [d-open.png #5]
> [m-open.png #6]

[Quick replies]
- commit
- Use built-in notes like agent-chat
- Change something first

**USER**

> Button color should follow effective theme.

<small>took 7.4s</small><br>
**AGENT**

> Step 1 of 3: finding out how the homepage picks its theme colour. Then I'll point the Done button at it and re-check light and dark.

<small>took 24.5s</small><br>
**AGENT**

> Step 2 of 3 done: the Done button now uses the same theme colour as the New Session button, including its text colour. Next: screenshots with 3 different theme colours, in light and dark mode.

<small>took 3m 3s</small><br>
**AGENT**

> The Done button now follows the theme colour you pick in settings, with readable text on top. Screenshot below shows purple, yellow, and light-mode blue. Reply "commit" to save it to git; nothing is saved yet.
>
> **All 3 steps done:**
> 1. **Done button:** it uses the same colour fill as the New Session button. It switches to black text on light colours like yellow, and white text on dark ones.
> 2. **"Not installed yet" label and links:** these also follow the theme now. In light mode the links use a darker shade so they're readable on white.
> 3. **Tests:** the full `make test` passes, and the test snapshots are regenerated.
>
> **One thing I left alone:** the unread dot stays red, the same as in agent-chat.
>
> Next step: reply "commit".
>
> [themes.png #7]

[Quick replies]
- commit
- Make the dot follow the theme too
- Change something first

**USER**

> commit

<small>took 4.9s</small><br>
**AGENT**

> Committing: checking that only this feature's files get saved.

<small>took 18.2s</small><br>
**AGENT**

> Committed as `876ab597a` on main. Nothing is pushed yet.
>
> **What's in it:** only this feature's 4 files (button and panel, the changelog reader, its tests, homepage styles), plus their test-snapshot copies. No other session's changes got mixed in.
>
> **How to see it:** it appears on the homepage after the next swe-swe reboot or upgrade.
>
> Next step: reply "push" to send it to GitHub, or leave it for the next release.

[Quick replies]
- push
- Leave it for now

**USER**

> push

<small>took 3.4s</small><br>
**AGENT**

> Pushing to GitHub. Checking which commits will go up first.

<small>took 31.1s</small><br>
**AGENT**

> Pushed: `876ab597a` is now on GitHub's main branch. It was the only commit waiting, and its ID didn't change.
>
> **How to see it:** after the next swe-swe reboot or upgrade, a ✨ button appears next to the version on the homepage.
>
> Next step: none needed. To try it before the next release, reply "reboot".

[Quick replies]
- Done for now
- reboot

**USER**

> /commit-log-then-end

<small>took 5.9s</small><br>
**AGENT**

> Running commit-log-then-end: saving this session's chat log, then ending the session.

