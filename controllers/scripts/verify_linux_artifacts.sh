#!/usr/bin/env bash

set -euo pipefail

if [[ $# -ne 2 ]]; then
    echo "usage: verify_linux_artifacts.sh <artifact-dir> <x86_64|arm64>" >&2
    exit 1
fi

ARTIFACT_DIR="${1:?usage: verify_linux_artifacts.sh <artifact-dir> <x86_64|arm64>}"
EXPECTED_ARCH="${2:?usage: verify_linux_artifacts.sh <artifact-dir> <x86_64|arm64>}"

case "$EXPECTED_ARCH" in
    x86_64|arm64)
        ;;
    *)
        echo "Unsupported architecture: $EXPECTED_ARCH" >&2
        exit 1
        ;;
esac

require_file() {
    local path="$1"
    if [[ ! -f "$path" ]]; then
        echo "Missing artifact: $path" >&2
        exit 1
    fi
}

check_arch() {
    local path="$1"
    local info
    info="$(file "$path")"
    echo "$info"

    case "$EXPECTED_ARCH" in
        x86_64)
            [[ "$info" == *"ELF 64-bit"* && "$info" == *"GNU/Linux"* && ( "$info" == *"x86-64"* || "$info" == *"x86_64"* ) ]] || {
                echo "Expected x86_64 Linux ELF for $path" >&2
                exit 1
            }
            ;;
        arm64)
            [[ "$info" == *"ELF 64-bit"* && "$info" == *"GNU/Linux"* && ( "$info" == *"ARM aarch64"* || "$info" == *"aarch64"* || "$info" == *"ARM64"* ) ]] || {
                echo "Expected arm64 Linux ELF for $path" >&2
                exit 1
            }
            ;;
    esac
}

for binary in browser_controller computer_controller terminal_controller; do
    require_file "$ARTIFACT_DIR/$binary"
    check_arch "$ARTIFACT_DIR/$binary"
done
