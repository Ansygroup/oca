#!/usr/bin/env bash
# Build native libraries before Python and the Python extension modules.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUILD_ROOT="${NOCA_NATIVE_BUILD_ROOT:-/tmp/noca-native-build}"
PREFIX="${NOCA_NATIVE_PREFIX:-/opt/noca-native}"
JOBS="${NOCA_BUILD_JOBS:-$(nproc)}"
BOOTSTRAP_PYTHON="${NOCA_BOOTSTRAP_PYTHON:-/opt/python/cp311-cp311/bin/python}"
BUILD_LOG="$REPO_ROOT/build/logs/linux-native-build.log"
mkdir -p "$(dirname "$BUILD_LOG")"
# Keep verbose compiler/install output out of the CI job trace.
exec 3>&1
printf 'Starting native build. Full log: %s\n' "$BUILD_LOG" >&3
exec >"$BUILD_LOG" 2>&1

finish_native_build() {
    local build_status=$?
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
"$BOOTSTRAP_PYTHON" -m venv "$BUILD_ROOT/build-tools"
"$BUILD_ROOT/build-tools/bin/python" -m pip install 'meson==1.9.1'
MESON="$BUILD_ROOT/build-tools/bin/meson"

export PATH="$PREFIX/bin:$PATH"
export LD_LIBRARY_PATH="$PREFIX/lib:${LD_LIBRARY_PATH:-}"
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

unpack fontconfig
# AlmaLinux Fontconfig pulls in libxml2.so.2. Keep its stable Fontconfig ABI,
# but use our patched Expat instead of the incompatible old libxml2 ABI.
"$MESON" setup secure-build --prefix="$PREFIX" --libdir=lib \
    --sysconfdir=/etc --localstatedir=/var --buildtype=release --wrap-mode=nofallback \
    -Dxml-backend=expat -Ddoc=disabled -Dnls=disabled -Dcache-build=disabled \
    -Dtests=enabled -Dtools=enabled
"$MESON" compile -C secure-build -j "$JOBS"
# These tests use source fixtures rather than downloading external test fonts.
"$MESON" test -C secure-build --print-errorlogs \
    test_name_parse test_family_matching test_bz89617 test_bz106618
"$MESON" install -C secure-build
NOCA_NATIVE_PREFIX="$PREFIX" "$BOOTSTRAP_PYTHON" \
    -m unittest discover -s "$REPO_ROOT/tests" -p test_build_security.py -k NativeFontconfigTests -v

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

unpack util-linux
# Build the required library; do not add mount or other privileged programs.
./configure --prefix="$PREFIX" --libdir="$PREFIX/lib" \
    --disable-all-programs --enable-libblkid --disable-static \
    --disable-nls --without-python --without-systemd
make -j"$JOBS"
make install
NOCA_NATIVE_PREFIX="$PREFIX" "${NOCA_BOOTSTRAP_PYTHON:-/opt/python/cp311-cp311/bin/python}" \
    -m unittest discover -s "$REPO_ROOT/tests" -p test_build_security.py -k NativeBlockidTests -v

unpack python
python_options=()
if [ "${NOCA_PYTHON_OPTIMIZATIONS:-1}" = 1 ]; then
    python_options+=(--enable-optimizations)
fi
./configure --enable-shared "${python_options[@]}" --prefix=/usr/local \
    --with-openssl="$PREFIX" --with-openssl-rpath=auto --with-system-expat
make -j"$JOBS"
make altinstall
# Native libraries use build rpaths and the application's explicit environment.
# Do not redirect system tools such as dnf to these private library versions.
rm -f /etc/ld.so.conf.d/noca-native.conf
echo /usr/local/lib > /etc/ld.so.conf.d/python311.conf
ldconfig
ln -sf /usr/local/bin/python3.11 /usr/local/bin/python3
ln -sf /usr/local/bin/pip3.11 /usr/local/bin/pip3

# Keep the exact source and patch inputs with the build evidence.
python3 - "$REPO_ROOT/security/native-sources.json" "$PREFIX" <<'PYTHON'
import hashlib
import json
from pathlib import Path
import sys
manifest, prefix = Path(sys.argv[1]), Path(sys.argv[2])
evidence = {
    'sources': json.loads(manifest.read_text()),
    'libraries': {name: hashlib.sha256((prefix / 'lib' / name).read_bytes()).hexdigest()
                  for name in ('libz.so.1', 'libexpat.so.1', 'libopenjp2.so.7', 'libblkid.so.1', 'libfontconfig.so.1')},
}
(prefix / 'build-evidence.json').write_text(json.dumps(evidence, indent=2) + '\n')
PYTHON
python3 -c 'import ssl, pyexpat, sqlite3, tkinter; print(ssl.OPENSSL_VERSION, pyexpat.EXPAT_VERSION, sqlite3.sqlite_version)'
