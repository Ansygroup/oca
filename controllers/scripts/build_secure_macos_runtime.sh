#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Build the pinned, patched macOS ARM64 runtime without changing system Python.
[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || { echo "Native macOS ARM64 runner required" >&2; exit 1; }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUILD_ROOT="${NOCA_NATIVE_BUILD_ROOT:-$REPO_ROOT/build/macos-native/work}"
PREFIX="${NOCA_NATIVE_PREFIX:-$REPO_ROOT/build/macos-native/prefix}"
JOBS="${NOCA_BUILD_JOBS:-$(sysctl -n hw.ncpu)}"
BOOTSTRAP_PYTHON="${NOCA_BOOTSTRAP_PYTHON:-$(command -v python3)}"
BUILD_LOG="$REPO_ROOT/build/logs/macos-native-build.log"
mkdir -p "$(dirname "$BUILD_LOG")"
# Keep verbose compiler/install output out of the CI job trace.
exec 3>&1
printf 'Starting native build. Full log: %s\n' "$BUILD_LOG" >&3
exec >"$BUILD_LOG" 2>&1

finish_native_build() {
    local build_status=$?
    if [ -f "$BUILD_ROOT/python/config.log" ]; then
        cp "$BUILD_ROOT/python/config.log" "$REPO_ROOT/build/logs/macos-python-configure.log" || true
    fi
    if [ "$build_status" -ne 0 ]; then
        printf 'Native build failed (exit %s). Last 80 log lines; full log: %s\n' \
            "$build_status" "$BUILD_LOG" >&3
        # Bound bytes as well as lines in case a tool emits a very long line.
        tail -c 65536 "$BUILD_LOG" | tail -n 80 >&3 || true
    else
        printf 'Native build completed. Full log: %s\n' "$BUILD_LOG" >&3
        tail -n 1 "$BUILD_LOG" >&3 || true
    fi
    exit "$build_status"
}
trap finish_native_build EXIT

mkdir -p "$BUILD_ROOT/sources" "$PREFIX/lib"
"$BOOTSTRAP_PYTHON" \
    "$REPO_ROOT/scripts/fetch_native_sources.py" "$BUILD_ROOT/sources"
export PATH="$PREFIX/bin:$PATH"
export MACOSX_DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-13.0}"
export CMAKE_OSX_DEPLOYMENT_TARGET="$MACOSX_DEPLOYMENT_TARGET"
export PKG_CONFIG_PATH="$PREFIX/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
export CPPFLAGS="-I$PREFIX/include ${CPPFLAGS:-}"
export LDFLAGS="-L$PREFIX/lib -Wl,-rpath,$PREFIX/lib ${LDFLAGS:-}"

unpack() {
    local name="$1"
    printf 'Native build: %s\n' "$name" >&3
    rm -rf -- "$BUILD_ROOT/$name"
    mkdir -p "$BUILD_ROOT/$name"
    # These archives have passed the SHA-256 check above.
    tar -xf "$BUILD_ROOT/sources/$name" -C "$BUILD_ROOT/$name" --strip-components=1
    cd "$BUILD_ROOT/$name"
}

unpack zlib
patch -p1 < "$BUILD_ROOT/sources/zlib-patch"
./configure --prefix="$PREFIX"
make -j"$JOBS"
make check
make install

unpack xz
./configure --prefix="$PREFIX" --disable-static
make -j"$JOBS"
make check
make install

unpack expat
# The pinned commit includes CVE-2026-115506 and its prerequisite changes.
cmake -S expat -B secure-build -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DCMAKE_INSTALL_LIBDIR=lib \
    -DEXPAT_BUILD_DOCS=OFF -DEXPAT_BUILD_TESTS=ON -DEXPAT_BUILD_EXAMPLES=OFF
cmake --build secure-build --parallel "$JOBS"
ctest --test-dir secure-build --output-on-failure
cmake --install secure-build
NOCA_NATIVE_PREFIX="$PREFIX" "$BOOTSTRAP_PYTHON" \
    -m unittest discover -s "$REPO_ROOT/tests" -p test_build_security.py -k NativeExpatTests -v

unpack openssl
./Configure --prefix="$PREFIX" --openssldir=/etc/ssl --libdir=lib shared
make -j"$JOBS"
make install_sw

unpack sqlite
./configure --prefix="$PREFIX" --disable-static
make -j"$JOBS"
make install

unpack libpng
./configure --prefix="$PREFIX" --disable-static
make -j"$JOBS"
make check
make install

unpack libjpeg-turbo
cmake -S . -B secure-build -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DCMAKE_INSTALL_LIBDIR=lib \
    -DENABLE_STATIC=OFF -DWITH_TURBOJPEG=OFF
cmake --build secure-build --parallel "$JOBS"
cmake --install secure-build

unpack libxml2
./configure --prefix="$PREFIX" --without-python --disable-static
make -j"$JOBS"
make install

unpack libxslt
./configure --prefix="$PREFIX" --without-python --disable-static
make -j"$JOBS"
make install

unpack openjpeg
patch -p1 < "$BUILD_ROOT/sources/openjpeg-patch"
cmake -S . -B secure-build -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$PREFIX" -DCMAKE_INSTALL_LIBDIR=lib \
    -DBUILD_CODEC=OFF -DBUILD_TESTING=OFF
cmake --build secure-build --parallel "$JOBS"
cmake --install secure-build

unpack python
python_options=()
if [ "${NOCA_PYTHON_OPTIMIZATIONS:-1}" = 1 ]; then
    python_options+=(--enable-optimizations)
fi
# Python 3.11's automatic rpath uses -Wl,-rpath=..., which Apple ld rejects.
# LDFLAGS already supplies the valid macOS form: -Wl,-rpath,<directory>.
./configure --enable-shared "${python_options[@]}" --prefix="$PREFIX/python" \
    --with-openssl="$PREFIX" --with-openssl-rpath=no --with-system-expat
for module in _ssl _hashlib; do
    if ! grep -Eq "^${module}[[:space:]]" Modules/Setup.stdlib; then
        echo "Python configure disabled required module $module; see macos-python-configure.log" >&2
        exit 1
    fi
done
make -j"$JOBS"
make altinstall
ln -sf python3.11 "$PREFIX/python/bin/python3"
# Record the exact patched sources and installed native libraries. PyInstaller
# rewrites Mach-O load commands and signatures; preserve code/data fingerprints.
"$PREFIX/python/bin/python3.11" - "$REPO_ROOT" "$PREFIX" <<'PYTHON'
import hashlib, json
from pathlib import Path
import sys
root, prefix = map(Path, sys.argv[1:])
sys.path.insert(0, str(root / 'scripts'))
from macos_build_security import fingerprint
libraries = {p.name: p for p in (prefix / 'lib').glob('*.dylib') if p.is_file()}
evidence = {
    'sources': json.loads((root / 'security/native-sources.json').read_text()),
    'libraries': {name: hashlib.sha256(p.read_bytes()).hexdigest() for name, p in libraries.items()},
    'fingerprints': {name: fingerprint(p.read_bytes()) for name, p in libraries.items()},
}
(prefix / 'build-evidence.json').write_text(json.dumps(evidence, indent=2) + '\n')
PYTHON
"$PREFIX/python/bin/python3.11" -c 'import ssl, pyexpat, sqlite3, tkinter; print(ssl.OPENSSL_VERSION, pyexpat.EXPAT_VERSION, sqlite3.sqlite_version)'
