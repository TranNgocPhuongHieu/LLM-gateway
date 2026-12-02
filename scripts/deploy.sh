#!/usr/bin/env bash
# Build llm-gateway:current from a commit and recreate the production gateway
# container on outbox. Usage: scripts/deploy.sh <commit>
# Downtime is the container swap (stop + startup, about 7 s). If the new
# container is not ready in time, the previous container and image tag are
# restored; on success both are removed, so only one gateway image remains
# (AGENTS.md). Running it again for the deployed commit does nothing.
set -Eeuo pipefail

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
STACK=${STACK:-$ROOT/../ha-outbox-standby-20261122}
NAME=${NAME:-llm-standby-gateway}
IMAGE=${IMAGE:-llm-gateway:current}
NETWORK=${NETWORK:-llm-standby}
PORT=${PORT:-3000}
ENV_FILE=${ENV_FILE:-$STACK/secrets/gateway.env}
READY_TIMEOUT=${READY_TIMEOUT:-120}

log() { echo "deploy: $*"; }
fail() { echo "deploy: $*" >&2; exit 1; }

ref=${1:?usage: scripts/deploy.sh <commit>}
sha=$(git -C "$ROOT" rev-parse --verify --quiet "$ref^{commit}") || fail "unknown commit: $ref"
[ -s "$ENV_FILE" ] || fail "missing env file $ENV_FILE"
for dir in gateway-data gateway-logs; do
  [ -d "$STACK/$dir" ] || fail "missing $STACK/$dir"
done
docker container inspect "$NAME" >/dev/null 2>&1 || fail "container $NAME not found"
! docker container inspect "$NAME-previous" >/dev/null 2>&1 || fail "$NAME-previous exists: resolve the last deploy first"

# The env file is the source of truth and must match the running container.
# Values are compared, never printed.
live_env=$(docker container inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$NAME" | grep -v -e '^PATH=' -e '^$' | sort)
file_env=$(grep -vE '^[[:space:]]*(#|$)' "$ENV_FILE" | sort)
[ "$live_env" = "$file_env" ] || fail "env differs between $NAME and $ENV_FILE; reconcile them first"

# The containerd image store only keeps an image addressable through a tag, so
# the running image is held by a transient :previous tag until this run ends.
PREV=${IMAGE%:*}:previous
[ "$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)" = "$(docker container inspect -f '{{.Image}}' "$NAME")" ] ||
  fail "$IMAGE is not the image $NAME runs; resolve that first"
! docker image inspect "$PREV" >/dev/null 2>&1 || fail "$PREV exists: resolve the last deploy first"
if [ "$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$IMAGE")" = "$sha" ]; then
  log "$NAME already runs $sha"
  exit 0
fi

ctx=$(mktemp -d)
docker tag "$IMAGE" "$PREV"
trap 'rm -rf "$ctx"; docker rmi "$PREV" >/dev/null 2>&1 || true' EXIT
git -C "$ROOT" archive "$sha" | tar -x -C "$ctx"
log "building $IMAGE from $sha"
docker build --label "org.opencontainers.image.revision=$sha" -t "$IMAGE" "$ctx"

ready() {
  local deadline=$((SECONDS + $1))
  until curl -fs -o /dev/null --max-time 3 "http://127.0.0.1:$PORT/readyz"; do
    [ "$(docker container inspect -f '{{.State.Running}}' "$NAME" 2>/dev/null)" = true ] || return 1
    [ "$SECONDS" -lt "$deadline" ] || return 1
    sleep 1
  done
}

restore() {
  trap - ERR INT TERM
  log "restoring the previous container"
  if docker container inspect "$NAME-previous" >/dev/null 2>&1; then
    docker logs --tail 20 "$NAME" 2>&1 | sed 's/^/  new: /' || true
    docker rm -f "$NAME" >/dev/null 2>&1 || true
    docker rename "$NAME-previous" "$NAME"
    docker update --restart unless-stopped "$NAME" >/dev/null
  fi
  docker start "$NAME" >/dev/null
  docker tag "$PREV" "$IMAGE"
  ready 120 || fail "previous container restored but not ready: check $NAME now"
  fail "deploy of $sha failed; previous container and image restored"
}

log "replacing $NAME"
trap restore ERR INT TERM
docker stop -t 5 "$NAME" >/dev/null
docker rename "$NAME" "$NAME-previous"
docker update --restart no "$NAME-previous" >/dev/null
if docker run -d --name "$NAME" --restart unless-stopped --network "$NETWORK" \
    -p "127.0.0.1:$PORT:3000" --env-file "$ENV_FILE" \
    --log-opt max-size=10m --log-opt max-file=3 \
    -v "$STACK/gateway-data:/data" -v "$STACK/gateway-logs:/app/logs" \
    "$IMAGE" --log-dir /app/logs >/dev/null && ready "$READY_TIMEOUT"; then
  trap - ERR INT TERM
  docker rm "$NAME-previous" >/dev/null
  docker rmi "$PREV" >/dev/null || log "warning: previous image $PREV was not removed"
  log "deployed $sha as $NAME"
else
  restore
fi
