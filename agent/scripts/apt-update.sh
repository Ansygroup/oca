#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Fetch immutable index paths and retry a complete refresh during mirror syncs.
# Never continue with an incomplete update or disable index verification.
set -eu
refresh_indexes() {
    refresh_attempt=1
    while ! apt-get -o Acquire::By-Hash=force -o Acquire::Retries=3 \
        -o APT::Update::Error-Mode=any update; do
        if [ "$refresh_attempt" -ge 3 ]; then
            echo "APT index refresh failed after $refresh_attempt attempts" >&2
            return 1
        fi
        echo "APT index refresh failed; retrying (attempt $((refresh_attempt + 1))/3)" >&2
        sleep "$((refresh_attempt * 5))"
        refresh_attempt=$((refresh_attempt + 1))
    done
}

refresh_indexes
[ "$#" -gt 0 ] || exit 0

# A successful index refresh does not guarantee the mirror has every .deb yet.
# Retry downloads only; never rerun failed dpkg maintainer scripts automatically.
download_attempt=1
while ! apt-get -o Acquire::Retries=3 --download-only install "$@"; do
    if [ "$download_attempt" -ge 3 ]; then
        echo "APT package download failed after $download_attempt attempts" >&2
        exit 1
    fi
    echo "APT package download failed; refreshing indexes before retry" >&2
    sleep "$((download_attempt * 30))"
    download_attempt=$((download_attempt + 1))
    refresh_indexes
done
exec apt-get --no-download install "$@"
