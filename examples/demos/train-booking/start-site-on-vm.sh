#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Runs inside the VM (setup.sh copies it there). Unpacks the booking site and
# the Desktop files from /tmp, then starts the site on http://localhost:3000.

set -euo pipefail
stage="$1"
# shellcheck source=../common/site.sh
. "$stage/site.sh"

site="$HOME/.local/share/trippza-demo"

mkdir -p "$HOME/.local/share" "$HOME/Desktop"
next="$(mktemp -d "$HOME/.local/share/trippza-stage.XXXXXXXXXX")"
trap 'rm -rf -- "$next"' EXIT

# The site archive was made on Windows, so its entries use backslashes. Python
# turns those into folders; some unzip builds do not.
python3 - "$next" "$stage/trippza_site.zip" <<'PY'
import pathlib
import sys
import zipfile

dest = pathlib.Path(sys.argv[1]).resolve()
with zipfile.ZipFile(sys.argv[2]) as archive:
    for info in archive.infolist():
        name = info.filename.replace("\\", "/")
        target = (dest / name).resolve()
        if target != dest and dest not in target.parents:
            raise SystemExit("unsafe path in archive: " + info.filename)
        if name.endswith("/"):
            target.mkdir(parents=True, exist_ok=True)
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(archive.read(info))
PY

# Validate all inputs before stopping the running site or resetting its data.
test -s "$next/server.js"
python3 -m json.tool "$stage/initial_state.json" >/dev/null
cp "$stage/initial_state.json" "$next/initial_state.json"
unzip -tq "$stage/desktop_file.zip" >/dev/null

server=(node "$site/server.js")
stop_demo_site 3000 "${server[@]}"
rm -rf -- "$site"
mv -T "$next" "$site"
unzip -qo "$stage/desktop_file.zip" -d "$HOME/Desktop/"
cd "$site"
start_demo_site 3000 "$site/server.log" "${server[@]}"
