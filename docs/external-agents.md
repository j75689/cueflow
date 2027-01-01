# External agents, runners and MCP

An agent in CueFlow normally runs on the built-in LLM tool loop. Three other arrangements exist, and in all of
them the agent keeps using CueFlow's tools, so drafts still go to Review and nothing is published by an agent.

## External agents (ACP)

An agent can run its tasks in Claude Code, Codex, Gemini CLI, OpenCode or Goose instead of the built-in loop,
over the [Agent Client Protocol](https://agentclientprotocol.com). Add an *External agent (ACP)* runtime
connector and pick it as the agent's *Runtime*. The external agent gets CueFlow's tools through a per-run MCP
server; shell and file access are refused unless the owner of the machine allows them (for a coding agent, see
[deploy/runner](../deploy/runner/README.md)). With Claude Code you can use a Claude subscription
(`claude setup-token`, paste the token into the connector).

On Docker this needs the `agents` image ([docker.md](docker.md#image-variants)); on Cloud Run there is no agent
CLI, so use a runner instead.

**Gemini CLI.** Google [ended Gemini CLI for personal accounts](https://developers.googleblog.com/an-important-update-transitioning-gemini-cli-to-antigravity-cli/)
(free, AI Pro and AI Ultra) on 2026-06-18; it still works with an enterprise license or a paid API key. The `gemini`
preset stays but is no longer tested, and with 0.74.1 it can't use CueFlow's tools: Gemini CLI loads no MCP server in a
folder it does not trust.

**Tools.** The run's MCP server marks each of CueFlow's own tools with `_meta` `{"anthropic/alwaysLoad": true}`
(`tools/list`), so Claude Code loads them at the start instead of deferring them behind its tool search, where a
search that missed could make the agent conclude that a granted tool such as `web_search` does not exist. `cueflow
mcp-bridge` passes `_meta` through unchanged, and a self-driven agent's `/mcp` gets it on every tool. Tools of a
connected MCP server (`mcp_server` connector) get no `_meta` and stay deferred: a large server would otherwise fill
the agent's context on every run. There is no setting for this.

Every ACP run, local or on a runner, also starts with a note in the prompt:

> Tools in this run: `<CueFlow's tool names>`. Tools from connected servers, unavailable if their server fails:
> `<connector tool names>`. Your client may not have loaded them all; if one is missing, search its exact name
> before saying so.

The second sentence appears only when the agent has connected servers. If a connected server could not list its tools
when the run started, the note names it with its tool-name prefix, for example `Notes (notes__)`: "Connected
servers that failed to list their tools at run start, whose tools may still be served under these name prefixes:
Notes (notes__); to find them, search the prefix." Prefixes are explained in
[agentic-flow.md](agentic-flow.md#11b-external-tools-mcp-servers).

**Permissions.** CueFlow can only refuse what the agent asks about. If the agent offers a session mode named
`default` (Claude Code, Gemini CLI), every run is put in it before the prompt, whatever `permissions.defaultMode` the
machine sets; if the mode can't be set, the run fails. Which actions the agent asks about in that mode is still up to the
agent: Google Antigravity 1.6.2, for example, writes files and searches the web without asking. To make it ask before
it writes, put `{"permissions": {"ask": ["write_file(*)"]}}` in `~/.gemini/antigravity-cli/settings.json` on the machine
that runs it. No setting makes it ask before a search, so *Allow web* can't stop that. Codex has no `default`;
unless the machine allows the shell, it is put in `read-only`, where it asks before it edits a file or runs a command
outside its sandbox, but still runs commands that only read inside it. OpenCode and Goose keep their own mode. An action the agent does not ask about never reaches CueFlow, so where that matters,
also restrict it in the agent's own settings or run it in a container ([deploy/runner](../deploy/runner/README.md)).

An agent that ends its turn at a refusal without another word has not finished: the task waits for a human, with the
refused action in the thread.

**Effort.** An agent's *Effort* is set through the ACP session option of category `thought_level` (claude-agent-acp and
codex-acp offer it as a select), after the model, from the levels the agent lists once the model is set, and before the
permission mode. The level is matched by value, then by name, in any case. A level the agent doesn't offer fails the run
and lists the available ones ("effort "max" is not offered by this agent for this model; available: low, medium,
high"); an agent or model without the option fails with "this agent offers no effort setting for this model; leave
Effort blank". An agent that confirms another level than the one set fails the run too ("effort "high" was set but the
agent confirmed "low""). These failures, and a model the agent doesn't offer, are not auto-recovered: the run fails once and the task waits for a
human with the error in the thread (an error from the request that sets the level is retried). Blank sets nothing. The run records the level the agent confirmed. On a runner, the runner's
`efforts` pin wins ([runner-image.md](runner-image.md)); a runner from before effort support ignores it (see
[agentic-flow.md](agentic-flow.md#65-effort)).

Claude Code's own `CLAUDE_CODE_EFFORT_LEVEL` would win over that level without the run showing it, so an agent with an
effort doesn't get the variable, whether it comes from the machine, the connector or `runner.json`; with a blank effort
it is passed on. CueFlow can't see it in the `env` block of Claude Code's `settings.json`: remove it there.

**Environment.** An external agent, and a stdio MCP server (`mcp_server` connector), on the CueFlow host or on a
runner, inherits the host's environment without CueFlow's own settings: every `CUEFLOW_*` and `DATABASE_*`
variable is left out, which covers the secret key, the database URLs, the admin and MCP tokens and their
`_FILE` paths. Everything else is passed, such as `PATH`, `HOME` and provider credentials (`ANTHROPIC_*`,
`AWS_*`, `GOOGLE_*`). To give the agent or server something on purpose, put it in the connector's
environment variables; those are always passed, whatever their names.

This filters what the child inherits; it does not isolate it. A child running as the same OS user can
still read the server's environment (`/proc/<pid>/environ` on Linux) and any `<NAME>_FILE` path, and it
can use the host's cloud identity (the metadata server, Application Default Credentials) to read the
`gcpsm://` secrets itself. An ACP agent or stdio MCP server on the CueFlow host shares the server's OS user
and cloud identity, so use one only where that is trusted; in production, run agents on a
[runner](#run-agents-on-your-own-machine-runners).

## Control CueFlow from other agents (MCP)

CueFlow serves an MCP endpoint at `/mcp` so an external agent (Claude Code, Codex, Cursor...) can run
the board for you: list agents and tasks, create and assign tasks, comment (answering an agent that is
waiting on you), move, start or stop tasks, and list deliverables. It cannot approve or act on anything;
that stays in the dashboard.

Set `CUEFLOW_MCP_TOKEN` in `deploy/.env` (`openssl rand -hex 32`), restart, then for example:

```bash
claude mcp add --transport http cueflow http://localhost:3000/mcp \
  --header "Authorization: Bearer $CUEFLOW_MCP_TOKEN"
```

The tools are listed in [api.md](api.md#mcp-external-agents).

## Run agents on your own machine (Runners)

A **Runner** is a machine you own that works agents' tasks, like a CI self-hosted runner. It only makes
outbound connections, runs the agent CLI (Claude Code, Codex...) locally with *its own* credentials, and the
agent still uses CueFlow's tools, so drafts go to review and nothing is published. It works against a local
CueFlow or one running elsewhere.

1. Dashboard → **Runners → Add runner**; copy the command it shows.
2. On the machine (it needs the `cueflow` binary and the agent CLI). A release publishes the binary for Linux and
   macOS (amd64 and arm64) with a signature to check it against; see [Verifying a release](../SECURITY.md#verifying-a-release)
   for the download and the check, then put the file on your `PATH`:
   ```bash
   sudo install -m 0755 "cueflow-$OS-$ARCH" /usr/local/bin/cueflow
   cueflow version                                   # cueflow X.Y.Z
   ```
   Releases before the first one with signed binaries have none; build from source instead (`make build` puts it in
   `bin/cueflow`). Then register and run:
   ```bash
   cueflow runner register --url http://localhost:3000 --token cfreg_... --name mbp
   cueflow runner run
   ```
3. Under **Connectors**, add a **Runner pool** (label `claude-code`) and select it as an agent's *Runtime*. With
   several labels, *Match labels* decides whether a runner needs all of them (`all`, the default) or one (`any`).
   When several runners match, set a higher **Priority** (Runners page, or the optional Priority field of *Add runner*;
   -100..100, default 0; runners that existed before upgrading are at 0) on the machine that
   should take the work first. A lower-priority runner takes a job only while every higher one is at its concurrency
   limit, offline or disabled, or once the job has waited 30 s. A higher runner with a free slot holds back every job
   it matches, so with a burst the lower one gets the rest after the higher one fills up. Keep the preferred
   runner's `poll_interval` at 30 s or less.

Local policy wins: the runner's own `runner.json` can only narrow what the server asks for (allowed presets, no web,
which command to run, which ACP login to use), and `cueflow runner status` checks the connection. Revoking a runner in
the dashboard stops it at once. Behind Cloudflare Access, register with the service token's headers
(`register --header 'CF-Access-Client-Id: ...'`); they are sent on every request and never given to the agent.
Details and an example: [api.md](api.md#runners).

### Updating a runner

The Runners page flags a runner older than the server. **Update now** (dashboard only: runner and agent tokens cannot
ask for it) asks it to move to the server's version, and the page shows how that goes. The server only names its
version. The runner downloads that release's `cueflow-<os>-<arch>` from GitHub and checks the signature of its
`SHA256SUMS` (the release workflow on that tag, through Sigstore's public trust root, cached next to `runner.json`)
and the file's checksum. It runs `<new binary> version`, then `<new binary> runner run -check` with the runner's own
arguments, environment and working directory, which reads its flags and `runner.json` and exits: a new version that
cannot start as this runner fails the update here, with its error, before anything is replaced. It then lets its
running jobs finish, puts the new binary in place of the old one (keeping it as `cueflow.prev`) and restarts with the
same arguments. If the new version gets no claim answered within two minutes, or keeps dying (its third start,
counted before it reads `runner.json`), the runner puts `cueflow.prev` back and reports *rolled back* with its last
error. A failed or rolled-back update is not tried again until you click Update now again. The ACP adapters move with
it: the presets run the versions pinned in the new binary (`npx -y <pin>`), and an adapter installed on the machine
is used only if it is that version.

- The runner replaces its own file, so its directory must be writable by the user it runs as. A binary installed
  with `sudo install` to a root-owned `/usr/local/bin` is never updated: the runner reports *refused
  (not_writable)*, and you update it by hand. Install it into a directory of the runner user's to allow updates.
- `"auto_update": false` in `runner.json` (or `CUEFLOW_RUNNER_AUTO_UPDATE=false`) refuses every update, Update now
  included. It can only refuse: nothing on the machine can make the runner update.
- With `allow_shell` the agents run as the runner's user, so they can write where it can, including its binary. The
  runner only ever installs a release whose signature checks out, but give such a runner a machine or container of
  its own.
- `CUEFLOW_RUNNER_UPDATE_MODE` picks how the runner updates: `binary` (the default) replaces its own file; `image`
  only reports *image update needed* and keeps working; `image-exit` also finishes its jobs and exits with code 75.
  Anything else stops the runner at start. Both image modes are for containers (below).
- If the download, the signature, the checksum, the check or the swap fails, the runner reports *failed* with the
  reason and keeps running the old binary. Its progress is kept in `update.json` next to `runner.json`; a request
  that failed is never retried by itself. Agents with `allow_shell` can edit that file to suppress an update, but
  nothing in it can make the runner install an unverified binary.
- Upgrading: the check is made by the runner that is updating, and the count of starts by the new version. A runner
  without them (older than the release that added `-check`) updates to any version as before, with neither. A new
  version that does not know `-check` is updated to anyway, with a warning in the runner's log (`the new version
  cannot check this runner's config before the swap; updating without`).
- Not covered: a new version that passes the check before the swap but then fails at start before `runner run` has
  parsed its flags, for example a crash in Go package initialisation that happens only under the service manager, is
  restarted by it without being rolled back. Put `cueflow.prev` back in place of the binary by hand, then click
  Update now again to retry.
- **Update now** needs the admin token or Cloudflare Access. On an install with neither, `/api/v1` is open to anyone who
  can reach it, as for every other admin endpoint. The server itself is never updated this way; you deploy it.
- In a container the image is updated as a whole instead: [deploy/runner](../deploy/runner/README.md#updating-to-the-servers-version).

To keep the agent away from your own logins, run the runner in a container with its own Claude token, a GitHub token
of its own and a clean work directory: [deploy/runner](../deploy/runner/README.md). To add tools or another agent CLI
to that container, see [runner-image.md](runner-image.md).

## Self-driven agents

An agent can also drive itself: give it the **External (self-driven)** runtime, create an agent token on its
edit page, and connect any MCP client to `/mcp` with it. The agent claims its own tasks (`claim_task`) and
works them with the same tools. See [api.md](api.md#runners).
