#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Helper for the demo fetch-inputs.sh scripts. Source this file; do not run it.
#
# Some demo input files belong to the OSWorld-V2 benchmark and are not part of
# this repository. They are downloaded from the gated Hugging Face dataset
# below, under that dataset's own terms. You need a Hugging Face account that
# has been granted access to it, and the `hf` command (pip install
# huggingface_hub) logged in with `hf auth login`.

set -euo pipefail

OSWORLD_ASSETS_REPO="${OSWORLD_ASSETS_REPO:-xlangai/osworld_v2_assets_gated}"
OSWORLD_ASSETS_REVISION="${OSWORLD_ASSETS_REVISION:-osworld-v2.1}"

# fetch_osworld_assets <destination dir> <path in dataset>...
# Files land in <destination dir> under their base names.
fetch_osworld_assets() {
  local dest="$1" tmp path
  shift
  if ! command -v hf >/dev/null 2>&1; then
    echo "The 'hf' command is missing. Install it with: pip install -U huggingface_hub" >&2
    exit 1
  fi
  mkdir -p "$dest"
  tmp="$(mktemp -d)"
  if ! hf download "$OSWORLD_ASSETS_REPO" "$@" \
      --repo-type dataset --revision "$OSWORLD_ASSETS_REVISION" --local-dir "$tmp" >/dev/null; then
    rm -rf "$tmp"
    echo "Download failed. Check that 'hf auth login' is done and that your account has" >&2
    echo "access to https://huggingface.co/datasets/$OSWORLD_ASSETS_REPO" >&2
    exit 1
  fi
  for path in "$@"; do
    mv "$tmp/$path" "$dest/$(basename "$path")"
    echo "fetched $dest/$(basename "$path")"
  done
  rm -rf "$tmp"
}
