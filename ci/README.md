# codefort CI base image

When CI runs with container isolation (the default — `CODEFORT_CI_ISOLATION=docker`),
codefortd executes each job inside a throwaway container as one streamed
`docker exec <container> provision apply /work/<job>.plan.yml --json` (#411).
So **every image used for CI must carry `provision` (and `git`) on PATH.**
`curl` is baked in too: provision has no HTTP prober, so an HTTP check is a
`run: curl -sf <url> | grep -q <text>` step. This directory builds the
default image, `codefort-ci:latest`.

## Build

1. **Produce a `provision` binary** into `ci/provision`:

   ```sh
   # from a provision checkout
   cargo build --release
   cp target/release/provision /path/to/codefort/ci/provision
   ```

   A plain release build is glibc-linked, which is fine here since
   `codefort-ci:latest` is `debian:stable-slim` (glibc). `ci/provision` is
   git-ignored — it's a build input, not source.

2. **Build the image** from the cf repo root:

   ```sh
   docker build -t codefort-ci:latest ci/
   ```

The `provision --version` step in the Dockerfile fails the build early if the
binary is missing or not executable in the image.

## Configuration

The runner reads these settings (see `internal/config/config.go`):

| env | default | meaning |
| --- | --- | --- |
| `CODEFORT_CI_ISOLATION` | `docker` | `docker` runs jobs in containers; `none` runs them on the host (legacy, untrusted). |
| `CODEFORT_CI_DEFAULT_IMAGE` | `codefort-ci:latest` | image a job uses when its `codefort.yml` doesn't set `image:`. |
| `CODEFORT_CI_JOB_CONCURRENCY` | `4` | how many of a run's jobs run at once; the runner schedules jobs in dependency waves and runs every ready job concurrently up to this cap. |
| `CODEFORT_MAX_CONCURRENCY` | `runtime.NumCPU()` | total runs in flight, CI **and** agent, from one shared budget. Each running job is its own container, so this is the knob that bounds container count. |
| `CODEFORT_AGENT_RESERVED` | `2` | slots inside that budget only agent runs may take, so a CI backlog can never lock out an agent spawn. |

## Triggering runs

A run normally starts on `git push` when an `codefort.yml` is present at the
pushed commit. Two on-demand paths exist for re-running or starting CI without
a push:

- **Re-run** a past run from the web UI (the Re-run button) or
  `POST /api/repos/{owner}/{repo}/runs/{number}/rerun` — re-enqueues that
  run's exact commit.
- **Manual trigger** for an arbitrary ref (branch, tag, or commit SHA):
  `cf ci run <ref>`, or `POST /api/repos/{owner}/{repo}/runs` with body
  `{"ref": "<ref>"}`. The server resolves the ref to a commit and enqueues a
  run with event `manual`. CI must be enabled for the repo, and the usual
  `codefort.yml`-present gate still applies at run time.

## Per-job image override

A job may pin its own image in `codefort.yml`:

```yaml
version: "1"
jobs:
  build:
    image: my-go-toolchain:latest   # must also carry provision + git on PATH
    steps:
      - run: go build ./...
```

The override image **must include `provision`** (the runner execs it inside
the container). The simplest way is to derive from this base:

```dockerfile
FROM codefort-ci:latest
RUN apt-get update && apt-get install -y --no-install-recommends golang && rm -rf /var/lib/apt/lists/*
```

Scope of the base image is isolation only — it deliberately bundles no language
toolchains. Add what your jobs need in a derived image.

`ci/Dockerfile.dev` builds one such image, `codefort-ci-dev:latest` (base + Go +
Node + the go-quality gate's static-analysis tools), which codefort's own
`codefort.yml` runs on:

```sh
docker build -t codefort-ci-dev:latest -f ci/Dockerfile.dev ci/
```

Because forgetting `image:` on a toolchain job only fails at run time
(`go: not found`), `cf ci validate` warns up front when a job runs a known
toolchain (go, npm, …) but pins no `image:`.

## Runtime notes

- Containers are named `codefort-ci-<jobID>-<job>` and started detached
  (`sleep infinity`); each is removed (`docker rm -f`) when its job finishes.
- A container runs as the codefortd `uid:gid` (`docker run --user`) with the
  checked-out workspace bind-mounted at `/work`, so files it writes stay owned
  by codefortd and workspace cleanup works.
- On startup the runner sweeps any leftover `codefort-ci-*` containers from a
  prior crash.
- Resource/network limits are not yet applied (tracked in cf issue #26).
