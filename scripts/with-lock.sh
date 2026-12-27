#!/bin/bash
# Run a command while holding a lock, waiting for whoever holds it now.
# Usage: scripts/with-lock.sh LOCK COMMAND [ARGS...]
#
# LOCK is a symlink whose target is the holder's process id: creating one is
# atomic, and macOS has no flock. A lock whose holder is gone is taken over.
set -euo pipefail

LOCK="$1"
shift

told=""
until ln -sn "$$" "$LOCK" 2>/dev/null; do
    holder="$(readlink "$LOCK" || true)"
    if [ -z "$holder" ]; then
        # Released just now, or something that is not our lock.
        if [ -e "$LOCK" ]; then echo "$LOCK is not a lock; remove it" >&2; exit 1; fi
    elif ! ps -p "$holder" >/dev/null 2>&1; then
        # Move it away first, so that of two waiters only one removes it, and
        # put it back if it turns out to be a newer lock.
        if mv "$LOCK" "$LOCK.$$" 2>/dev/null; then
            if [ "$(readlink "$LOCK.$$")" != "$holder" ]; then
                mv "$LOCK.$$" "$LOCK"
            else
                rm -f "$LOCK.$$"
                echo "Took over $LOCK: process $holder is gone." >&2
            fi
        fi
        continue
    elif [ -z "$told" ]; then
        echo "Waiting for process $holder to release $LOCK ..." >&2
        told=1
    fi
    sleep 1
done
trap 'rm -f "$LOCK"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"$@"
