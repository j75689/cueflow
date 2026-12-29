# Security policy

CueFlow stores LLM API keys, OAuth tokens and mailbox passwords (encrypted with `CUEFLOW_SECRET_KEY`),
exposes an MCP endpoint, and can start external agents on machines you own. Please report anything that
weakens those guarantees privately.

## Reporting a vulnerability

Use GitHub's private vulnerability reporting: **Security → Report a vulnerability** on this repository.
Do not open a public issue for a security problem.

Include what you found, how to reproduce it, and which version or commit you tested. You will get a
first reply within 7 days. CueFlow is maintained by one person without an on-call rotation, so a fix may
take longer than a reply; you will be told when one is available or if the report is declined.

## Supported versions

Only the latest release and `main` receive fixes. There are no backports.

## Verifying a release

From the first release after the one that adds `release-binaries.yml`, each GitHub Release carries
`cueflow-linux-amd64`, `cueflow-linux-arm64`, `cueflow-darwin-amd64` and `cueflow-darwin-arm64` (no Windows
build), a `SHA256SUMS` file and `SHA256SUMS.sigstore.json`, a [Sigstore](https://www.sigstore.dev/) bundle that
signs `SHA256SUMS` (keyless, with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) v3 or
later). Earlier releases, v1.11.0 included, have none of these. Download the binary and both files, check the
signature, then the checksum:

```bash
TAG=$(gh release view --repo j75689/cueflow --json tagName --jq .tagName)   # or set it: TAG=vX.Y.Z
OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
gh release download "$TAG" --repo j75689/cueflow --pattern "cueflow-$OS-$ARCH" --pattern SHA256SUMS --pattern SHA256SUMS.sigstore.json
cosign verify-blob --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/j75689/cueflow/.github/workflows/release-binaries.yml@refs/tags/$TAG" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-trigger push SHA256SUMS \
&& sha256sum -c --ignore-missing SHA256SUMS
chmod +x "cueflow-$OS-$ARCH" && "./cueflow-$OS-$ARCH" version    # cueflow X.Y.Z
```

The signing identity is this workflow at that tag: `https://github.com/j75689/cueflow/.github/workflows/release-binaries.yml@refs/tags/vX.Y.Z`,
issued by `https://token.actions.githubusercontent.com`. Only the tag push signs; a pull request or manual run of
the workflow builds the binaries but never signs or publishes. If `cosign verify-blob` fails, or `sha256sum`
does not print `OK`, do not run the file; report it as a vulnerability. `SHA256SUMS` may list more files than you
downloaded (`--ignore-missing` skips them). With the repository checked out, `scripts/verify-release.sh vX.Y.Z`
downloads a whole release and does all of this (it needs `gh`, `cosign` and `sha256sum`).

On macOS the binary is not notarized. A file downloaded with `gh` or `curl` is not quarantined, so it runs after
the checks above; one downloaded in a browser is, and Gatekeeper blocks it until you remove the flag with
`xattr -d com.apple.quarantine <file>`.

## What is in scope

- Anything that lets an agent publish, or lets a tool call bypass the allow / ask / deny setting
- Reading or decrypting stored connector credentials without the secret key
- Authentication bypasses on the dashboard, `/api/v1/*`, `/api/runner/*`, `/mcp*` or `/internal/*`
- SSRF through `read_url`, sources or connectors reaching private addresses
- Escaping the restrictions placed on an external agent (ACP) or a runner

## What is out of scope

- Instances exposed to the internet without `CUEFLOW_ADMIN_TOKEN` or Cloudflare Access; the local
  Docker setup binds to `127.0.0.1` for a reason
- Issues in third-party services CueFlow talks to (LLM providers, publishers and MCP servers you add)
- Prompt injection that only affects the content of a draft, since every draft is reviewed by a human
  before publishing
