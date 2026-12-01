#!/usr/bin/env bash
# Real-model acceptance of the Super bot team: dispatch (rule, model, @handle),
# execution, artifact review, memory, routine and audit, on a private temporary
# state directory. It reads the model route from the local configuration and
# prints only states, counts, durations and token totals: never keys, task text
# or model output. Opt-in because it calls a real model.
#
#   scripts/super-team-acceptance.sh [--help]
#
# Environment:
#   SUPER_NIUMA_REAL_TEAM_PROVIDER  named provider of the local configuration to
#                                   use (default: agnes-2.5-flash)
#   GO_BIN                          go command to use (default: go)
#   TEAM_ACCEPTANCE_TIMEOUT         go test timeout (default: 40m)
set -euo pipefail

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h | --help)
      sed -n '2,14p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_BIN="${GO_BIN:-go}"
TIMEOUT="${TEAM_ACCEPTANCE_TIMEOUT:-40m}"
raw="$(mktemp)"
trap 'rm -f "$raw"' EXIT

cd "$ROOT_DIR"
echo "== super team acceptance (real model; opt-in)"
status=0
SUPER_NIUMA_REAL_TEAM_ACCEPTANCE=1 "$GO_BIN" test ./internal/super/platform \
  -run '^TestSuperRealTeamAcceptance$' -count=1 -v -timeout "$TIMEOUT" >"$raw" 2>&1 || status=$?

# Only the test's own safe lines are shown: step results and failure reasons
# written with states and counts. Everything else in the raw output stays out.
sed -nE \
  -e 's/^[[:space:]]*real_team_acceptance_test\.go:[0-9]+: //p' \
  -e 's/^(--- (PASS|FAIL|SKIP).*)$/\1/p' \
  -e 's/^(ok[[:space:]].*|FAIL[[:space:]].*)$/\1/p' \
  "$raw" | sed -E '/^(panic|goroutine)/d'

echo
echo "== summary"
steps="$(grep -c 'TEAM_ACCEPTANCE step=' "$raw" || true)"
failed="$(grep -c 'TEAM_ACCEPTANCE step=.* status=FAIL' "$raw" || true)"
echo "steps=$steps failed_steps=$failed go_test_exit=$status"
if grep -q -- '--- SKIP' "$raw"; then
  echo "NOT ACCEPTED: the test was skipped"
  exit 3
fi
if [[ "$status" -ne 0 || "$failed" -ne 0 || "$steps" -eq 0 ]]; then
  echo "NOT ACCEPTED"
  exit 1
fi
echo "ACCEPTED"
