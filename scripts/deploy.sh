#!/usr/bin/env bash
# Build llm-gateway:latest from a commit and recreate the production gateway
# service of the llm-gateway Compose stack on outbox.
# Usage: scripts/deploy.sh <commit>
# Downtime is the container swap (stop grace + startup, about 7 s). If the new
# container is not ready in time, the previous image is tagged back and the
# service recreated from it; on success the previous image is removed, so only
# one gateway image remains (AGENTS.md). Running it again for the deployed
# commit does nothing. Postgres, Redis and 9router are never touched.
set -Eeuo pipefail

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
COMPOSE_FILE=${COMPOSE_FILE:-$ROOT/../docker-compose.yml}
SERVICE=${SERVICE:-llm-gateway}
IMAGE=${IMAGE:-llm-gateway:latest}
PORT=${PORT:-3000}
STOP_TIMEOUT=${STOP_TIMEOUT:-5}
READY_TIMEOUT=${READY_TIMEOUT:-120}

log() { echo "deploy: $*"; }
fail() { echo "deploy: $*" >&2; exit 1; }
compose() { docker compose -f "$COMPOSE_FILE" "$@"; }
container() { compose ps -a -q "$SERVICE"; }

ref=${1:?usage: scripts/deploy.sh <commit>}
sha=$(git -C "$ROOT" rev-parse --verify --quiet "$ref^{commit}") || fail "unknown commit: $ref"
[ -f "$COMPOSE_FILE" ] || fail "missing $COMPOSE_FILE"
compose config --quiet || fail "invalid $COMPOSE_FILE"
cid=$(container)
[ -n "$cid" ] && [ "$(docker container inspect -f '{{.State.Running}}' "$cid")" = true ] ||
  fail "service $SERVICE is not running; start it with docker compose up -d first"

# The containerd image store only keeps an image addressable through a tag, so
# the running image is held by a transient :previous tag until this run ends.
PREV=${IMAGE%:*}:previous
# Compared by image ID, so a container created under another tag of the same
# image (for example before a rename) still passes.
[ "$(docker image inspect -f '{{.Id}}' "$IMAGE" 2>/dev/null)" = "$(docker container inspect -f '{{.Image}}' "$cid")" ] ||
  fail "$SERVICE does not run the image tagged $IMAGE; resolve that first"
! docker image inspect "$PREV" >/dev/null 2>&1 || fail "$PREV exists: resolve the last deploy first"
if [ "$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$IMAGE")" = "$sha" ]; then
  log "$SERVICE already runs $sha"
  exit 0
fi

ctx=$(mktemp -d)
docker tag "$IMAGE" "$PREV"
trap 'rm -rf "$ctx"; docker rmi "$PREV" >/dev/null 2>&1 || true' EXIT
git -C "$ROOT" archive "$sha" | tar -x -C "$ctx"
log "building $IMAGE from $sha"
docker build --label "org.opencontainers.image.revision=$sha" -t "$IMAGE" "$ctx"

recreate() {
  compose up -d --no-deps --pull never --force-recreate --timeout "$STOP_TIMEOUT" "$SERVICE"
}

ready() {
  local deadline=$((SECONDS + $1)) id
  until curl -fs -o /dev/null --max-time 3 "http://127.0.0.1:$PORT/readyz"; do
    id=$(container)
    [ -n "$id" ] || return 1
    [ "$(docker container inspect -f '{{.State.Running}} {{.RestartCount}}' "$id")" = "true 0" ] || return 1
    [ "$SECONDS" -lt "$deadline" ] || return 1
    sleep 0.5
  done
}

restore() {
  trap - ERR INT TERM
  log "restoring the previous image"
  docker logs --tail 20 "$(container)" 2>&1 | sed 's/^/  new: /' || true
  docker tag "$PREV" "$IMAGE"
  recreate || fail "could not recreate $SERVICE from the previous image: check it now"
  ready 120 || fail "previous image restored but $SERVICE is not ready: check it now"
  fail "deploy of $sha failed; previous image restored"
}

log "recreating $SERVICE"
trap restore ERR INT TERM
if recreate && ready "$READY_TIMEOUT"; then
  trap - ERR INT TERM
  docker rmi "$PREV" >/dev/null || log "warning: previous image $PREV was not removed"
  log "deployed $sha as $SERVICE"
else
  restore
fi
