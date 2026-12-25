#!/bin/bash
# Run after build_executables.sh on a native Mac. No upload/publish step.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "$(uname -s)" == Darwin ]] || { echo "Build macOS artifacts on macOS." >&2; exit 1; }
arch="$(uname -m)"
case "$arch" in arm64|x86_64) ;; *) echo "Unsupported architecture: $arch" >&2; exit 1 ;; esac
package_dir="$(mktemp -d "$PWD/dist/macos-$arch.XXXXXX")"
trap 'rm -rf -- "$package_dir"' EXIT
for name in browser_controller computer_controller terminal_controller; do
    file "dist/$name" | grep -q 'Mach-O'
    lipo "dist/$name" -verify_arch "$arch"
    codesign --verify --strict "dist/$name"
done
build_venv="${NOCA_BUILD_VENV:-venv}"
if [ -z "${NOCA_BUILD_VENV:-}" ] && [ ! -d "$build_venv" ] && [ -d .venv ]; then build_venv=.venv; fi
"${NOCA_BUILD_PYTHON:-$build_venv/bin/python}" scripts/stage_package.py \
    --platform macos --output "$package_dir"
tag="${NOCA_PACKAGE_TAG:-v0.0.0-dev-macos}"
[[ "$tag" =~ ^v(dev-)?[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9._-]+)?$ ]] || { echo "Invalid package tag: $tag" >&2; exit 1; }
archive="dist/noca-controllers-macos-$arch-$tag.tar.gz"
COPYFILE_DISABLE=1 tar -czf "$archive" -C "$package_dir" .
echo "Native macOS package: $archive"
