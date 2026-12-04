# codefort CI base image.
#
# codefortd runs each CI job in a throwaway container and execs `provision
# apply <plan> --json` inside it (see cmd/codefortd/ci_runner.go, #411), so
# every image used for CI must carry `provision` and `git` on PATH. This is the
# default image (CODEFORT_CI_DEFAULT_IMAGE=codefort-ci:latest); per-job
# `image:` overrides in codefort.yml should derive from it (FROM
# codefort-ci:latest) or bundle provision the same way.
#
# `curl` is baked in too: provision has no HTTP prober, so an HTTP check is a
# `run: curl -sf <url> | grep -q <text>` step (codefort.yml's `smoke` job).
#
# Scope is otherwise isolation only — no language toolchains are baked in. A
# repo that needs Go/node/etc. authors a per-job `image:` pointing at a
# toolchain image that also carries provision.
#
# Build (from the codefort repo root):
#   1. produce a provision binary into ci/provision (see ci/README.md)
#   2. docker build -t codefort-ci:latest ci/
FROM debian:stable-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends git ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*

# provision is glibc-linked (a plain `cargo build --release`) — fine here
# since debian:stable-slim is glibc-based. See ci/README.md.
COPY provision /usr/local/bin/provision
RUN chmod +x /usr/local/bin/provision && provision --version

# Jobs run as the codefortd uid:gid (injected via `docker run --user` at exec
# time) with the checked-out workspace bind-mounted at /work.
WORKDIR /work
