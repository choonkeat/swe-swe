#!/bin/bash
# Build the swe-swe/browser-backend image from a small temp context.
#
# The Dockerfile needs three files. Building from the repo root would send the
# whole checkout (recordings, worktrees, caches: many GB) to Docker, which has
# filled the disk before.
#
# Run via: make browser-backend-image (it builds swe-swe-server first)
# Usage: scripts/build-browser-backend-image.sh ARCH
set -euo pipefail

ARCH="${1:?usage: $0 ARCH (amd64 or arm64)}"
cd "$(dirname "$0")/.."

DOCKERFILE=docker/browser-backend/Dockerfile
# Keep in step with the COPY lines in $DOCKERFILE; the test compares them.
FILES=(
    "$DOCKERFILE"
    "cmd/swe-swe/dockerless-payload/bin/linux-$ARCH/swe-swe-server"
    cmd/swe-swe/templates/host/swe-swe-server/static/vnc_lite.html
    docker/browser-backend/entrypoint.sh
)

for f in "${FILES[@]}"; do
    if [ ! -f "$f" ]; then
        echo "ERROR: browser-backend image needs $f, which is missing (run: make browser-backend-image)" >&2
        exit 1
    fi
done

CONTEXT="$(mktemp -d "${TMPDIR:-/tmp}/swe-browser-backend-image.XXXXXX")"
trap 'rm -rf "$CONTEXT"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

for f in "${FILES[@]}"; do
    mkdir -p "$CONTEXT/$(dirname "$f")"
    cp "$f" "$CONTEXT/$f"
done

docker build -f "$CONTEXT/$DOCKERFILE" \
    --build-arg "ARCH=$ARCH" \
    -t swe-swe/browser-backend "$CONTEXT"
