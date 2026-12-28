#!/bin/bash
set -euo pipefail

# Team portal e2e: three real containers -- a host ("hub"), a session owner and
# a guest. The owner and the guest are on separate networks and share only the
# hub, as two laptops behind their own routers would. A small server in front of
# the hub (e2e/mtls-front) also offers it behind mTLS; only the owner has a
# certificate for that.
#
# Usage: ./scripts/e2e-portal.sh [playwright-args...]
#
# E2E_PORTAL_IMAGE=<image>  use this image instead of building one
# E2E_AGENT_CHAT_BIN=<file> use this linux/amd64 agent-chat, which must know
#                           people (profiles, emails), instead of the published one
# E2E_PORTAL_KEEP=1         leave the containers running afterwards
#
# Removes only what it created: its containers and networks. The image stays,
# for the build cache.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(dirname "$SCRIPT_DIR")"
NAME="swe-swe-e2e-portal"
PASSWORD="e2e-portal-password"
HOST_IP="${HOST_IP:-host.docker.internal}"
HUB_PORT=9740
OWNER_PORT=9741
GUEST_PORT=9742
MTLS_PORT=9743 # inside the test networks only

BUILD_DIR=""
MTLS_DIR=""
cleanup() {
    local rc=$?
    if [[ "$rc" -ne 0 ]]; then
        for box in hub mtls owner guest; do
            echo "--- last lines of $box ---"
            docker logs --tail 25 "$NAME-$box" 2>&1 || true
        done
    fi
    if [[ -n "${E2E_PORTAL_KEEP:-}" ]]; then
        echo "Leaving the containers running: $NAME-hub, $NAME-mtls, $NAME-owner, $NAME-guest"
    else
        remove_boxes
    fi
    [[ -z "$BUILD_DIR" ]] || rm -rf "$BUILD_DIR"
    [[ -z "$MTLS_DIR" ]] || rm -rf "$MTLS_DIR"
    return "$rc"
}

remove_boxes() {
    docker container rm -f -v "$NAME-hub" "$NAME-mtls" "$NAME-owner" "$NAME-guest" >/dev/null 2>&1 || true
    docker network rm "$NAME-owner" "$NAME-guest" >/dev/null 2>&1 || true
}
trap cleanup EXIT

IMAGE="${E2E_PORTAL_IMAGE:-}"
if [[ -z "$IMAGE" ]]; then
    IMAGE="$NAME"
    echo "--- Building the image ---"
    make -C "$REPO_DIR" build-cli
    BUILD_DIR="$(mktemp -d)"
    mkdir -p "$BUILD_DIR/project" "$BUILD_DIR/home"
    git -C "$BUILD_DIR/project" init -q
    HOME="$BUILD_DIR/home" "$REPO_DIR/dist/swe-swe.linux-amd64" init \
        --project-directory="$BUILD_DIR/project" --agents=opencode >/dev/null
    docker build -q -t "$IMAGE" "$BUILD_DIR/home/.swe-swe/projects/"*/
fi

