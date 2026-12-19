---
description: Freeze this session's chat log (chatlog_close), scrub sensitive information, and git commit it (with its assets and any side-conversation logs brought back to it) alone
---

# Commit Session Chat Log

This session's conversation is auto-archived at `./agent-chats/YYYY-MM-DD-NN-{slug}.md`.

1. **Close**: call the `chatlog_close` tool -- it freezes this session's log so the commit stays clean (no further appends), regenerates `index.html` one last time, and returns the exact paths to stage. If the log is still untitled, pass a short descriptive `title` in the same call; an already-titled log is never renamed here.
2. **Side chats**: call the swe-swe `close_side_logs` tool -- it freezes the logs of side conversations that were brought back to this chat (Ask aside, Bring back) and returns their paths, so they go in the same commit as this log. Side conversations never brought back are not listed. If it returns no paths, or the tool does not exist here, carry on with this log alone. Pass on any `notes` it returns to the user.
3. **Scrub**: read every frozen log (this one and each side log) and redact sensitive values -- credentials, tokens, one-time codes, private URLs or hostnames, personal data -- replacing each value with `[REDACTED]`. Also check the image assets the log references; if a screenshot leaks a secret, do not commit it -- surface it to the user instead.
4. **Commit them together**: stage ONLY the paths returned by `chatlog_close` and `close_side_logs`. Never `git add -A` or `git add .`. Verify with `git diff --cached --name-only` that nothing else is staged, then commit as `docs(agent-chats): <short title>`. Do not push.

Closing loses nothing: the JSONL event log keeps recording, and `set_chat_title` re-opens the export with a full-history backfill. But that backfill REWRITES the file from unredacted history -- do not re-open a scrubbed, committed log; if you must, re-scrub before re-committing. A side log brought back again after this commit is re-opened the same way, so this command scrubs every listed log each time, committed before or not.

Report the result with `send_message`: the title, which side logs went in the same commit, what was redacted (by kind, never by value), and the commit hash.
