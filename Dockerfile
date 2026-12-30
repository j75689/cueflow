# syntax=docker/dockerfile:1
#
# Images (targets):
#   slim         default. CueFlow only (distroless). Built-in agents and LLM connectors.
#   agents       + Node.js and the ACP adapters for Claude Code and Codex (external agents).
#   runner       agents + git and gh, started as `cueflow runner run` (deploy/runner).
#
#   docker build -t cueflow:slim .
#   docker build --target agents -t cueflow:agents .
#   docker build --target runner -t cueflow:runner .
#   docker build --target runner --build-arg RUNNER_EXTRA_PACKAGES="python3 ffmpeg" -t cueflow:runner .
#
# Needs BuildKit (the default since Docker 23) for the platform arguments.
# All three are published to ghcr.io (see .github/workflows/image.yml); docs/runner-image.md shows how
# to build your own runner on top of the published one.

# 1. Dashboard (Next.js static export). It and the Go build run on the build machine's platform and
#    cross-compile, so an arm64 image does not build them under emulation.
FROM --platform=$BUILDPLATFORM node:26-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# 2. Go binaries with the dashboard embedded
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/out/ ./internal/webui/dist/
RUN export CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
 && go build -trimpath -ldflags="-s -w" -o /out/cueflow ./cmd/cueflow \
 && go build -trimpath -ldflags="-s -w" -o /out/mock-publisher-mcp ./cmd/mock-publisher-mcp

# 3. agents: Node.js plus the ACP adapters for Claude Code and Codex, for the
#    "External agent (ACP)" runtime. Other presets (Gemini CLI, OpenCode...) run via npx or PATH.
#    The adapter versions come from internal/connectors/acpagent/pins.txt, the presets' pins.
FROM node:26-bookworm-slim AS agents
# ca-certificates: the Go binary verifies TLS with the system trust store (node images ship without it).
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && test -s /etc/ssl/certs/ca-certificates.crt
COPY internal/connectors/acpagent/pins.txt /tmp/agent-pins.txt
RUN if grep -q "$(printf '\r')" /tmp/agent-pins.txt; then echo "pins.txt has CRLF line endings; it must use LF" >&2; exit 1; fi \
 && specs="$(grep -E '^@agentclientprotocol/(claude-agent-acp|codex-acp)@' /tmp/agent-pins.txt)" \
 && [ "$(echo "$specs" | wc -l)" -eq 2 ] || { echo "pins.txt: want 2 adapter specs, got: $specs" >&2; exit 1; } \
 && npm install -g --omit=dev $specs \
 && rm /tmp/agent-pins.txt \
 && npm cache clean --force \
 && groupadd -g 65532 nonroot && useradd -u 65532 -g nonroot -m -d /home/nonroot nonroot
COPY --from=build /out/ /usr/local/bin/
ENV CUEFLOW_ADDR=0.0.0.0:3000 HOME=/home/nonroot
EXPOSE 3000
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/cueflow", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/cueflow"]

# 4. runner: a machine that works agents' tasks (see deploy/runner). It adds git and gh so the agent
#    can clone, push a branch and open a pull request with the token it is given (GH_TOKEN), and
#    nothing else of the host: the work directory and the runner credentials are volumes.
#    RUNNER_EXTRA_PACKAGES adds Debian packages (space-separated) for agents that need a tool or two.
#    tini is PID 1: it reaps the orphans agents leave behind, which would otherwise stay zombies.
#    TINI_SUBREAPER lets it reap as PID 2 too, under `init: true`, instead of warning that it can't.
#    CUEFLOW_RUNNER_UPDATE_MODE=image: the image is updated as one unit, so the runner only reports that the
#    server wants a newer one (images built FROM this one inherit it); see deploy/runner/README.md.
FROM agents AS runner
ARG RUNNER_EXTRA_PACKAGES=""
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends git gh openssh-client tini ${RUNNER_EXTRA_PACKAGES} \
 && rm -rf /var/lib/apt/lists/* \
 && git config --system credential.helper '!gh auth git-credential' \
 && git config --system --add safe.directory '*' \
 && mkdir -p /work /config && chown nonroot:nonroot /work /config
ENV CUEFLOW_RUNNER_CONFIG=/config/runner.json TINI_SUBREAPER=1 CUEFLOW_RUNNER_UPDATE_MODE=image
WORKDIR /work
USER nonroot:nonroot
HEALTHCHECK NONE
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/cueflow", "runner"]
CMD ["run"]

# 5. slim (default, last stage): distroless, no Node.js and no external agents.
FROM gcr.io/distroless/static-debian12:nonroot AS slim
COPY --from=build /out/ /usr/local/bin/
ENV CUEFLOW_ADDR=0.0.0.0:3000
EXPOSE 3000
USER nonroot:nonroot
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/cueflow", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/cueflow"]
