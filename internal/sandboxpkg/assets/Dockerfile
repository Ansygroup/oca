# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

ARG BASE_IMAGE=ghcr.io/ansygroup/oca:latest
FROM ${BASE_IMAGE}

USER root

# OpenShell requires a writable workspace; /app itself protects runtime code and
# configuration from same-user injection. Use its writable data directory.
WORKDIR /app/workspace

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
    bash \
    ca-certificates \
    curl \
    git \
    gnupg \
    iproute2 \
    iptables \
    netcat-openbsd \
    openssh-client \
    procps \
    python3-pip \
    rsync \
    util-linux \
    vim \
    wget \
    && rm -rf /var/lib/apt/lists/*

RUN python3 -m pip install --no-cache-dir --break-system-packages httpx websockets || \
    python3 -m pip install --no-cache-dir httpx websockets

ENV PYTHONPATH=/app
ENV PYTHONUNBUFFERED=1
ENV OPENSHELL=true
ENV HOME=/sandbox
ENV NOCA_SKILLS_DIR=/app/skills
ENV NOCA_AGENT_STATE_DIR=/app/.noca_runs

RUN mkdir -p /sandbox /app/config /app/workspace \
    && if ! getent group sandbox >/dev/null; then groupadd sandbox; fi \
    && if ! id -u sandbox >/dev/null 2>&1; then \
        useradd --gid sandbox --home-dir /sandbox --shell /bin/bash sandbox; \
    fi \
    && usermod --home /sandbox sandbox \
    && printf 'export PS1="\\u@\\h:\\w\\$ "\n' > /sandbox/.bashrc \
    && printf '[ -f ~/.bashrc ] && . ~/.bashrc\n' > /sandbox/.profile \
    && chown root:root /sandbox /app /sandbox/.bashrc /sandbox/.profile

COPY config.toml /app/config/config.toml
COPY codex_config.toml /tmp/codex_config.toml
COPY runtime.env /app/runtime.env

RUN if [ -s /tmp/codex_config.toml ]; then \
        mkdir -p /app/.codex \
        && cp /tmp/codex_config.toml /app/.codex/config.toml; \
    fi \
    && rm -f /tmp/codex_config.toml

# Runtime code and login startup files are immutable to workload processes.
# Keep data/configuration directories writable without making /app or HOME
# writable: a peer must not inject Python modules or a login-shell startup file.
RUN mkdir -p /app/.noca_runs /app/.codex /sandbox/.noca /sandbox/logs /sandbox/workspace \
    && chown root:root /app /sandbox /sandbox/.bashrc /sandbox/.profile \
    && chmod 755 /app /sandbox \
    && chmod 644 /sandbox/.bashrc /sandbox/.profile \
    && chown root:sandbox /app/runtime.env \
    && chmod 640 /app/runtime.env \
    && chown -R sandbox:sandbox /app/config /app/workspace /app/.noca_runs /app/.codex \
        /sandbox/.noca /sandbox/logs /sandbox/workspace

USER sandbox

ENTRYPOINT ["/bin/bash"]
