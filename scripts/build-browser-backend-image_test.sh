#!/bin/bash
# Checks that the browser-backend image is built from a small context, never
# the whole checkout. Uses a fake `docker` that records the context it is
# given, so it needs neither Docker nor a built payload.
# Run via: make test-browser-backend-image
set -euo pipefail

cd "$(dirname "$0")/.."
SCRIPT=scripts/build-browser-backend-image.sh
DOCKERFILE=docker/browser-backend/Dockerfile
SERVER=cmd/swe-swe/dockerless-payload/bin/linux-amd64/swe-swe-server

T="$(mktemp -d "${TMPDIR:-/tmp}/swe-browser-image-test.XXXXXX")"
trap 'rm -rf "$T"' EXIT
fail() { echo "FAIL: $1" >&2; exit 1; }

# The make target must go through the script, not run docker itself.
recipe="$(awk '/^browser-backend-image:/{on=1; next} on && !/^\t/{exit} on' Makefile)"
case "$recipe" in *"$SCRIPT"*) ;; *) fail "make browser-backend-image does not call $SCRIPT" ;; esac
case "$recipe" in *"docker build"*) fail "make browser-backend-image runs docker build directly" ;; esac

# A miniature checkout holding what the Dockerfile copies, plus a stray file.
copied="$(awk '$1 == "COPY" {print $2}' "$DOCKERFILE" | sed 's/\${ARCH}/amd64/')"
[ -n "$copied" ] || fail "found no COPY lines in $DOCKERFILE"
for f in $copied "$DOCKERFILE" "$SCRIPT"; do
    mkdir -p "$T/repo/$(dirname "$f")"
    if [ "$f" = "$SERVER" ]; then echo fake > "$T/repo/$f"; else cp "$f" "$T/repo/$f"; fi
done
echo stray > "$T/repo/recording.log"

mkdir "$T/bin" "$T/tmp"
cat > "$T/bin/docker" <<'FAKE'
#!/bin/bash
for context; do :; done
(cd "$context" && find . -type f | sed 's|^\./||' | LC_ALL=C sort) > "$SEEN"
exit "${FAKE_DOCKER_EXIT:-0}"
FAKE
chmod +x "$T/bin/docker"
run() { PATH="$T/bin:$PATH" TMPDIR="$T/tmp" SEEN="$T/seen" bash "$T/repo/$SCRIPT" amd64; }

run || fail "build script failed"
printf '%s\n' $copied "$DOCKERFILE" | LC_ALL=C sort > "$T/want"
diff "$T/want" "$T/seen" || fail "context differs from what the Dockerfile copies"
[ -z "$(ls -A "$T/tmp")" ] || fail "temp context left behind after a build"

if FAKE_DOCKER_EXIT=1 run; then fail "a failed docker build was reported as success"; fi
[ -z "$(ls -A "$T/tmp")" ] || fail "temp context left behind after a failed build"

rm "$T/repo/$SERVER" "$T/seen"
if run 2> "$T/err"; then fail "a missing swe-swe-server was not an error"; fi
grep -q "$SERVER" "$T/err" || fail "the error does not name the missing file"
[ ! -e "$T/seen" ] || fail "docker ran although a file was missing"

echo "PASS: browser-backend image context"
