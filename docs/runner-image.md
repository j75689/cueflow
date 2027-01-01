# Customizing the runner image

[deploy/runner](../deploy/runner/README.md) runs a [runner](external-agents.md#run-agents-on-your-own-machine-runners)
from the published image `ghcr.io/j75689/cueflow:runner`. It contains CueFlow, Node.js, the ACP adapters for Claude
Code and Codex, git, gh and an SSH client, on Debian. When an agent needs more than that (another agent CLI, Python,
ffmpeg...), build your own image on top of it. You don't need a clone of this repository.

## Images and tags

All images are in one package, `ghcr.io/j75689/cueflow`. `runner` and `agents` are built for `linux/amd64` and
`linux/arm64`; `slim` only for amd64.

| Image | Newest release | One release |
|---|---|---|
| `runner`: agents + git, gh, SSH, started as `cueflow runner run` | `runner` | `<version>-runner`, e.g. `1.0.0-runner` |
| `agents`: CueFlow + Node.js and the Claude Code / Codex ACP adapters | `agents` | `<version>-agents` |
| `slim`: CueFlow only (distroless) | `latest` | `<version>` |

Images are built for [releases](https://github.com/j75689/cueflow/releases), not for every commit on `main`, and
`latest`, `agents` and `runner` move only when a release is cut. `FROM ...:runner` therefore follows the newest
release; pin `<version>-runner` to choose when to upgrade.

## Just a package or two

If all you need is a few Debian packages, use the `RUNNER_EXTRA_PACKAGES` build argument. It needs the source:
uncomment the `build:` block in `deploy/runner/docker-compose.yml` and give `image:` a local name such as
`cueflow-runner:local` (otherwise `docker compose pull` replaces your build with the published image), then run:

```bash
RUNNER_EXTRA_PACKAGES="python3 ffmpeg" docker compose up -d --build
```

Without a clone, build straight from the repository and set `CUEFLOW_RUNNER_IMAGE=my-runner` in `.env`:

```bash
docker build --target runner --build-arg RUNNER_EXTRA_PACKAGES="python3 ffmpeg" -t my-runner \
  https://github.com/j75689/cueflow.git#main
```

## Your own Dockerfile

Put the Dockerfile next to `deploy/runner/docker-compose.yml`. Install as root and switch back to `nonroot` at the
end:

```dockerfile
# The base image's tag: `runner` follows the newest release; `--build-arg CUEFLOW_RUNNER_TAG=1.12.0-runner` picks one.
ARG CUEFLOW_RUNNER_TAG=runner
FROM ghcr.io/j75689/cueflow:${CUEFLOW_RUNNER_TAG}
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends python3 python3-venv ffmpeg \
 && rm -rf /var/lib/apt/lists/*
RUN npm install -g --omit=dev @google/gemini-cli@0.74.1 opencode-ai \
 && npm cache clean --force
USER nonroot:nonroot
```

Then point the compose file at it. Either replace `image:` with `build: .`, or build and tag it yourself and set
`CUEFLOW_RUNNER_IMAGE` in `.env`:

```bash
docker build -t my-runner . && echo CUEFLOW_RUNNER_IMAGE=my-runner >> .env
docker compose up -d
```

`docker compose pull` cannot update an image that exists only on your machine. To pick up a newer base, rebuild with
`docker build --pull -t my-runner .` and run `docker compose up -d` again. When the server asks the runner to update
(**Update now**), rebuild for the server's version with
`docker build --pull --build-arg CUEFLOW_RUNNER_TAG=<version>-runner -t my-runner .`. A watcher on the host can do it
for you: [Rebuilding your own image](../deploy/runner/README.md#rebuilding-your-own-image).

Install what agents need at build time. At run time the root file system is read-only and the home directory is a
tmpfs. Anything an agent installs with `npm install -g` or `apt-get` fails, and anything it writes under `~` is gone
after a restart. Leave `ENTRYPOINT`, `CMD`, `WORKDIR` and `HEALTHCHECK` alone unless you mean to change how the runner
starts.

## Another ACP agent

A runner job names a *preset*, the runner pool connector's `preset` field: `claude-code`, `codex`, `gemini`,
`opencode`, `goose` or `custom`. The runner starts the preset's command, so the agent CLI has to be in the image and
the command has to find it:

| Preset | Default command | In your image |
|---|---|---|
| `claude-code`, `codex` | the adapter in the image | nothing to do |
| `gemini` | `npx -y @google/gemini-cli@0.74.1 --acp` (downloads it again after every restart) | install `@google/gemini-cli@0.74.1` and map the command to `gemini --acp` |
| `opencode` | `opencode acp` | install `opencode-ai`; the default command finds it on `PATH` |
| `goose` | `goose acp` | copy the `goose` binary from its release into `/usr/local/bin` |
| `custom` | none | map a command (any ACP server) |

The adapter and Gemini CLI versions are pinned in `internal/connectors/acpagent/pins.txt`; the presets and the image
follow it.

The mapping lives in `runner.json` in the `config` volume, next to the credentials `register` saved there:

```json
{
  "commands": { "gemini": "gemini --acp", "custom": "/usr/local/bin/my-acp-server --stdio" },
  "auth_methods": { "custom": "oauth-personal" },
  "models": { "gemini": "gemini-2.5-pro" },
  "efforts": { "codex": "medium" },
  "allow_presets": ["claude-code", "gemini"]
}
```

- `commands` replaces a preset's launch command.
- `auth_methods` names the ACP `authenticate` method, for agents that require one.
- `models` pins a model. It wins over the model the server asks for.
- `efforts` pins a thinking effort, set through the agent's `thought_level` option. It wins over the agent's effort.
- `allow_presets` refuses jobs for any other agent.
- `headers` are sent on every request to CueFlow, for a CueFlow behind Cloudflare Access: see
  [deploy/runner](../deploy/runner/README.md#behind-cloudflare-access). Agents are never given them.

The image has no editor, and the file belongs to `nonroot` with mode 0600. Edit it with the image's own Node.js:

```bash
docker compose run --rm --entrypoint node runner -e '
  const fs = require("fs"), f = process.env.CUEFLOW_RUNNER_CONFIG, c = JSON.parse(fs.readFileSync(f));
  c.commands = { ...c.commands, gemini: "gemini --acp" };
  fs.writeFileSync(f, JSON.stringify(c, null, 2), { mode: 0o600 });'
docker compose up -d --force-recreate
```

Credentials go in `.env`, like the Claude token:

- Gemini CLI: `GEMINI_API_KEY`, from a paid plan ([no longer tested](external-agents.md#external-agents-acp)).
- OpenCode: the provider's key, for example `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`.
- Goose: the provider's key, plus `GOOSE_PROVIDER` and `GOOSE_MODEL`.

Each agent process inherits the container's environment, except the `CUEFLOW_*` variables, plus `env` from `runner.json`
and `CUEFLOW_RUNNER_JOB` (see [Processes a job leaves behind](#processes-a-job-leaves-behind)). Finally, give the pool's
connector the matching `preset` and labels.

### Changing an adapter or Gemini CLI version

`internal/connectors/acpagent/pins.txt` is the only place the versions live: one `<package>@<version>` per line, `#`
comments allowed, LF line endings (CRLF is rejected). The `claude-code`, `codex` and `gemini` presets start
`npx -y <spec>` from it, and the `agents` and `runner` images install the two adapters from it. To bump one, edit its
line.

Gemini CLI is in no image; it only follows the `gemini` preset. When you bump it, also update every mention of
its version on this page and the [zh-TW page](zh-TW/runner-image.md); the Go test below fails on one you missed.

Check it before you push:

```bash
go test ./internal/connectors/acpagent/        # pins.txt, presets, Dockerfile and docs agree
docker build --target agents -t cueflow:agents .
scripts/check-agent-pins.sh cueflow:agents     # the image's adapters print the pinned versions
```

`scripts/check-agent-pins.sh [image]` defaults to `cueflow:agents`; pass `cueflow:runner` for the runner image. CI
runs the Go tests and runs the script against both images.

A new version can also change what an agent asks CueFlow about. `TestRealAgentsAskCueFlow` runs the real adapters
against a fake model, with no account, and checks that CueFlow's tools work and that the shell and file edits are
refused. `TestRealAgentsSendTheEffort` checks that an agent's effort reaches the model through Claude Code and Codex.
If a new Codex no longer lists the model that test uses, pick another one in `internal/e2e/realagents_test.go`. CI runs
both; to run them yourself:

```bash
npm install -g $(grep '^@agentclientprotocol/' internal/connectors/acpagent/pins.txt)
CUEFLOW_TEST_BACKEND=sqlite go test -count=1 -v -run TestRealAgents ./internal/e2e/
```

An agent that is not on `PATH` is skipped. Google Antigravity is tested too, at the version set in
`.github/workflows/ci.yml`.

**Upgrading.** The images now carry `claude-agent-acp` 0.120.1 (was 0.85.1) and `codex-acp` 2.18.0 (was 2.1.1), and
the `gemini` preset uses Gemini CLI 0.74.1 (was 0.62.0). The `CLAUDE_ACP_VERSION` and `CODEX_ACP_VERSION` build
arguments of the `agents` stage are gone, so `--build-arg CLAUDE_ACP_VERSION=...` no longer changes anything. To
build with other versions, edit `pins.txt` and build from that source.

## Credentials and work directories

Keep the arrangement described in [deploy/runner](../deploy/runner/README.md#what-it-limits). The image holds tools
only, never credentials, and each run gets only what you hand it.

| Path | Mount | Why |
|---|---|---|
| `/config` | named volume, read-write | `runner.json`: the runner token saved by `register` |
| `/work` | named volume, read-write | what agents clone and edit; `docker compose down -v` wipes it |
| `/etc/claude-code/managed-settings.json` | file, **read-only** | Claude Code settings the agent must not change |
| `/home/nonroot`, `/tmp` | tmpfs | the agents' own state; gone on restart |
| everything else | read-only root file system | the agent cannot change its own tools |

Secrets come from `.env` (`env_file`), never from `COPY` or `ARG` in a Dockerfile: anyone who pulls an image can read
everything built into it. Mount other files the agent must obey read-only too, such as an agent's managed policy or
an SSH `known_hosts`. Don't mount your home directory, `~/.ssh`, `~/.config/gh` or the Docker socket: each of those
hands the agent your own logins or the host itself.

## Processes a job leaves behind

When a job ends, the runner stops its agent's process group: SIGTERM, then SIGKILL after 5 seconds. A process that left
the group (started with `setsid`, with `nohup` from a shell the agent detached, or by a tool that daemonizes, such as a
dev server or a test cluster) is not in it. So the runner also marks every agent with `CUEFLOW_RUNNER_JOB=<job id>` in
its environment, which everything it starts inherits. After the group is stopped, the runner stops every process of
its own user that still carries that marker, with the same SIGTERM, 5 seconds, SIGKILL, and logs
`msg="leftover processes stopped" job=<id> count=<n> commands=<names>` when there were any. A process still running
10 seconds after its SIGKILL (stuck in the kernel, in D state) is left alone: the runner logs
`msg="could not stop leftover processes"` with its pid and name, and the job ends anyway. When the runner itself
stops, it does the same for any job it could not clean up.

- This works on Linux only, where the runner reads `/proc`. On macOS and other platforms, a job's processes are
  stopped by process group alone, as before, so whatever left the group keeps running.
- A process that clears or replaces its environment (`env -i`, a daemon that resets it) loses the marker and escapes.
- A process that makes itself non-dumpable, such as `ssh-agent`, cannot have its environment read, so it escapes
  too, and no log line mentions it.
- A process that has exited still has to be waited for by its parent. When its parent is gone, that is PID 1. In the
  runner image PID 1 is [tini](https://github.com/krallin/tini), which does that. You don't need `init: true` in
  compose. If you keep it, tini runs as PID 2 under Docker's init and registers as a child subreaper
  (`TINI_SUBREAPER` is set in the image), so reaping still works and tini prints no warning. If you start the image
  with `--entrypoint`, or run `cueflow runner run` as PID 1 in an image of your own, add an init yourself
  (`init: true`, `docker run --init`). Otherwise those processes stay zombies until the container hits its pids limit
  and agents can no longer start.

## Stopping the runner

On SIGTERM (`docker stop`, `docker compose down`, a recreate after a pull) the runner stops taking work and lets the
running jobs finish, for up to its shutdown grace (`shutdown_grace` in `runner.json` or
`CUEFLOW_RUNNER_SHUTDOWN_GRACE`, in seconds, default 20 minutes). Then it cancels what is still running and exits 0;
an idle runner exits at once. A second SIGTERM cancels the jobs at once, and a third stops the runner outright.

Give the container a stop timeout a minute longer than the grace. Otherwise it is killed in the middle of the
drain: nothing is reported, and the jobs fail as "runner stopped responding" when their two-minute lease runs out
and are retried, where before they were canceled within seconds. The defaults are shorter than the grace:

| Deployment | Default stop timeout | Set |
|---|---|---|
| Docker Compose | 10 s | `stop_grace_period: 21m` (in `deploy/runner/docker-compose.yml`) |
| `docker run` / `docker stop` | 10 s | `docker run --stop-timeout 1260`, or `docker stop -t 1260` |
| Kubernetes | 30 s | `terminationGracePeriodSeconds: 1260` in the pod spec |

If you cannot wait that long, set `CUEFLOW_RUNNER_SHUTDOWN_GRACE` at least 60 seconds below the stop timeout, or to
`0` to cancel jobs at once as before. tini passes the signal on. A derived image with an entrypoint of its own must `exec` cueflow (or forward
signals to it), or the runner never sees the SIGTERM.

## What stays the same

Images built `FROM ghcr.io/j75689/cueflow:runner` can rely on the following. A change to any of them is treated as a
breaking change:

- `/usr/local/bin/cueflow` is the CueFlow binary. The image starts as `cueflow runner run` under tini
  (`ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/cueflow", "runner"]`, `CMD ["run"]`). Putting tini in front
  of `cueflow runner` was a compatible change: `CMD ["run"]`, the binary path, the user, the configuration and
  subcommand arguments (`docker run <image> register ...`) behave as before, and tini passes signals on to the runner
  and its exit code back. An image or deployment that replaces the entrypoint (`--entrypoint`, `command:` in
  Kubernetes, an `ENTRYPOINT` of its own in a derived image) runs without tini, as all images did before.
- The runner reads its configuration from `/config/runner.json` (`CUEFLOW_RUNNER_CONFIG`).
- `/work` is the working directory. It is where agents work when the shell is allowed.
- The image runs as user `nonroot`, uid and gid 65532, with `HOME=/home/nonroot`.
- `apt-get` and `npm` are available, so a derived image can install packages as root.
- `CUEFLOW_RUNNER_UPDATE_MODE=image`: the runner does not replace its own binary. When the server asks it to update,
  it reports that it needs the image of the server's version and prints
  `cueflow-runner: image update needed target=<version> tag=<version>-runner request_id=<id>` to stdout. In
  `image-exit` mode it then finishes its jobs and exits with code 75, once per request
  ([details](../deploy/runner/README.md#updating-to-the-servers-version)).

The following may change in any release:

- the Debian release and the Node.js major version;
- the versions of the bundled ACP adapters;
- the exact list of preinstalled packages, beyond git, gh and an SSH client;
- the presets' default commands.

If your image depends on any of them, pin a `<version>-runner` tag.
