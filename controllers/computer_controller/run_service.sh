#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -x "$REPO_ROOT/dist/computer_controller" ]]; then
  exec "$REPO_ROOT/dist/computer_controller"
fi

cd "$REPO_ROOT"
exec python -m computer_controller.run_server
