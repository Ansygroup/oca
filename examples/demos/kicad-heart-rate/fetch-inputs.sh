#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Download the KiCad project and design brief for this demo into ./inputs.
# See ../common/fetch.sh for the Hugging Face access this needs.

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/fetch.sh
. "$here/../common/fetch.sh"

fetch_osworld_assets "$here/inputs" \
  task_107/heart_rate_seed_project.zip \
  task_107/design_review_notes.txt
