# LLM Gateway deployment

Production runs on the `outbox` host as the Compose project `llm-gateway`,
defined in `../docker-compose.yml` (outside this repo):

| Service | Container | Image | Published |
|---|---|---|---|
| `llm-gateway` | `llm-gateway` | `llm-gateway` (tag `latest`) | `127.0.0.1:3000` |
| `postgres` | `llm-postgres` | `postgres:15` | `127.0.0.1:15434` |
| `redis` | `llm-redis` | `redis:7-alpine` | none |

The host cloudflared tunnel routes `llm.trnhieu.dev` to `127.0.0.1:3000` and
`9router.trnhieu.dev` to `127.0.0.1:20128`. Runtime files sit next to the
Compose file: `gateway.env` (gateway environment, secret), `config/redis.conf`,
`data/{postgres,redis,gateway}` and `logs/`. Backups and log retention
are documented in `../ops/README.md`; the stack status is in `../STATUS.md`.

9router is a separate Compose project, `9router`, in `~/Documents/Code/9router`
(container `9router`, image `decolua/9router:<version>`, published on
`127.0.0.1:20128`, data in `~/.9router`). It joins the `llm-gateway` network
as an external network with the alias `9router`, so the gateway reaches it at
`http://9router:20128`. Start the gateway stack first, because it creates that
network. To upgrade 9router, change the image tag in its Compose file, then run
`docker compose pull && docker compose up -d` in that directory.

## Before deploying

- Deploy a commit, never a dirty worktree. Prefer a commit on `main` with green
  CI; otherwise run the checks in `README.md` first (use `golang:1.26.10` in
  Docker when the local Go toolchain is older).
- For schema, billing or payment changes, take a fresh backup with
  `systemctl --user start llm-gateway-backup.service`. Startup runs DB
  migrations, and restoring the previous image does not undo them.
- Environment changes go in `../gateway.env`. A deploy recreates the gateway
  with the current file; to apply an env-only change without a new build, run
  `docker compose up -d llm-gateway` from the Compose directory.

## Deploy

```sh
scripts/deploy.sh <commit>
```

The script:

1. Checks the Compose file, that the `llm-gateway` service is running the
   image tagged `llm-gateway:latest` (compared by image ID), and that no `llm-gateway:previous` tag is left from
   an earlier deploy. It stops here if the running image already has the
   commit's revision label.
2. Tags the running image `llm-gateway:previous` for the duration of the run
   (the containerd image store cannot address an untagged image), then builds
   `llm-gateway:latest` from `git archive <commit>` with the label
   `org.opencontainers.image.revision=<commit>`. Production keeps running
   during the build.
3. Recreates only the gateway service:
   `docker compose up -d --no-deps --pull never --force-recreate --timeout 5 llm-gateway`.
   Postgres, Redis and the separate 9router project keep running.
4. Waits for `GET /readyz` (`READY_TIMEOUT`, default 120 s). On success it
   removes the `previous` image. On failure, or when the new container stops or
   restarts, it prints the new container's last log lines, tags the previous
   image back as `llm-gateway:latest`, recreates the service from it and exits
   non-zero. The `previous` tag never outlives the run.

Downtime is the stop grace (`STOP_TIMEOUT`, default 5 s) plus startup, about
7 s.

## Rollback and checks

- Roll back by deploying the previous commit: `scripts/deploy.sh <commit>`.
  There is no rollback image or tag.
- The running commit is
  `docker image inspect llm-gateway --format '{{index .Config.Labels "org.opencontainers.image.revision"}}'`.
- After a deploy, check `curl -fsS http://127.0.0.1:3000/readyz`,
  `https://llm.trnhieu.dev/api/status` and a real request in the admin usage
  logs. `docker images llm-gateway` must list only `llm-gateway:latest`.

## Rehearsal

`COMPOSE_FILE`, `SERVICE`, `IMAGE`, `PORT`, `STOP_TIMEOUT` and `READY_TIMEOUT`
can be overridden to rehearse against a throwaway Compose project. Never point
a rehearsal at port 3000, the production Compose file or the `llm-gateway`
image, and run `docker compose down` and remove the throwaway image afterwards.
