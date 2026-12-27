#!/bin/bash
# Checks that two checkouts can build at the same time: each has its own
# scratch folder, and what they must share is locked.
# Run via: make test-build-tmp
set -euo pipefail

cd "$(dirname "$0")/.."
T="$(mktemp -d "${TMPDIR:-/tmp}/swe-build-tmp-test.XXXXXX")"
trap 'rm -rf "$T"' EXIT
fail() { echo "FAIL: $1" >&2; exit 1; }

# No recipe names a fixed /tmp folder, apart from the ones golden-update locks.
fixed="$(awk '/^\t/ && !/^\t@?#/' Makefile | grep '/tmp/' | grep -v '/tmp/swe-swe-golden\|/tmp/swe-swe-test-certs' || true)"
[ -z "$fixed" ] || fail "recipes use a fixed /tmp folder; use \$(BUILD_TMP):
$fixed"

# Two checkouts get two folders, and one checkout always gets the same one.
mkdir "$T/a" "$T/b"
folder() {
    env -u MAKEFLAGS -u MAKELEVEL -u MFLAGS make -s -n -C "$1" -f "$PWD/Makefile" test-server |
        grep -o '/tmp/swe-swe-build-[0-9][0-9]*' | sort -u
}
a="$(folder "$T/a")"
b="$(folder "$T/b")"
[ "$(echo "$a" | wc -l)" -eq 1 ] && [ -n "$a" ] || fail "expected one folder, got: $a"
[ "$a" != "$b" ] || fail "two checkouts share $a"
[ "$a" = "$(folder "$T/a")" ] || fail "the folder changes between runs"

# The lock lets one in at a time, passes on the exit status, and does not
# outlive its holder.
lock="$T/lock"
hold='echo in >>"$0"; sleep 0.3; echo out >>"$0"'
for _ in 1 2 3; do scripts/with-lock.sh "$lock" bash -c "$hold" "$T/log" 2>/dev/null & done
wait
[ "$(tr '\n' ' ' <"$T/log")" = "in out in out in out " ] || fail "the lock let two in: $(tr '\n' ' ' <"$T/log")"
rc=0; scripts/with-lock.sh "$lock" bash -c 'exit 7' || rc=$?
[ "$rc" -eq 7 ] || fail "exit status 7 became $rc"
[ ! -L "$lock" ] || fail "the lock was not released"
bash -c 'exit 0' & gone=$!
wait "$gone"
ln -s "$gone" "$lock"
scripts/with-lock.sh "$lock" true 2>/dev/null || fail "a dead holder's lock was not taken over"

echo "PASS: builds in two checkouts stay apart"
