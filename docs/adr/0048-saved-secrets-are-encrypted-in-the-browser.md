# ADR-0048: Secrets saved in the browser are encrypted with a key from the server

**Status**: Accepted
**Date**: 2026-12-28

## Context

Git logins, signing keys, environment variables and tunnel secrets are kept in
the browser's localStorage, because the server does not write them to disk
(ADR-0044) and may be thrown away and rebuilt. They were readable text: in a
backup, in storage pasted into a bug report, and in the developer tools of a
logged-out browser.

## Decision

`static/modules/secret-store.js` encrypts them with AES-GCM. The key is
scrypt(login password, a random value the browser keeps). The page gets it from
`POST /api/secret-key`, behind the login, and holds it in memory.

- From the password, not from a key file: a rebuilt server has no file, but it
  has the same password.
- Readable entries are encrypted on page load: write, read back, compare, and
  only then remove the readable one. The new names differ from the old ones, so
  an older version does not send encrypted text as a token.
- After a password change the old entries stay. Settings > Saved secrets asks
  for the earlier password, or forgets them.
- On plain http other than localhost browsers have no `crypto.subtle`, and
  without a login password there is no key. Secrets then stay readable, and
  Settings says so.

Considered: a non-extractable key in IndexedDB (a copied browser profile still
decrypts), a passphrase (typed again in each tab), secrets on the server
(against ADR-0044: all agents run as the server's user).

## Consequences

- Entry names, such as the host of a git login, stay readable.
- A copied browser profile can be read by whoever also has the login password,
  can guess it, or finds a login cookie in it that is still valid (7 days).
- A script running on the swe-swe page can read everything, as before. That
  includes an app preview when it shares swe-swe's address.
- Reading waits for the server: use `secrets.ready` before `getItem`.
- The derivation can never change without a new entry version;
  `TestSecretKeyNeverChanges` holds it.
