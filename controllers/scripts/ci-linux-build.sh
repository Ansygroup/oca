#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Run only in the native manylinux_2_34 build container.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
dnf update -y
dnf install -y file gcc gcc-c++ make libffi-devel bash curl git ca-certificates \
    gobject-introspection-devel cairo-devel cairo-gobject-devel pkgconf-pkg-config \
    liberation-fonts dejavu-sans-fonts xorg-x11-server-Xvfb nss nspr at-spi2-atk \
    mesa-dri-drivers libxkbcommon gtk3 at-spi2-core libXScrnSaver alsa-lib \
    openssl-devel bzip2-devel zlib-devel sqlite-devel readline-devel tk-devel \
    ncurses-devel gdbm-devel xz-devel tk tcl tcl-devel patch cmake perl-core \
    gperf ninja-build freetype-devel
bash scripts/build_secure_linux_runtime.sh
export NOCA_NATIVE_PREFIX=/opt/noca-native
# The native builder runs in a child shell; select its CLI here too so it uses
# the same OpenSSL build as the libraries selected below.
export PATH="$NOCA_NATIVE_PREFIX/bin:$PATH"
export LD_LIBRARY_PATH="/opt/noca-native/lib:/usr/local/lib:${LD_LIBRARY_PATH:-}"
export PKG_CONFIG_PATH=/opt/noca-native/lib/pkgconfig
export CPPFLAGS=-I/opt/noca-native/include
export LDFLAGS="-L/opt/noca-native/lib -Wl,-rpath,/opt/noca-native/lib"
export PIP_NO_BINARY=lxml,pillow
export SKIP_SYSTEM_DEPENDENCIES=1
export SKIP_PLAYWRIGHT_DEPS=1
export SKIP_PLAYWRIGHT_BROWSER_INSTALL=1
command -v openssl
openssl version
# The manylinux toolchain can include a stub sudo which setup.sh must not use.
rm -f /opt/rh/gcc-toolset-14/root/usr/bin/sudo
bash setup.sh
venv/bin/python -m pip install -r requirements-test.txt
venv/bin/python -m unittest discover -s tests -p 'test*.py' -v
venv/bin/python -m unittest discover -s computer_controller/tests -p 'test*.py' -v
venv/bin/python -m computer_controller.scripts.generate_openapi --check
bash scripts/build_executables.sh
bash scripts/verify_linux_artifacts.sh dist "${NOCA_BUILD_ARCH:?Select x86_64 or arm64}"
venv/bin/python scripts/stage_package.py --platform linux --output artifacts-linux
