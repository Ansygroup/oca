#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Runs inside the VM (setup.sh copies it there). Unpacks the sample dashboard
# from /tmp and serves it on http://localhost:4000.

set -euo pipefail
stage="$1"
# shellcheck source=../common/site.sh
. "$stage/site.sh"

# Keep the document root separate from user files and server logs.
demo="$HOME/.local/share/noca-dashboard-demo"
mkdir -p "$HOME/.local/share" "$HOME/Desktop"
if mkdir -m 700 "$demo" 2>/dev/null; then
  touch "$demo/.noca-demo"
elif [[ -L "$demo" || ! -f "$demo/.noca-demo" ]]; then
  echo "Refusing to replace an unrecognized dashboard directory at $demo" >&2
  exit 1
fi

# The sample dashboard is a self-contained HTML file. Publish only that file.
next="$(mktemp -d "$demo/staging.XXXXXXXXXX")"
trap 'rm -rf -- "$next"' EXIT
unzip -p "$stage/website.zip" index.html > "$next/index.html"
test -s "$next/index.html"
site="$demo/site"
server=(python3 -m http.server 4000 --bind 127.0.0.1 --directory "$site")
stop_demo_site 4000 "${server[@]}"
rm -rf -- "$site"
mv -T "$next" "$site"
rm -f "$HOME/Desktop/promo.gif"
start_demo_site 4000 "$demo/server.log" "${server[@]}"
