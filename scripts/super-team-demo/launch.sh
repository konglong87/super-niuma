#!/usr/bin/env bash
# Start the built Desktop app on a demo Super state directory, for README
# screenshots. It never reads or writes the real ~/.super-niuma.
#
#   STATE_DIR="$(mktemp -d)"
#   go run ./scripts/super-team-demo -state-dir "$STATE_DIR"
#   scripts/super-team-demo/launch.sh "$STATE_DIR"
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
APP="${DEMO_APP:-${ROOT}/desktop-v2/build/bin/niuma.app}"

if [[ $# -ne 1 || "$1" != /* ]]; then
  echo "usage: $0 /absolute/path/to/demo-state-dir" >&2
  exit 2
fi
STATE_DIR="$(cd "$1" && pwd -P)"

if [[ ! -f "${STATE_DIR}/.super-team-demo" ]]; then
  echo "refusing: ${STATE_DIR} was not made by scripts/super-team-demo" >&2
  exit 2
fi
if [[ "${STATE_DIR}" == "$(cd "${HOME}/.super-niuma" 2>/dev/null && pwd -P || true)" ]]; then
  echo "refusing: that is the real Super state directory" >&2
  exit 2
fi
if [[ ! -d "${APP}" ]]; then
  echo "app not found: ${APP} (build it with scripts/build-desktop-v2.sh)" >&2
  exit 2
fi

# A second instance would hand the launch to the first one, which still points
# at its own state directory.
if pgrep -f "${APP}/Contents/MacOS/niuma-desktop" >/dev/null; then
  echo "the demo app is already running; quit it first" >&2
  exit 2
fi

# open(1) would not pass the variable on, so start the executable directly.
export SUPER_NIUMA_STATE_DIR="${STATE_DIR}"
exec "${APP}/Contents/MacOS/niuma-desktop"
