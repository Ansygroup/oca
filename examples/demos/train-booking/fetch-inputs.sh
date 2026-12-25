#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Download the mock booking site, its starting data and the Desktop files for
# this demo into ./inputs. See ../common/fetch.sh for the Hugging Face access
# this needs.

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/fetch.sh
. "$here/../common/fetch.sh"

fetch_osworld_assets "$here/inputs" \
  task_065/trippza_site.zip \
  task_065/initial_state.json \
  task_065/desktop_file.zip
