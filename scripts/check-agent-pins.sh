#!/usr/bin/env bash
# CI guard: the ACP adapters in the agents and runner images are the versions pinned in
# internal/connectors/acpagent/pins.txt, the same ones the presets start with npx.
# Usage: scripts/check-agent-pins.sh [image]   (default cueflow:agents)
set -euo pipefail

image="${1:-cueflow:agents}"
pins="$(dirname "$0")/../internal/connectors/acpagent/pins.txt"
if grep -q $'\r' "$pins"; then
  echo "pins.txt has CRLF line endings; it must use LF" >&2
  exit 1
fi

for bin in claude-agent-acp codex-acp; do
  spec="$(grep -E "^@agentclientprotocol/$bin@" "$pins")" || { echo "pins.txt has no @agentclientprotocol/$bin" >&2; exit 1; }
  want="${spec##*@}"
  got="$(docker run --rm --entrypoint "$bin" "$image" --version)"
  # claude-agent-acp prints a bare version, codex-acp "<package> <version>".
  if ! grep -qE "(^|[[:space:]])${want//./\\.}([[:space:]]|$)" <<<"$got"; then
    echo "$image: $bin --version printed \"$got\", want $want (pins.txt)" >&2
    exit 1
  fi
  echo "ok: $image $bin $want"
done
