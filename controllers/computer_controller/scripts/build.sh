#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$REPO_ROOT"

python -m PyInstaller \
  computer_controller/packaging/computer_controller.spec \
  --clean \
  --noconfirm

echo "Built dist/computer_controller"
