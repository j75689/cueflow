# Runner in a container

A [runner](../../docs/external-agents.md#run-agents-on-your-own-machine-runners) that works agents' tasks with Claude Code, inside a
container. The agent sees only what you hand it here: a Claude login, one GitHub token and an empty work directory.
Your own `gh` / Claude / SSH logins on the host stay out of reach.

## Set up

1. **Claude login.** On the host run `claude setup-token` and copy the token. (Mounting `~/.claude` does not work on
   macOS: the login is in the Keychain, not in a file.)
2. **GitHub token.** Create a fine-grained personal access token for only the repositories the agent may work on:
   Contents and Pull requests read/write, Metadata read. No Workflows, no Administration. Keep it separate from any
   token you give an MCP connector.
3. **Fill in the environment.**
   ```bash
   cd deploy/runner
   cp .env.example .env && chmod 600 .env     # set CLAUDE_CODE_OAUTH_TOKEN, GH_TOKEN, GIT_EMAIL
   ```
4. **Register.** Dashboard → Runners → Add runner gives a one-time `cfreg_...` token:
   ```bash
   docker compose run --rm runner register --url https://<your CueFlow> --token cfreg_... --name docker-runner
   docker compose up -d
   docker compose run --rm runner status
   ```
   The registration is kept in the `config` volume, so restarts and updates (`docker compose pull && docker compose
   up -d`) do not need it again.
5. Under **Connectors** add a **Runner pool** (label `claude-code`) and give the agent that runtime. Stop any other
   runner that is registered for the same pool, or they will share the tasks.

## Without a container

The image already contains the `cueflow` binary. To run a runner directly on a machine instead, download and verify the
binary of a release ([Verifying a release](../../SECURITY.md#verifying-a-release)) and follow
[Run agents on your own machine](../../docs/external-agents.md#run-agents-on-your-own-machine-runners). The image itself
is not covered by that signature.

## Stopping and updating

`docker compose stop`, `docker compose down` and `docker compose up -d` after a `pull` let the jobs that are running
finish first: the runner takes no new work, exits once they are done (at once when idle) and is then replaced. That
can take up to 20 minutes, the runner's shutdown grace, after which the jobs still running are canceled. To stop
sooner, run `docker compose kill -s TERM runner` while it waits: a second signal cancels the jobs now and reports
them as canceled (a third signal kills it outright). Avoid `docker compose stop -t 0`: it kills the runner outright, so nothing is reported and the jobs
fail as "runner stopped responding" two minutes later and are retried. `CUEFLOW_RUNNER_SHUTDOWN_GRACE` in `.env`
sets the grace in seconds (`0` cancels jobs at once); keep `stop_grace_period` in `docker-compose.yml` a minute
longer.

## Updating to the server's version

The Runners page flags a runner older than the server, and **Update now** asks it to update. A runner in this image
does not replace its own binary: the image is updated as one unit (it sets `CUEFLOW_RUNNER_UPDATE_MODE=image`, and
images built on it inherit that). The runner reports *image update needed*, and the page shows the tag to pull
(`<version>-runner`). It keeps working, and prints this line to its log (stdout) once for each request:

```
cueflow-runner: image update needed target=1.12.0 tag=1.12.0-runner request_id=0f8c6a1e-3b2d-4c5e-9f00-123456789abc
```

`target` is the server's version and `tag` the image tag of that version. The fields are space-separated
`key=value` pairs, and the format is kept stable for scripts.

Something on the host has to pull the image and recreate the container. Compose does not do it by itself. Recreating
lets running jobs finish first (see above).

- **The published image.** Set `CUEFLOW_RUNNER_IMAGE=ghcr.io/j75689/cueflow:<version>-runner` in `.env` to the
  server's version and run `docker compose pull && docker compose up -d`. With the default moving `runner` tag, a
  timer (cron, a systemd timer) that runs `docker compose pull -q && docker compose up -d` keeps the runner on the
  newest release.
- **`image-exit`.** With `CUEFLOW_RUNNER_UPDATE_MODE=image-exit` in `.env`, the runner also takes no new work after
  the line, finishes its jobs, prints the line again and exits with code **75**. It does this once per request. With
  `restart: unless-stopped`, Docker starts the old image again meanwhile, and it keeps working without exiting again
  for that request. The exit is a signal for a watcher on the host, not an update by itself.

### Rebuilding your own image

An image of your own ([docs/runner-image.md](../../docs/runner-image.md#your-own-dockerfile)) takes the base tag as
a build argument, so a watcher can rebuild it for the server's version:

```bash
#!/bin/sh
# Rebuild my-runner when the runner exits 75 (CUEFLOW_RUNNER_UPDATE_MODE=image-exit).
set -eu
cd /path/to/deploy/runner
docker events --filter type=container --filter event=die     --filter label=com.docker.compose.service=runner --format '{{.Actor.Attributes.exitCode}}' |
while read -r code; do
  [ "$code" = 75 ] || continue
  target=$(docker compose logs --no-log-prefix runner |
    sed -n 's/^cueflow-runner: image update needed target=\([^ ]*\) .*/\1/p' | tail -n 1)
  current=$(docker run --rm --entrypoint /usr/local/bin/cueflow my-runner version | cut -d' ' -f2)
  # Only an x.y.z release newer than what runs now.
  echo "$target" | grep -Eqx '[0-9]+\.[0-9]+\.[0-9]+' || continue
  [ "$target" != "$current" ] && [ "$(printf '%s\n%s\n' "$current" "$target" | sort -V | tail -n 1)" = "$target" ] || continue
  docker build --pull --build-arg CUEFLOW_RUNNER_TAG="$target-runner" -t my-runner .
  docker compose up -d
done
```

Instead of watching for the exit (`image` mode), you can poll the admin API with the admin token and act on
runners whose `update_state` is `image_update_needed`. Their `update_target` is the version:

```bash
curl -fsS -H "Authorization: Bearer $CUEFLOW_ADMIN_TOKEN" https://<your CueFlow>/api/v1/runners |
  jq -r '.[] | select(.name == "docker-runner" and .update_state == "image_update_needed") | .update_target'
```

The admin API is the source to trust for the version. The log line comes from inside the container, where an agent
that may use the shell runs as the same user, so a watcher that reads it accepts only an `x.y.z` newer than the
running version, as above, and builds only from the official base image. Never read the version from
`/config/update.json`: it is the runner's own state, and agents with `allow_shell` can edit it.

## Behind Cloudflare Access

If CueFlow is behind Cloudflare Access (or another proxy that wants its own credentials), create a service token
in Cloudflare Zero Trust, allow it in the application's policy (a Service Auth rule), and register with its two
headers. They are saved in `runner.json` in the `config` volume and sent on every request:

```bash
docker compose run --rm runner register --url https://<your CueFlow> --token cfreg_... --name docker-runner \
  --header 'CF-Access-Client-Id: <id>.access' --header 'CF-Access-Client-Secret: <secret>'
```

To keep them in `.env` instead, set `CUEFLOW_RUNNER_HEADERS="CF-Access-Client-Id: <id>.access\nCF-Access-Client-Secret: <secret>"`
(one `Name: value` per line; Compose turns `\n` in double quotes into a line break). It applies to `register` too,
wins over `runner.json` for a name set in both, and is not saved. The agent is not given the headers. Its calls to
CueFlow's tools go through a proxy that the runner listens on at `127.0.0.1`, and that proxy adds them. This
runner allows the shell, though, and the agent runs as the same user, so it can still read `runner.json` and the
runner's environment. Treat the service token like `GH_TOKEN`: give it a policy that lets it reach CueFlow and
nothing else. See [api.md](../../docs/api.md#runners) for the details.

## Other tools and agents

The compose file runs the published `ghcr.io/j75689/cueflow:runner` image: Claude Code, Codex, git, gh and nothing
else. To give agents more tools (Python, ffmpeg...) or another agent CLI (Gemini CLI, OpenCode, Goose), build your own
image on top of it: [docs/runner-image.md](../../docs/runner-image.md).

## Coding agents and the shell

A runner normally refuses everything an agent does on the machine except CueFlow's own tools. This one sets
`CUEFLOW_RUNNER_ALLOW_SHELL=true` (or `"allow_shell": true` in `runner.json`, or `register --allow-shell`), so the
agent may run commands and edit files, working in `/work`. Only the machine's owner can turn this on: the server cannot
ask for it, and every job this runner takes gets it, so give the pool to coding agents only.

The agent can read the container's environment, so `GH_TOKEN` and the Claude token are exposed to whatever it runs.
It also reads issues and code written by others, which may try to steer it. That is why the token is limited to the
repositories and permissions the work needs and the container has nothing else in it.

## What it limits

| | |
|---|---|
| Claude Code settings | `claude-settings.json` is mounted read-only as its managed settings: no `Co-Authored-By` on commits and no footer on pull requests. Edit it and `docker compose up -d --force-recreate` |
| Credentials | only `.env`: the Claude token and `GH_TOKEN` (`gh` and `git push` use it; `.env` is never copied into the image) |
| Files | `/work` (volume) and `/config` (volume); the root file system is read-only and the home directory is a tmpfs |
| Process | non-root, no capabilities, no new privileges, 4 GB memory, 512 processes; a job's leftover processes are stopped when it ends and tini reaps the rest ([details](../../docs/runner-image.md#processes-a-job-leaves-behind)) |
| Network | outbound only (CueFlow, GitHub, Anthropic); nothing listens, except, when the runner has headers, its tool server proxy on `127.0.0.1` |

`docker compose down -v` also removes `/work` and the registration; `docker compose down` keeps both. What the agent can
do on GitHub is whatever `GH_TOKEN` allows, so keep it to the repositories and permissions the work needs and protect
the default branch (require a pull request) so nothing reaches it without your review.
