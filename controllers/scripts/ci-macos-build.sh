#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || { echo "Native macOS ARM64 runner required" >&2; exit 1; }
brew install cmake pkg-config libffi tcl-tk@8 python@3.12
export NOCA_NATIVE_PREFIX="$PWD/build/macos-native/prefix"
export NOCA_BOOTSTRAP_PYTHON="$(brew --prefix python@3.12)/bin/python3.12"
"$NOCA_BOOTSTRAP_PYTHON" --version
export PKG_CONFIG_PATH="$(brew --prefix libffi)/lib/pkgconfig:$(brew --prefix tcl-tk@8)/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
export TCLTK_CFLAGS="$(pkg-config --cflags tk)"
export TCLTK_LIBS="$(pkg-config --libs tk)"
bash scripts/build_secure_macos_runtime.sh
export PATH="$NOCA_NATIVE_PREFIX/python/bin:$NOCA_NATIVE_PREFIX/bin:$PATH"
export PKG_CONFIG_PATH="$NOCA_NATIVE_PREFIX/lib/pkgconfig:$PKG_CONFIG_PATH"
export CPPFLAGS="-I$NOCA_NATIVE_PREFIX/include ${CPPFLAGS:-}"
export LDFLAGS="-L$NOCA_NATIVE_PREFIX/lib -Wl,-rpath,$NOCA_NATIVE_PREFIX/lib ${LDFLAGS:-}"
export MACOSX_DEPLOYMENT_TARGET=13.0
# Locally built wheels can link to an earlier checkout's absolute native prefix.
# --no-binary alone still allows pip to reuse those wheels on a self-hosted runner.
export PIP_NO_CACHE_DIR=1
export PIP_NO_BINARY=lxml,pillow
export SKIP_SYSTEM_DEPENDENCIES=1
export SKIP_PLAYWRIGHT_BROWSER_INSTALL=1
export SKIP_PLAYWRIGHT_DEPS=1
bash setup.sh
venv/bin/python -m pip install -r requirements-test.txt
venv/bin/python -m unittest discover -s tests -p 'test*.py' -v
venv/bin/python -m unittest discover -s computer_controller/tests -p 'test*.py' -v
venv/bin/python -m computer_controller.scripts.generate_openapi --check
bash scripts/build_executables.sh
NOCA_PACKAGE_TAG="$(venv/bin/python -c 'import sys; from scripts.controller_release import version; print("v" + version(sys.argv[1]))' "$NOCA_PACKAGE_TAG")"
export NOCA_PACKAGE_TAG
bash scripts/package_macos.sh
