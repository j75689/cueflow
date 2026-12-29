#!/usr/bin/env bash
# Checks the binaries attached to a release (see .github/workflows/release-binaries.yml): downloads every asset of
# the tag, verifies the Sigstore signature over SHA256SUMS against this repository's release workflow and that
# tag, then the files against SHA256SUMS. When a binary for this machine is attached, it must also report the
# tag's version. Needs gh, cosign (v3) and sha256sum.
# Usage: scripts/verify-release.sh vX.Y.Z
set -euo pipefail

tag="${1:?usage: scripts/verify-release.sh vX.Y.Z}"
repo=j75689/cueflow
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT

gh release download "$tag" --repo "$repo" --dir "$dir"
cd "$dir"
cosign verify-blob --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/$repo/.github/workflows/release-binaries.yml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-trigger push SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) arch="$(uname -m)" ;;
esac
bin="cueflow-$os-$arch"
if [ ! -f "$bin" ]; then
  echo "ok: $tag verified ($bin is not attached, version not checked)"
  exit 0
fi
chmod +x "$bin"
got="$("./$bin" version)"
if [ "$got" != "cueflow ${tag#v}" ]; then
  echo "$bin reports \"$got\", want \"cueflow ${tag#v}\"" >&2
  exit 1
fi
echo "ok: $tag verified, $bin reports $got"
