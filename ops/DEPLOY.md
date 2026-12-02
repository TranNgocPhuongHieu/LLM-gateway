# LLM Gateway deployment

Production runs on the `outbox` host as the standalone container
`llm-standby-gateway` (image `llm-gateway:current`, Docker network
`llm-standby`, published on `127.0.0.1:3000`) next to `llm-standby-postgres`,
`llm-standby-redis` and `llm-standby-router`. The host cloudflared tunnel routes
`llm.trnhieu.dev` to `127.0.0.1:3000`.

Runtime files live in `../ha-outbox-standby-20261122/` (outside this repo):
`gateway-data` (`/data`), `gateway-logs` (`/app/logs`) and the env file
`secrets/gateway.env`. Backups and log retention are documented in
`../ops/README.md`.

## Before deploying

- Deploy a commit, never a dirty worktree. Prefer a commit on `main` with green
  CI; otherwise run the checks in `README.md` first (use `golang:1.26.10` in
  Docker when the local Go toolchain is older).
- For schema, billing or payment changes, take a fresh backup with
  `systemctl --user start llm-gateway-backup.service`. Startup runs DB
  migrations, and restoring the previous container does not undo them.
- Change environment only by editing `secrets/gateway.env`, then deploy. The
  script refuses to run while that file and the running container differ.

## Deploy

```sh
scripts/deploy.sh <commit>
```

The script:

1. Checks the env file, data directories, that `llm-gateway:current` is the
   image the container runs, and that no `llm-standby-gateway-previous`
   container or `llm-gateway:previous` tag is left from an earlier deploy.
   It stops here if the running image already has the commit's revision label.
2. Tags the running image `llm-gateway:previous` for the duration of the run
   (the containerd image store cannot address an untagged image), then builds
   `llm-gateway:current` from `git archive <commit>` with the label
   `org.opencontainers.image.revision=<commit>`.
3. Stops the running container (5 s grace), renames it to
   `llm-standby-gateway-previous` with restart policy `no`, and starts the new
   one with the same network, port, env file and mounts, plus a Docker log limit
   (`max-size=10m`, `max-file=3`).
4. Waits for `GET /readyz` (`READY_TIMEOUT`, default 120 s). On success it
   removes the previous container and the `previous` image. On failure it
   prints the new container's last log lines, restarts the previous container,
   points `llm-gateway:current` back at its image and exits non-zero. The
   `previous` tag never outlives the run.

Downtime is the stop plus startup, about 7 s.

## Rollback and checks

- Roll back by deploying the previous commit: `scripts/deploy.sh <commit>`.
  There is no rollback image or tag.
- The running commit is
  `docker image inspect llm-gateway:current --format '{{index .Config.Labels "org.opencontainers.image.revision"}}'`.
- After a deploy, check `curl -fsS http://127.0.0.1:3000/readyz`,
  `https://llm.trnhieu.dev/api/status` and a real request in the admin usage
  logs. `docker images llm-gateway` must list only `llm-gateway:current`.

## Rehearsal

`STACK`, `NAME`, `IMAGE`, `NETWORK`, `PORT`, `ENV_FILE` and `READY_TIMEOUT` can
be overridden to rehearse against a throwaway container. Never point a
rehearsal at port 3000, the production names or the production stack
directory, and remove the throwaway container and image afterwards.
