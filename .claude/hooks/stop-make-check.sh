#!/usr/bin/env bash
# Stop hook: runs `make check` before Claude finishes a turn.
# On failure, exit code 2 blocks the stop and the output (on stderr) goes back
# to Claude to fix. If Claude is already continuing because of this hook and
# the check fails again, report it but let the stop happen, to avoid a loop.
set -uo pipefail

input="$(cat)"
cd "${CLAUDE_PROJECT_DIR:-.}" || exit 1

if output="$(make check 2>&1)"; then
  exit 0
fi

echo "make check failed:" >&2
echo "${output}" | tail -n 80 >&2

if printf '%s' "${input}" | jq -e '.stop_hook_active == true' >/dev/null 2>&1; then
  echo "make check still failing after a retry; stopping so the user can look." >&2
  exit 0
fi
exit 2
