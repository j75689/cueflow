# Built-in connectors

Everything CueFlow talks to is a connector: publishers, sources, search engines, LLMs, notifiers, image
generators and MCP servers used as agent tools. Connectors are added under **Connectors** in the dashboard;
their forms are generated from the plugin's config schema. To write a new one, see
[connectors.md](connectors.md).

| Kind | Types |
|---|---|
| Publisher | `mcp_publisher` - any MCP server that follows the [publisher contract](publisher-mcp.md), posting to the Threads/Instagram accounts picked per post (threads, carousels, videos and reels; videos are uploaded straight to the server) |
| Source | `rss` (RSS/Atom, GUID-deduplicated) · `imap` (mailbox folder, read-only) |
| Search | `searxng` (self-hosted) · `tavily` |
| LLM | `openai` (OpenAI, OpenRouter, Azure OpenAI, DeepSeek, Ollama, vLLM, LocalAI, any OpenAI-compatible) · `anthropic` (Claude API) · `anthropic_bedrock` (Claude on Amazon Bedrock) · `anthropic_vertex` (Claude on Google Vertex AI) · `gemini_vertex` (Gemini on Google Vertex AI) |
| Notifier | `telegram` (a bot messages a chat, group, channel or forum topic) · `smtp` (email). Each org picks one for its task alerts ([agentic-flow §6.2](agentic-flow.md#62-how-runs-end)) |
| Action | `mcp_action` - hands approved deliverables to one tool of an MCP server you run (`deliver` by default, arguments `{id, kind, title, payload, previous}`); only the worker calls it. Its optional **Description** (`description`) is shown to agents choosing where a deliverable goes ([agentic-flow §4](agentic-flow.md#choosing-where-a-deliverable-goes)) |
| Agent tools | `mcp_server` - any MCP server (HTTP or stdio); each tool set to allow, ask (you approve each call) or deny. Over HTTP it can send secret headers (stored encrypted), such as a Cloudflare Access service token |
| Image generation | `openai_image` (OpenAI / Azure / compatible) · `gemini_image` (AI Studio key) · `vertex_image` (Vertex AI, ADC) · `comfyui` (self-hosted) |
| Runtime | `acp_agent` (an external agent on the CueFlow host) · `runner_pool` (an external agent on a [runner](external-agents.md#run-agents-on-your-own-machine-runners)) · `external` (a self-driven agent) |

## LLM authentication

| Connector | Ways to authenticate |
|---|---|
| Anthropic Claude | API key · OAuth access token (adds the required OAuth beta header) · Bearer token for gateways · named `ant auth login` profile · or blank to use the server environment (`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_PROFILE`, the default profile) |
| Claude on Amazon Bedrock | Bedrock API key · AWS access key + secret (+ session token) · AWS profile · or blank to use the default AWS credential chain (env vars, `~/.aws`, IAM role) |
| Claude on Google Vertex AI | Service account key JSON · or blank to use Application Default Credentials |
| Gemini on Google Vertex AI | Same as above (for example `gcloud auth application-default login`). Needs a GCP project with billing enabled; billed by GCP, not by Google AI subscriptions |
| OpenAI-compatible | API key (Bearer; `api-key` header for Azure) · extra headers for gateways · none for local servers. Presets: OpenAI, OpenRouter, Azure OpenAI, DeepSeek, Ollama, vLLM, LocalAI. The **API** field picks the endpoint: `auto` (default) uses the Responses API for OpenAI's own address and Azure's v1 endpoint and Chat Completions for the rest. Azure's legacy endpoint (with an API version) is Chat Completions only |

Credentials entered in the UI are encrypted per connector (AES-256-GCM, bound to the connector row) and win
over server environment variables. For environment variables or credential files in Docker, see
`deploy/.env.example` and the commented `volumes:` example in `deploy/docker-compose.yml`.

## OpenAI connector: API

The `openai` connector's **API** field (`api` in the connector config, default `auto`; blank is `auto`) picks the endpoint:

| Value | Calls | When |
|---|---|---|
| `auto` | `/responses` or `/chat/completions` | `/responses` for provider `openai` with the base URL blank or at `api.openai.com` (regional hosts such as `eu.api.openai.com` included), and for `azure` with a blank API version (the v1 endpoint); `/chat/completions` for provider `openai` with any other base URL, Azure with an API version, OpenRouter, DeepSeek, Ollama, vLLM, LocalAI and `openai_compatible` |
| `chat` | `/chat/completions` | Always |
| `responses` | `/responses` | Always. Azure with an API version is refused: clear the version |

`gemini_vertex` always uses Chat Completions. Any other value is refused (`"API" must be one of auto, chat, responses`). The value is part of the connector's config, so there is no migration.

To use the Responses API on a compatible server or a gateway, set **API** to `responses`; the server has to implement `/responses`.

**Upgrading:** a connector saved before this field existed has no `api`, so it is `auto`. After the upgrade, an existing connector to OpenAI itself, and an Azure one with a blank API version, calls `/responses` instead of `/chat/completions`. Set **API** to `chat` to keep the old behaviour. A gateway or server of your own stays on `/chat/completions`, also when it is saved as provider `openai`. Run **Test** after upgrading: it now sends a tool and the connector's Effort on either API, as a run does.

Models that don't reason may refuse the encrypted reasoning the connector asks for on `/responses` ("Encrypted content is not supported with this model."). The connector then sends the call again without asking, and doesn't ask again until it is rebuilt.

Troubleshooting:

- Test or a run fails with an `llm: HTTP 404` error with **API** set to `responses`, or on an Azure v1 endpoint: check that the server implements `/responses`; if not, set **API** to `chat`.
- Azure: `the Responses API needs Azure's v1 endpoint: clear the API version` makes Test fail; the connector still saves. Use the `https://<resource>.openai.azure.com/openai/v1` base URL with the API version blank, or set **API** to `chat` (or `auto`) for the legacy endpoint.

## MCP server headers

The **MCP server** connector (`mcp_server`) sends these on every request over Streamable HTTP or SSE; stdio
sends no headers.

| Setting | Meaning |
|---|---|
| Bearer token | Sent as `Authorization: Bearer <token>`, stored encrypted |
| Extra headers | Plain headers, stored as they are |
| Secret headers | `Header-Name: value`, one per line, stored encrypted. Blank lines and lines starting with `#` are skipped |
| Sign requests with CueFlow's Google identity | An ID token in `X-Serverless-Authorization`, for a private Cloud Run service (see [below](#calling-private-services)) |

For a server behind Cloudflare Access, put the service token in **Secret headers**:

```
# Cloudflare Access service token
CF-Access-Client-Id: <client id>
CF-Access-Client-Secret: <client secret>
```

When the same header is set more than once, **Bearer token** wins over **Secret headers**, which wins over
**Extra headers**. Names match regardless of case (`x-env` and `X-Env` are one header). The Google identity
sets only `X-Serverless-Authorization`, so it can be combined with all three. A Secret headers line without a `:`,
with an invalid header name or with an empty value stops the connector when you Test it and whenever an agent loads
its tools (the server is then left out of the agent's tools) with `mcp server: secret headers: line N: ...`; the error
never quotes the line. An Extra headers entry with an invalid name or a control character in its value stops it too,
naming the header but not the value. On stdio neither field is read, nor is the bearer token.

**Upgrading.** Before Secret headers was added, an `mcp_server` connector with a bearer token and an Extra headers
entry such as `authorization` (any case but `Authorization`) sent one or the other at random on each request; now the
bearer token is always sent. Two Extra headers that differ only in case (`x-env` and `X-Env`) now send one value,
but which one is not fixed, so keep one spelling per name. A malformed Secret environment (stdio) line is
now reported as `mcp server: secret environment: line N: want KEY=VALUE`, without its value.
A Secret headers line with an empty value or an invalid name, or an Extra headers entry with an empty or invalid name
or a control character in its value, used to be saved and fail (or, for the empty secret value, be sent empty) on each
request; now Test connection reports it and agents leave that server out of their tools. Saving still accepts it, so
after upgrading, click **Test connection** on each Streamable HTTP/SSE MCP server connector.

## Action connectors for agents

An agent's deliverables go to the action connectors ticked under **Action connectors** in its settings; see
[agentic-flow §4](agentic-flow.md#choosing-where-a-deliverable-goes) for how it chooses and how a reviewer overrides.
Give each action connector a distinct name (two linked to the same agent must differ, ignoring case) and fill in
**Description** so the model can tell them apart; `kinds` only refuses items, it does not route them.

**Upgrading.** Migration `0029_agent_action_connectors.sql` (PostgreSQL and SQLite) adds `action_connector_ids` to
agents. Existing agents get an empty list. Saving an agent returns `400` for an id that is not an action connector, a repeated id, or two linked
connectors with the same name; an update that does not send `action_connector_ids` does not re-check them.

**Upgrading (no default action).** An approved deliverable with no action chosen no longer falls back to the oldest active (first created)
action connector: nothing runs and it is `DONE` at approval. This also applies to items already waiting in
`PENDING_REVIEW` (no migration). If you relied on the fallback, those deliverables stop being delivered: pick an action
on the deliverable's page before approving, or link the connector to the agent under **Action connectors** (an agent
with exactly one usable connector presets it). Deleting an action connector that a deliverable not yet `DONE` or
`REJECTED` chose now returns `409 in_use` (deleting it would clear the choice, and the item would run nothing):
deactivate it instead; approving or retrying such an item then ends `FAILED` with `connector "<name>" is disabled`.

## Web search

Agents without a search connector of their own use the first active one. The Docker Compose file includes
SearXNG; see [docker.md](docker.md#web-search).

## Calling private services

A connector that points at a private Cloud Run service can sign its requests with CueFlow's own Google identity
(an option on MCP and HTTP connectors), so helper services such as SearXNG, an MCP server or a video renderer
need no credentials of their own. See [deploy/cloudrun/README.md](../deploy/cloudrun/README.md).
