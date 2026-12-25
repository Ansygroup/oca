# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

FROM python:3.12-slim

RUN python -m pip install --no-cache-dir 'nemoguardrails[server]==0.24.1'

RUN groupadd --gid 10001 guardrails \
    && useradd --uid 10001 --gid guardrails --home-dir /tmp --shell /usr/sbin/nologin guardrails

ENV HOME=/tmp
USER guardrails

EXPOSE 8000

ENTRYPOINT ["nemoguardrails"]
