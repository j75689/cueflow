# Contributing to CueFlow

Thanks for taking a look. CueFlow is maintained by one person in spare time, so small, focused changes
are the ones most likely to land quickly.

## Before you start

- **Bugs**: open an issue with the version, how CueFlow runs (Docker, Cloud Run, `go run`), what you did
  and what happened. Logs with secrets removed help.
- **Features**: open an issue first for anything beyond a small fix, so we can agree on the shape before
  you write it. New connectors are the most welcome kind of contribution; see
  [docs/connectors.md](docs/connectors.md).
- **Security problems**: never in an issue. See [SECURITY.md](SECURITY.md).

## Development setup

Requirements: Go 1.27+, Node 26+, Docker (for PostgreSQL).

```bash
make test-db                      # disposable PostgreSQL on :55432
export DATABASE_URL="postgres://cueflow:cueflow@localhost:55432/cueflow?sslmode=disable"
export CUEFLOW_SECRET_KEY=$(go run ./cmd/cueflow genkey)

go run ./cmd/cueflow              # API on :3000
go run ./cmd/mock-publisher-mcp   # mock publisher on :4010 (token dev-token)
cd web && npm install && npm run dev   # dashboard on :3001, proxies /api to :3000
```

Before opening a pull request:

```bash
make lint                         # go vet, tsc
make test                         # unit tests
make test-e2e                     # full chain against PostgreSQL
scripts/check-no-private-refs.sh  # what CI runs on the tree
```

Changing an ACP adapter or Gemini CLI version starts in `internal/connectors/acpagent/pins.txt`; see
[Changing an adapter or Gemini CLI version](docs/runner-image.md#changing-an-adapter-or-gemini-cli-version).

CI runs the same checks plus a Docker build and a secret scan (gitleaks).

## Rules that are not negotiable

- **No agent tool may publish.** Publishing happens only in the dispatch worker after a human approval.
  A pull request that adds a tool, flag or shortcut around that will not be merged.
- **Secrets stay encrypted.** Anything a connector stores goes through `internal/secret`.
- **Private addresses stay private.** `read_url`, sources and connectors must keep refusing internal
  hosts unless the operator opts in explicitly.
- **Migrations are append-only.** Add `internal/store/pg/migrations/000N_*.sql`; never edit a shipped one.

## Style

- Go: `gofmt`, `go vet`, errors wrapped with context, tests next to the code (table-driven where it fits).
- Web: TypeScript strict, Tailwind, no new UI library.
- Docs: English is the source of truth. Updating `docs/zh-TW/` and `README.zh-TW.md` in the same pull
  request is appreciated but not required; say so in the description if you skipped it.
- Commits follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/):
  `feat(crew): ...`, `fix(rss): ...`, `docs: ...`. One logical change per commit.

## Pull requests

- Describe what changed and why, and how you tested it.
- Keep refactors separate from behaviour changes.
- Expect a first reply within a week. If a change needs discussion, it may take longer.

## Releases

Releases are cut by [release-please](https://github.com/googleapis/release-please) (`.github/workflows/release.yml`):

1. Every merge to `main` updates an open pull request titled `chore(main): release X.Y.Z`. It holds the
   `CHANGELOG.md` entries generated from the Conventional Commit titles merged since the last release
   (`feat` and `fix` in particular, so write those titles for the people reading the changelog), and bumps the
   version in `.release-please-manifest.json` and `internal/version/version.go`.
2. `feat` raises the minor version, `fix` the patch, and a breaking change (`feat!:`, or a `BREAKING CHANGE:`
   footer) the major. To pick a version yourself, put `Release-As: X.Y.Z` on a line of its own in the pull
   request description: a squash merge uses the description as the commit body, which is where release-please
   reads it.
3. Merging the release pull request tags `vX.Y.Z` and publishes the GitHub Release with the same notes. The tag
   starts `image.yml`, which pushes `X.Y.Z`, `X.Y.Z-agents` and `X.Y.Z-runner`, and moves `latest`, `agents` and
   `runner` to them when the release is the newest one. Nothing else moves those three tags.

The tag also starts `release-binaries.yml`, which builds `cueflow-linux-amd64`, `cueflow-linux-arm64`,
`cueflow-darwin-amd64` and `cueflow-darwin-arm64` (no Windows build), writes `SHA256SUMS`, signs it with cosign
keyless (GitHub OIDC; no key to keep) and attaches the three kinds of file to that Release, the bundle
`SHA256SUMS.sigstore.json` last. It fails if the tag is not `internal/version`'s version. Pull requests that change the
build, and manual runs, build the binaries as the `dist` artifact and never sign or publish. Rerunning a finished tag run
does nothing (the Release already has the bundle); rerunning one that failed before the bundle was uploaded completes
it. To try the build locally, run `make release-binaries` (builds the dashboard first; output in `dist/`, removed by
`make clean`); `RELEASE_TAG=vX.Y.Z make release-binaries` also checks the tag against the version. How users verify the
files is in [SECURITY.md](SECURITY.md#verifying-a-release). That identity includes the workflow's file name, so renaming
`release-binaries.yml` or the asset names breaks every verifier. Keep GitHub's *immutable releases* setting off for
this repository: the workflow uploads to the Release after release-please has created it.

Pushes to `main` build no images. For a test image, run *Actions → image → Run workflow* on a branch; it is
tagged with the branch name (`main`, `main-runner`, ...) and `sha-<commit>`. Release tags (`v*`) are immutable.

By contributing you agree that your contribution is licensed under the Apache-2.0 license of this repository.
