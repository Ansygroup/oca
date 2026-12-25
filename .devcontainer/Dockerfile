# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

ARG GO_VARIANT=2.2.2-1.26-bookworm
FROM mcr.microsoft.com/devcontainers/go:${GO_VARIANT}

ARG ACT_VERSION=v0.2.89

RUN GOBIN=/usr/local/bin \
    GOMODCACHE=/tmp/act-mod-cache \
    GOCACHE=/tmp/act-build-cache \
    go install github.com/nektos/act@${ACT_VERSION} \
    && GOMODCACHE=/tmp/act-mod-cache GOCACHE=/tmp/act-build-cache go clean -modcache -cache
