#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Download the sample dashboard site for this demo into ./inputs.
# See ../common/fetch.sh for the Hugging Face access this needs.

here="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../common/fetch.sh
. "$here/../common/fetch.sh"

fetch_osworld_assets "$here/inputs" task_045/website.zip
