#!/usr/bin/env bash
# Builds the cueflow binaries attached to a GitHub Release (see .github/workflows/release-binaries.yml) and
# writes their SHA256SUMS. Run it after `make web` (`make release-binaries` does both): each binary embeds the
# dashboard staged in internal/webui/dist.
#
# The asset names and the SHA256SUMS format are what the runner self-updater and users verify against: raw
# binaries named cueflow-<os>-<arch> (no version, no archive), and SHA256SUMS exactly as sha256sum writes it,
# sorted by name. Windows is not built: internal/acpx needs process groups (Setpgid, syscall.Kill).
#
# With RELEASE_TAG set (vX.Y.Z, the workflow sets it on tag runs), the tag must match internal/version, or
# nothing is built: a release must not ship binaries that report another version.
# Usage: [RELEASE_TAG=vX.Y.Z] scripts/build-release.sh [outdir]   (default dist; relative to the repository root)
set -euo pipefail
cd "$(dirname "$0")/.."

out="${1:-dist}"
targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"

if [ -n "${RELEASE_TAG:-}" ]; then
  version="$(sed -n 's/^const Version = "\(.*\)".*/\1/p' internal/version/version.go)"
  if [ "${RELEASE_TAG#v}" != "$version" ]; then
    echo "tag $RELEASE_TAG does not match version.Version $version" >&2
    exit 1
  fi
fi
if [ ! -f internal/webui/dist/index.html ]; then
  echo "no dashboard in internal/webui/dist: run make web first" >&2
  exit 1
fi

mkdir -p "$out"
names=()
for target in $targets; do
  name="cueflow-${target%/*}-${target#*/}"
  echo "building $name"
  CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" \
    go build -trimpath -ldflags="-s -w -buildid=" -o "$out/$name" ./cmd/cueflow
  names+=("$name")
done

cd "$out"
printf '%s\n' "${names[@]}" | LC_ALL=C sort | xargs sha256sum >SHA256SUMS
cat SHA256SUMS
