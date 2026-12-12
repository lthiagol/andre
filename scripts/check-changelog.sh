#!/usr/bin/env bash
# Require a CHANGELOG.md change when shipped code changes (AGENTS.md: every
# feature/change adds an entry under `Unreleased`).
#   usage: scripts/check-changelog.sh <base-ref> [head-ref]
# Opt out for pure refactors/tests by putting `[no changelog]` in any commit
# message of the range.
set -euo pipefail
base=${1:?usage: check-changelog.sh <base-ref> [head-ref]}
head=${2:-HEAD}
changed=$(git diff --name-only "$base...$head")
code=$(grep -E '^(andre|andre-core)/src/|^(andre|andre-core/)?Cargo\.toml$|^andre/Cargo\.toml$' <<<"$changed" || true)
if [ -z "$code" ]; then
  echo "changelog check: no shipped-code changes"; exit 0
fi
if grep -qx 'CHANGELOG.md' <<<"$changed"; then
  if git diff "$base...$head" -- CHANGELOG.md | grep -q '^+[^+]'; then
    echo "changelog check: OK"; exit 0
  fi
fi
if git log --format=%B "$base..$head" | grep -qi '\[no changelog\]'; then
  echo "changelog check: skipped by [no changelog]"; exit 0
fi
echo "changelog check: code changed without a CHANGELOG.md entry under Unreleased:" >&2
sed 's/^/  /' <<<"$code" >&2
exit 1