MTLS_DIR="$(mktemp -d)"
chmod 755 "$MTLS_DIR"
(cd "$REPO_DIR" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$MTLS_DIR/mtls-front" ./e2e/mtls-front)
"$MTLS_DIR/mtls-front" gen "$MTLS_DIR" hub-mtls

# box NAME NETWORK PORT [docker run args...]
box() {
    local name="$1" network="$2" port="$3"
    shift 3
    # Every SWE_* setting is given here, so nothing leaks in from this shell.
    docker run -d --name "$NAME-$name" --hostname "$name" --network "$network" --network-alias "$name" \
        --shm-size 512m -p "$port:$port" \
        -e SWE_PORT="$port" -e SWE_SWE_PASSWORD="$PASSWORD" "$@" "$IMAGE" >/dev/null
    # A normal install mounts a repo of the user's here. The server creates
    # its folders in it when it starts, hence the restart.
    docker exec -u 0 "$NAME-$name" chown -R app /workspace
    # Trust the CA of the server in front of the hub.
    docker cp -q "$MTLS_DIR/ca.crt" "$NAME-$name:/usr/local/share/ca-certificates/e2e.crt"
    docker exec -u 0 "$NAME-$name" update-ca-certificates >/dev/null 2>&1
    docker exec "$NAME-$name" sh -c 'cd /workspace && git init -q -b main && git -c user.name=e2e -c user.email=e2e@test.local commit -q --allow-empty -m initial'
    docker restart -t 2 "$NAME-$name" >/dev/null
}

echo "--- Starting three boxes ---"
remove_boxes
docker network create "$NAME-owner" >/dev/null
docker network create "$NAME-guest" >/dev/null
box hub "$NAME-owner" "$HUB_PORT"
docker network connect --alias hub "$NAME-guest" "$NAME-hub"
docker create --name "$NAME-mtls" --network "$NAME-owner" --network-alias hub-mtls \
    --entrypoint /mtls/mtls-front "$IMAGE" serve /mtls ":$MTLS_PORT" "hub:$HUB_PORT" >/dev/null
docker cp -q "$MTLS_DIR" "$NAME-mtls:/mtls"
docker network connect --alias hub-mtls "$NAME-guest" "$NAME-mtls"
docker start "$NAME-mtls" >/dev/null
box owner "$NAME-owner" "$OWNER_PORT" -e SWE_TUNNEL_CLIENT_CERT=/tmp/mtls/client.crt -e SWE_TUNNEL_KEY=/tmp/mtls/client.key
docker exec "$NAME-owner" mkdir -p /tmp/mtls
docker cp -q "$MTLS_DIR/client.crt" "$NAME-owner:/tmp/mtls/client.crt"
docker cp -q "$MTLS_DIR/client.key" "$NAME-owner:/tmp/mtls/client.key"
# The guest's pane ports are published, so its page uses them; nobody else's
# are needed.
box guest "$NAME-guest" "$GUEST_PORT" \
    -e SWE_PREVIEW_PORTS=3500-3504 -e SWE_AGENT_CHAT_PORTS=4500-4504 -e SWE_PUBLIC_PORTS=5500-5504 \
    -e SWE_CDP_PORTS=6500-6504 -e SWE_VNC_PORTS=7500-7504 \
    -p 23500-23504:23500-23504 -p 24500-24504:24500-24504 -p 27500-27504:27500-27504 -p 29500-29504:29500-29504

if [[ -n "${E2E_AGENT_CHAT_BIN:-}" ]]; then
    docker cp -q "$E2E_AGENT_CHAT_BIN" "$NAME-owner:/tmp/agent-chat"
    docker exec -u 0 "$NAME-owner" chmod 755 /tmp/agent-chat
fi

for port in "$HUB_PORT" "$OWNER_PORT" "$GUEST_PORT"; do
    for i in $(seq 1 60); do
        code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "http://$HOST_IP:$port/swe-swe-auth/login" 2>/dev/null) || code=000
        [[ "$code" != "200" ]] || break
        [[ "$i" -lt 60 ]] || { echo "ERROR: port $port is not ready (last answer: $code)"; exit 1; }
        sleep 1
    done
done

# The whole point: the owner and the guest have no way to each other.
reaches() { docker exec "$NAME-$1" curl -s -o /dev/null --max-time 3 "http://$2/swe-swe-auth/login"; }
address() { docker inspect -f "{{(index .NetworkSettings.Networks \"$NAME-$1\").IPAddress}}" "$NAME-$1"; }
reaches owner "hub:$HUB_PORT" || { echo "ERROR: the owner cannot reach the hub"; exit 1; }
reaches guest "hub:$HUB_PORT" || { echo "ERROR: the guest cannot reach the hub"; exit 1; }
if reaches owner "$(address guest):$GUEST_PORT" || reaches guest "$(address owner):$OWNER_PORT"; then
    echo "ERROR: the owner and the guest can reach each other directly"
    exit 1
fi

echo "--- Running the spec ---"
cd "$REPO_DIR/e2e"
[[ -d node_modules/@playwright/test ]] || npm install --silent
SWE_SWE_PASSWORD="$PASSWORD" \
E2E_BASE_URL="http://$HOST_IP:$HUB_PORT" \
E2E_PORTAL="$NAME" \
E2E_PORTAL_OWNER_URL="http://$HOST_IP:$OWNER_PORT" \
E2E_PORTAL_GUEST_URL="http://$HOST_IP:$GUEST_PORT" \
E2E_PORTAL_ADDRESS="http://hub:$HUB_PORT" \
E2E_PORTAL_MTLS_ADDRESS="https://hub-mtls:$MTLS_PORT" \
    npx playwright test portal.spec.js "$@"
echo "=== e2e-portal: PASSED ==="
