# Portal refuses machines from before the guest rules

Status: built. The user agreed to refusing the whole machine, and asked that the
host show who was refused and why.

Goal (the user): "A team portal should reject such a session. Otherwise the
session owner thinks that they are sharing the session but actually nobody can
see that, will be very confusing."

## Verified

- Main and the released 2.49.0 both say version 2.49.0, protocol 1, so a host
  cannot tell them apart. The guest rules need protocol 2.
- The joiner sends its hello without waiting for the host's. So a host can read
  first and answer second; no deadlock.
- Real 2.49.0 joiner code against a host that reads first, then closes with a
  reason: the reason reached the joiner's status on every try.
- 2.49.0 then shows, on the owner's machine:
  - Settings and the homepage's team list: "Trying to reach HOST... (no
    introduction from the other box: websocket: close 4001:
    REASON)"
  - the session's card and header: "Shared on HOST (offline)", no reason.
- It retries after 1s, doubling to 30s, for as long as it is refused.

## Tradeoff

2.49.0 has no way to show a refusal for one session, so the whole machine is
refused. Until updated, it cannot open teammates' sessions either.

Builds of main between 2.49.0 and this change have the guest rules but say
protocol 1, so they are refused too until updated.

## Steps, each test-first

1. portalProtocol = 2. The host reads the joiner's hello before sending its
   own, and closes with a reason (max 123 bytes) when the protocol is below 2.
   A newer protocol than ours is still only reported.
2. The host remembers who it refused (name, version, last try) and Settings
   lists them until they join or stop trying. Logged once per machine, not on
   every retry.
3. A new joiner that is refused shows the reason alone, and its cards and
   header say "Not shared: update swe-swe" instead of "(offline)". This is for
   the next time the protocol moves; it cannot change what 2.49.0 shows.
4. New joiner, old host: still connects, with the version warning that is there
   today. The owner's machine enforces the guest rules, so its sessions are
   safe. The old host itself keeps accepting old machines until it is updated.
5. make test, make build golden-update, make test-e2e-portal, then a real
   2.49.0 container joining a host built from this branch.

## Proved live, 2026-12-29

The published swe-swe 2.49.0 in a container, joining a host built from this
branch: refused with the reason above, listed on the host's homepage and in its
Settings, logged once. With the same saved portal settings on this branch's
build it joined by itself. A new machine joining a 2.49.0 host still connects.
